// SPDX-License-Identifier: GPL-2.0-or-later

// Package sandbox creates and manages one gVisor-isolated container per
// session. The container spec is built by a pure function so every isolation
// property is unit-testable without Docker.
package sandbox

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/kolonuk/syntaxis/internal/seccomp"
)

// Labels applied to every Syntaxis container so the reaper can find orphans.
const (
	LabelManaged = "io.syntaxis.managed"
	LabelUser    = "io.syntaxis.user"
	LabelSession = "io.syntaxis.session"
	LabelCreated = "io.syntaxis.created"
	// LabelGrade records the sandbox grade the container was started with.
	LabelGrade = "io.syntaxis.grade"
	// LabelWorkspace names the workspace volume the container mounts.
	LabelWorkspace = "io.syntaxis.workspace"
	// LabelHelper marks the short-lived, never-started container used to write a file
	// into a volume. The Docker proxy refuses to start it.
	LabelHelper = "io.syntaxis.helper"
)

// Grade is how much of the host a sandbox is given. Every session starts on GradeGVisor; a higher
// grade is granted by an administrator for one session (see the todo) and is never chosen by the
// model or by the session itself.
type Grade string

const (
	// GradeGVisor is the default: a gVisor (runsc) container with a user-space kernel.
	GradeGVisor Grade = "gvisor"
	// GradeDocker is an ordinary runc container with the same hardening (all capabilities dropped,
	// default seccomp, no-new-privileges, read-only root, no sockets). It shares the host kernel, so
	// it is the weakest grade. It may be given /dev/kvm so QEMU runs at full speed.
	GradeDocker Grade = "docker"
)

// KVMDevice is the only host device any grade may be given.
const KVMDevice = "/dev/kvm"

// ParseGrade reads a grade name. The empty string is the default grade.
func ParseGrade(s string) (Grade, error) {
	switch Grade(s) {
	case "", GradeGVisor:
		return GradeGVisor, nil
	case GradeDocker:
		return GradeDocker, nil
	}
	return "", fmt.Errorf("unknown sandbox grade %q", s)
}

// Options are the per-session choices that are not part of the instance-wide Config.
type Options struct {
	Grade Grade // empty means GradeGVisor
	KVM   bool  // GradeDocker only: pass /dev/kvm through
	// Workspace names the session's own workspace; empty is the user's old shared one.
	Workspace string
}

// WorkspacePath is where the user's workspace volume is mounted.
const WorkspacePath = "/workspace"

// Limits are per-sandbox resource caps.
type Limits struct {
	MemoryBytes int64
	CPUs        float64
	PidsLimit   int64
	DiskBytes   int64 // enforced via volume size option where supported + watchdog
	TmpfsBytes  int64
	ShmBytes    int64
}

// DefaultLimits returns conservative defaults (operators override via config).
func DefaultLimits() Limits {
	return Limits{MemoryBytes: 2 << 30, CPUs: 2, PidsLimit: 512, DiskBytes: 5 << 30, TmpfsBytes: 256 << 20, ShmBytes: 64 << 20}
}

// Config configures the sandbox manager.
type Config struct {
	Runtime string // "runsc"
	Image   string
	Network string
	User    string // non-root uid:gid inside the container
	Limits  Limits
	DNS     []string // Syntaxis resolver address(es); sandboxes never get other DNS
	// DockerRuntime is the OCI runtime of GradeDocker. Empty is Docker's default (runc).
	DockerRuntime string
	// KVMGroup is the numeric group id that owns /dev/kvm on the host. It is added to the sandbox
	// user's groups when /dev/kvm is passed through, so the unprivileged user can open it.
	KVMGroup string
}

// DefaultConfig fills defaults.
func DefaultConfig() Config {
	return Config{Runtime: "runsc", Image: "syntaxis-sandbox:latest", Network: "syntaxis-sandbox", User: "10001:10001", Limits: DefaultLimits()}
}

// Spec is the runtime-agnostic container specification.
type Spec struct {
	Name            string
	Image           string
	Runtime         string
	Grade           Grade
	User            string
	Cmd             []string
	Env             []string
	Labels          map[string]string
	Network         string
	DNS             []string
	Mounts          []Mount
	Tmpfs           map[string]string // path -> options
	ReadOnlyRootFS  bool
	CapDrop         []string
	CapAdd          []string
	Devices         []string // host device paths passed through (only KVMDevice, GradeDocker only)
	GroupAdd        []string // numeric extra groups for the sandbox user (only the KVM group)
	SecurityOpt     []string
	Privileged      bool
	PidsLimit       int64
	MemoryBytes     int64
	MemorySwap      int64
	NanoCPUs        int64
	ShmBytes        int64
	NetworkDisabled bool
	Init            bool
	OpenStdin       bool // keep stdin open for attach (MCP stdio servers)
	// Workspace is Options.Workspace: the only workspace the spec may mount.
	Workspace string
}

