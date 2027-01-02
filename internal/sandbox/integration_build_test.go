// SPDX-License-Identifier: GPL-2.0-or-later

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/kolonuk/syntaxis/internal/testenv"
)

// An image is built from a Dockerfile inside a real gVisor sandbox: no Docker socket, no capabilities,
// a read-only root and a non-root user, as every session. The RUN step really runs (it reports the
// sandbox's kernel), the COPY step takes a file from the workspace, and the result is written out as
// an OCI archive that holds both. Needs the internet (the base image is pulled) and a sandbox image
// that has buildah: SYNTAXIS_TEST_SANDBOX_IMAGE names a freshly built one under another tag.
func TestIntegrationBuildAnImageInASandbox(t *testing.T) {
	m, d := integrationManager(t)
	ctx := context.Background()
	if img := os.Getenv("SYNTAXIS_TEST_SANDBOX_IMAGE"); img != "" {
		m.Cfg.Image = img
	}
	if ok, _ := d.ImagePresent(ctx, m.Cfg.Image); !ok {
		testenv.NotTested(t, "the sandbox image "+m.Cfg.Image+" is not built")
	}
	// a network of its own with a public resolver, as the DNS test does
	testenv.KeepDNSVolume(t, m.Cfg.Image)
	m.Cfg.Network = "syntaxis-build-it"
	m.SetDNS([]string{"1.1.1.1"})
	if err := d.EnsureNetwork(ctx, m.Cfg.Network); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", "syntaxis-build-it").Run() })

	const uid = 910250
	id, err := m.Create(ctx, uid, "it-build", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(ctx, "it-build", id); _ = d.RemoveVolume(ctx, WorkspaceVolume(uid)) })
	sh := func(script string, timeout time.Duration) ExecResult {
		r, err := m.Exec(ctx, "it-build", id, ExecSpec{Cmd: []string{"sh", "-c", script}, Timeout: timeout})
		if err != nil {
			t.Fatalf("%s: %v", script, err)
		}
		return r
	}
	if r := sh("command -v syntaxis-build", 20*time.Second); r.ExitCode != 0 {
		testenv.NotTested(t, "the sandbox image has no syntaxis-build (it is built without buildah)")
	}
	// a gVisor that applies Docker's seccomp profile refuses user namespaces, and with them every build:
	// then the tool must stop at once and say so
	if r := sh("unshare -U true", 20*time.Second); r.ExitCode != 0 {
		r = sh("mkdir -p /workspace/app && cd /workspace/app && echo 'FROM scratch' > Dockerfile && syntaxis-build .", time.Minute)
		if r.ExitCode != 1 || !strings.Contains(r.Stderr, "does not allow user namespaces") {
			t.Fatalf("no clear reason: exit %d %q", r.ExitCode, r.Stderr)
		}
		testenv.NotTested(t, "building an image: this gVisor applies Docker's seccomp profile, which refuses user namespaces (only the message was checked)")
	}
	if r := sh("curl -s -m 10 -o /dev/null -w '%{http_code}' https://registry-1.docker.io/v2/", 30*time.Second); !strings.HasPrefix(strings.TrimSpace(r.Stdout), "401") {
		testenv.NotTested(t, "the container registry is not reachable from sandboxes on this host")
	}
	r := sh(`mkdir -p /workspace/app && cd /workspace/app && echo from-the-workspace > hello.txt &&
printf 'FROM alpine:3.20\nRUN echo built-in-a-sandbox > /marker && uname -sr >> /marker\nCOPY hello.txt /hello.txt\nCMD ["cat","/marker"]\n' > Dockerfile &&
syntaxis-build -t localhost/it:1 .`, 10*time.Minute)
	if r.ExitCode != 0 {
		if strings.Contains(r.Stderr, "toomanyrequests") || strings.Contains(r.Stderr, "pull") && strings.Contains(r.Stderr, "unauthorized") {
			testenv.NotTested(t, "the registry refused the pull (rate limit): "+r.Stderr)
		}
		t.Fatalf("exit %d\n%s\n%s", r.ExitCode, r.Stdout, r.Stderr)
	}
	// the image is written out in a command of its own, as a user would
	if r = sh(`buildah push localhost/it:1 oci-archive:/workspace/it.tar`, 2*time.Minute); r.ExitCode != 0 {
		t.Fatalf("push: exit %d\n%s", r.ExitCode, r.Stderr)
	}
	// both steps are in the layers of the archive
	r = sh(`mkdir -p /tmp/x && tar -xf /workspace/it.tar -C /tmp/x && for l in /tmp/x/blobs/sha256/*; do tar -xzOf "$l" marker 2>/dev/null; tar -xzOf "$l" hello.txt 2>/dev/null; done`, time.Minute)
	if !strings.Contains(r.Stdout, "built-in-a-sandbox") || !strings.Contains(r.Stdout, "gvisor") || !strings.Contains(r.Stdout, "from-the-workspace") {
		t.Fatalf("the layers do not hold the build's results: %q (%s)", r.Stdout, r.Stderr)
	}
}
