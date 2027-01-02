// SPDX-License-Identifier: GPL-2.0-or-later

// Package seccomp holds the system call filter of gVisor sandboxes.
//
// It is Docker's default filter plus the few calls that building a container image needs (see
// buildCalls). default.json is that default, unchanged, from github.com/moby/profiles at seccomp/v0.3.0
// (Apache-2.0). gVisor handles these calls itself: they act on the sandbox's own kernel, not on the
// host's. A Docker-grade sandbox shares the host's kernel, so it never gets this filter.
package seccomp

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed default.json
var dockerDefault []byte

// buildCalls are what buildah and crun need to build an image without privileges: a user namespace, and
// mounts and a root directory of its own inside it. The list was found by taking calls away one at a
// time on gVisor release 20261231 until a build failed; none of them can be left out.
var buildCalls = []string{"clone", "unshare", "mount", "umount2", "pivot_root", "chroot", "sethostname", "keyctl"}

// Option is the Docker security option that applies the filter. The Docker proxy accepts exactly this
// text and no other filter.
var Option = "seccomp=" + build()

func build() string {
	var p map[string]json.RawMessage
	if err := json.Unmarshal(dockerDefault, &p); err != nil {
		panic(fmt.Sprintf("seccomp: default.json: %v", err)) // the file is part of the program
	}
	var calls []json.RawMessage
	if err := json.Unmarshal(p["syscalls"], &calls); err != nil || len(calls) == 0 {
		panic(fmt.Sprintf("seccomp: default.json has no calls: %v", err))
	}
	extra, _ := json.Marshal(map[string]any{"names": buildCalls, "action": "SCMP_ACT_ALLOW"})
	p["syscalls"], _ = json.Marshal(append(calls, extra))
	raw, _ := json.Marshal(p) // keys are sorted, so the text is the same on every run
	var out bytes.Buffer
	_ = json.Compact(&out, raw)
	return out.String()
}