// Mount is a named-volume mount. Host bind mounts are not representable on
// purpose: a sandbox can only ever mount volumes.
type Mount struct {
	Volume   string
	Target   string
	ReadOnly bool
	Subpath  string // mount only this path of the volume (a file)
}

var gidRe = regexp.MustCompile(`^[0-9]{1,10}$`)

var (
	volRe       = regexp.MustCompile(`^syntaxis-ws-u[0-9]+(-s[a-z0-9]+)?$`)
	workspaceRe = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
)

// WorkspaceVolume is the volume a user's sessions shared before each session had its own. Sessions
// made then, and sandboxes that belong to no session, still use it.
func WorkspaceVolume(userID int64) string { return fmt.Sprintf("syntaxis-ws-u%d", userID) }

// SessionVolume is the volume of one workspace of a user (empty: the old shared one).
func SessionVolume(userID int64, workspace string) string {
	if workspace == "" {
		return WorkspaceVolume(userID)
	}
	return WorkspaceVolume(userID) + "-s" + workspace
}

// ContainerName is the per-session container name.
func ContainerName(sessionID string) string { return "syntaxis-s-" + sanitize(sessionID) }

var sanRe = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

func sanitize(s string) string { return sanRe.ReplaceAllString(s, "_") }

// ErrBadSpec is returned when a spec violates isolation invariants.
var ErrBadSpec = errors.New("sandbox: spec violates isolation policy")

// BuildSpec builds the hardened spec for a session on the default grade (gVisor). env must already
// be redaction-safe (it carries only short-lived credentials the user chose to inject); the LLM
// server address and provider keys are never included.
func BuildSpec(c Config, userID int64, sessionID string, env map[string]string, networkDisabled bool) (Spec, error) {
	return BuildSpecFor(c, Options{}, userID, sessionID, env, networkDisabled)
}

// BuildSpecFor is BuildSpec for a chosen grade. The caller must already have checked that the
// session was granted the grade: this function only guarantees the spec is hardened for it.
func BuildSpecFor(c Config, o Options, userID int64, sessionID string, env map[string]string, networkDisabled bool) (Spec, error) {
	grade, err := ParseGrade(string(o.Grade))
	if err != nil {
		return Spec{}, fmt.Errorf("%w: %w", ErrBadSpec, err)
	}
	if o.Workspace != "" && !workspaceRe.MatchString(o.Workspace) {
		return Spec{}, fmt.Errorf("%w: bad workspace name %q", ErrBadSpec, o.Workspace)
	}
	runtime := c.Runtime
	switch grade {
	case GradeGVisor:
		if o.KVM {
			return Spec{}, fmt.Errorf("%w: /dev/kvm is only available on the docker grade", ErrBadSpec)
		}
		if c.Runtime == "" {
			return Spec{}, fmt.Errorf("%w: no runtime configured (gVisor runsc is required)", ErrBadSpec)
		}
	case GradeDocker:
		runtime = c.DockerRuntime
	}
	s := Spec{
		Name:    ContainerName(sessionID),
		Image:   c.Image,
		Runtime: runtime,
		Grade:   grade,
		User:    c.User,
		Cmd:     []string{"sleep", "infinity"},
		Labels: map[string]string{
			LabelManaged: "true",
			LabelUser:    fmt.Sprint(userID),
			LabelSession: sessionID,
			LabelGrade:   string(grade),

			LabelWorkspace: SessionVolume(userID, o.Workspace),
		},
		Workspace: o.Workspace,
		Network:   c.Network,
		DNS:       c.DNS,
		Mounts:    []Mount{{Volume: SessionVolume(userID, o.Workspace), Target: WorkspacePath}},
		Tmpfs: map[string]string{
			"/tmp":      fmt.Sprintf("rw,exec,nosuid,size=%d", c.Limits.TmpfsBytes), // exec allowed: compilers and test runners run build output from here
			"/run":      "rw,noexec,nosuid,size=16777216",
			"/home/dev": fmt.Sprintf("rw,exec,nosuid,size=%d,uid=10001,gid=10001", c.Limits.TmpfsBytes),
		},
		ReadOnlyRootFS:  true,
		CapDrop:         []string{"ALL"},
		SecurityOpt:     []string{"no-new-privileges:true"},
		Privileged:      false,
		PidsLimit:       c.Limits.PidsLimit,
		MemoryBytes:     c.Limits.MemoryBytes,
		MemorySwap:      c.Limits.MemoryBytes, // no swap
		NanoCPUs:        int64(c.Limits.CPUs * 1e9),
		ShmBytes:        c.Limits.ShmBytes,
		NetworkDisabled: networkDisabled,
		Init:            true,
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s.Env = append(s.Env, k+"="+env[k])
	}
	if len(c.DNS) > 0 {
		s.Mounts = append(s.Mounts, Mount{Volume: DNSVolume, Target: "/etc/resolv.conf", ReadOnly: true, Subpath: "resolv.conf"})
	}
	if grade == GradeGVisor {
		s.SecurityOpt = append(s.SecurityOpt, seccomp.Option) // lets a session build container images
	}
	if o.KVM {
		s.Devices = []string{KVMDevice}
		if c.KVMGroup != "" {
			s.GroupAdd = []string{c.KVMGroup}
		}
	}
	s.Env = append(s.Env, "HOME=/home/dev", "WORKSPACE="+WorkspacePath)
	return s, Validate(s, userID)
}

// Validate enforces isolation invariants on any spec before it reaches Docker.
func Validate(s Spec, ownerID int64) error {
	var errs []string
	switch s.Grade {
	case "", GradeGVisor:
		if s.Runtime != "runsc" && !strings.HasPrefix(s.Runtime, "runsc") {
			errs = append(errs, "runtime must be gVisor (runsc)")
		}
		if len(s.Devices) > 0 || len(s.GroupAdd) > 0 {
			errs = append(errs, "devices and extra groups are only allowed on the docker grade")
		}
	case GradeDocker:
		if s.Runtime != "" && s.Runtime != "runc" {
			errs = append(errs, "the docker grade runs on Docker's default runtime (runc)")
		}
		for _, d := range s.Devices {
			if d != KVMDevice {
				errs = append(errs, fmt.Sprintf("device %q is forbidden: only %s may be passed through", d, KVMDevice))
			}
		}
		if len(s.Devices) == 0 && len(s.GroupAdd) > 0 {
			errs = append(errs, "extra groups are only allowed with /dev/kvm")
		}
		for _, g := range s.GroupAdd {
			if !gidRe.MatchString(g) || g == "0" {
				errs = append(errs, fmt.Sprintf("extra group %q must be a non-zero numeric group id", g))
			}
		}
	default:
		errs = append(errs, fmt.Sprintf("unknown sandbox grade %q", s.Grade))
	}
	if s.Privileged {
		errs = append(errs, "privileged is forbidden")
	}
	if !s.ReadOnlyRootFS {
		errs = append(errs, "root filesystem must be read-only")
	}
	if len(s.CapDrop) != 1 || s.CapDrop[0] != "ALL" || len(s.CapAdd) > 0 {
		errs = append(errs, "capabilities must be dropped (cap_drop ALL, no cap_add)")
	}
	hasNNP := false
	for _, o := range s.SecurityOpt {
		if o == "no-new-privileges:true" || o == "no-new-privileges" {
			hasNNP = true
		}
		if strings.HasPrefix(o, "apparmor=") || strings.HasPrefix(o, "seccomp=") && (o != seccomp.Option || s.Grade == GradeDocker) {
			errs = append(errs, "security profiles other than the sandbox's own are forbidden")
		}
	}
	if !hasNNP {
		errs = append(errs, "no-new-privileges is required")
	}
	if s.User == "" || s.User == "root" || s.User == "0" || strings.HasPrefix(s.User, "0:") || strings.HasPrefix(s.User, "root:") {
		errs = append(errs, "must run as a non-root user")
	}
	if s.PidsLimit <= 0 || s.MemoryBytes <= 0 || s.NanoCPUs <= 0 {
		errs = append(errs, "pids, memory and CPU limits are required")
	}
	own := SessionVolume(ownerID, s.Workspace)
	for _, m := range s.Mounts {
		if m.Volume == DNSVolume && m.Target == "/etc/resolv.conf" && m.ReadOnly && m.Subpath == "resolv.conf" {
			continue // the shared, read-only resolver config
		}
		if !volRe.MatchString(m.Volume) {
			errs = append(errs, fmt.Sprintf("mount %q is not a workspace volume (host bind mounts and docker sockets are forbidden)", m.Volume))
		} else if m.Volume != own {
			errs = append(errs, fmt.Sprintf("volume %q is not this session's workspace", m.Volume))
		}
		if strings.Contains(m.Target, "docker.sock") {
			errs = append(errs, "docker socket mounts are forbidden")
		}
	}
	for _, e := range s.Env {
		k, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(strings.ToUpper(k), "DOCKER_HOST") {
			errs = append(errs, "DOCKER_HOST must not be set in a sandbox")
		}
	}
	if s.Labels[LabelManaged] != "true" || s.Labels[LabelUser] != fmt.Sprint(ownerID) {
		errs = append(errs, "ownership labels missing or wrong")
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w: %s", ErrBadSpec, strings.Join(errs, "; "))
	}
	return nil
}
