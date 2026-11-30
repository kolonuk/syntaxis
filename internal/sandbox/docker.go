// SPDX-License-Identifier: GPL-2.0-or-later

package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// Docker implements Runtime on the Docker Engine API. Point it at the
// docker-socket-proxy (tcp://...) rather than the raw socket.
type Docker struct {
	cli *client.Client
}

// NewDocker connects to host (empty = environment defaults).
func NewDocker(host string) (*Docker, error) {
	opts := []client.Opt{client.WithAPIVersionNegotiation()}
	if host != "" {
		opts = append(opts, client.WithHost(host))
	} else {
		opts = append(opts, client.FromEnv)
	}
	c, err := client.NewClientWithOpts(opts...)
	if err != nil {
		return nil, err
	}
	return &Docker{cli: c}, nil
}

// Close releases the client.
func (d *Docker) Close() error { return d.cli.Close() }

// Ping implements Runtime.
func (d *Docker) Ping(ctx context.Context) error {
	_, err := d.cli.Ping(ctx)
	return err
}

// HostInfo implements Runtime.
func (d *Docker) HostInfo(ctx context.Context) (HostInfo, error) {
	info, err := d.cli.Info(ctx)
	if err != nil {
		return HostInfo{}, err
	}
	return HostInfo{CPUs: info.NCPU, MemoryBytes: info.MemTotal, Name: info.Name}, nil
}

// HasRuntime implements Runtime.
func (d *Docker) HasRuntime(ctx context.Context, name string) (bool, error) {
	info, err := d.cli.Info(ctx)
	if err != nil {
		return false, err
	}
	_, ok := info.Runtimes[name]
	return ok, nil
}

// ImagePresent implements Runtime.
func (d *Docker) ImagePresent(ctx context.Context, ref string) (bool, error) {
	_, err := d.cli.ImageInspect(ctx, ref)
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// EnsureNetwork implements Runtime: a dedicated bridge (IPv6 off). Isolation
// between sandboxes comes from the egress ruleset, not Docker's ICC flag. Egress rules are applied separately.
func (d *Docker) EnsureNetwork(ctx context.Context, name string) error {
	nets, err := d.cli.NetworkList(ctx, network.ListOptions{Filters: filters.NewArgs(filters.Arg("name", name))})
	if err != nil {
		return err
	}
	for _, n := range nets {
		if n.Name == name {
			return nil
		}
	}
	_, err = d.cli.NetworkCreate(ctx, name, network.CreateOptions{
		Driver: "bridge",
		// ICC stays on so sandboxes can reach the DNS resolver on this network;
		// the egress ruleset drops sandbox-to-sandbox traffic.
		Options: map[string]string{
			"com.docker.network.bridge.enable_icc": "true",
		},
		Labels: map[string]string{LabelManaged: "true"},
	})
	return err
}

// EnsureVolume implements Runtime.
func (d *Docker) EnsureVolume(ctx context.Context, name string, labels map[string]string) error {
	_, err := d.cli.VolumeCreate(ctx, volume.CreateOptions{Name: name, Labels: labels})
	return err
}

// RemoveVolume implements Runtime.
func (d *Docker) RemoveVolume(ctx context.Context, name string) error {
	err := d.cli.VolumeRemove(ctx, name, false)
	if cerrdefs.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

// VolumeUsage implements Runtime (best effort via the disk-usage API).
func (d *Docker) VolumeUsage(ctx context.Context, name string) (int64, error) {
	v, err := d.cli.VolumeInspect(ctx, name)
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if v.UsageData != nil {
		return v.UsageData.Size, nil
	}
	return 0, nil
}

// Create implements Runtime.
func (d *Docker) Create(ctx context.Context, s Spec) (string, error) {
	var mounts []mount.Mount
	for _, m := range s.Mounts {
		mm := mount.Mount{Type: mount.TypeVolume, Source: m.Volume, Target: m.Target, ReadOnly: m.ReadOnly}
		if m.Subpath != "" {
			// Volume subpath mounts of a single file are not supported by every Docker
			// release, so bind the file from the volume's own directory instead. The
			// path comes from Docker, never from a user, and is mounted read-only.
			if filepath.Base(m.Subpath) != m.Subpath || m.Subpath == ".." {
				return "", fmt.Errorf("%w: bad volume subpath %q", ErrBadSpec, m.Subpath)
			}
			v, err := d.cli.VolumeInspect(ctx, m.Volume)
			if err != nil {
				return "", fmt.Errorf("inspect volume %s: %w", m.Volume, err)
			}
			mm = mount.Mount{Type: mount.TypeBind, Source: filepath.Join(v.Mountpoint, m.Subpath), Target: m.Target, ReadOnly: m.ReadOnly}
		}
		mounts = append(mounts, mm)
	}
	init := s.Init
	hc := &container.HostConfig{
		Runtime:        s.Runtime,
		Privileged:     false,
		ReadonlyRootfs: s.ReadOnlyRootFS,
		CapDrop:        s.CapDrop,
		CapAdd:         s.CapAdd,
		GroupAdd:       s.GroupAdd,
		SecurityOpt:    s.SecurityOpt,
		Tmpfs:          s.Tmpfs,
		Mounts:         mounts,
		DNS:            s.DNS,
		Init:           &init,
		ShmSize:        s.ShmBytes,
		Resources: container.Resources{
			Devices:    deviceMappings(s.Devices),
			Memory:     s.MemoryBytes,
			MemorySwap: s.MemorySwap,
			NanoCPUs:   s.NanoCPUs,
			PidsLimit:  &s.PidsLimit,
		},
		NetworkMode: container.NetworkMode(s.Network),
	}
	if s.NetworkDisabled {
		hc.NetworkMode = "none"
	}
	cfg := &container.Config{
		OpenStdin:       s.OpenStdin,
		Image:           s.Image,
		User:            s.User,
		Cmd:             s.Cmd,
		Env:             s.Env,
		Labels:          s.Labels,
		WorkingDir:      WorkspacePath,
		NetworkDisabled: false,
	}
	resp, err := d.cli.ContainerCreate(ctx, cfg, hc, nil, nil, s.Name)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// deviceMappings turns the validated device paths into Docker device mappings. Validate has
// already limited them to /dev/kvm.
func deviceMappings(paths []string) []container.DeviceMapping {
	var out []container.DeviceMapping
	for _, p := range paths {
		out = append(out, container.DeviceMapping{PathOnHost: p, PathInContainer: p, CgroupPermissions: "rwm"})
	}
	return out
}

func mapNotFound(err error) error {
	if cerrdefs.IsNotFound(err) {
		return ErrNotFound
	}
	return err
}

// Start implements Runtime.
func (d *Docker) Start(ctx context.Context, id string) error {
	return mapNotFound(d.cli.ContainerStart(ctx, id, container.StartOptions{}))
}

// Stop implements Runtime.
func (d *Docker) Stop(ctx context.Context, id string, timeout time.Duration) error {
	secs := int(timeout.Seconds())
	return mapNotFound(d.cli.ContainerStop(ctx, id, container.StopOptions{Timeout: &secs}))
}

// Pause implements Runtime.
func (d *Docker) Pause(ctx context.Context, id string) error {
	return mapNotFound(d.cli.ContainerPause(ctx, id))
}

// Unpause implements Runtime.
func (d *Docker) Unpause(ctx context.Context, id string) error {
	return mapNotFound(d.cli.ContainerUnpause(ctx, id))
}

// Remove implements Runtime.
func (d *Docker) Remove(ctx context.Context, id string) error {
	err := d.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true, RemoveVolumes: false})
	if err != nil && cerrdefs.IsConflict(err) && strings.Contains(err.Error(), "already in progress") {
		// someone else (the reaper, a second delete) is removing it: wait for that to finish
		for i := 0; i < 50; i++ {
			if _, ierr := d.cli.ContainerInspect(ctx, id); cerrdefs.IsNotFound(ierr) {
				return ErrNotFound
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return mapNotFound(err)
}

// Exec implements Runtime. Output is capped at e.MaxOutput bytes per stream.
func (d *Docker) Exec(ctx context.Context, id string, e ExecSpec) (ExecResult, error) {
	start := time.Now()
	created, err := d.cli.ContainerExecCreate(ctx, id, container.ExecOptions{
		Cmd: e.Cmd, Env: e.Env, WorkingDir: e.WorkingDir, AttachStdout: true, AttachStderr: true, AttachStdin: len(e.Stdin) > 0,
	})
	if err != nil {
		return ExecResult{}, mapNotFound(err)
	}
	att, err := d.cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return ExecResult{}, err
	}
	defer att.Close()
	if len(e.Stdin) > 0 {
		go func() { _, _ = att.Conn.Write(e.Stdin); _ = att.CloseWrite() }()
	}
	runCtx, cancel := context.WithTimeout(ctx, e.Timeout)
	defer cancel()
	var so, se capBuffer
	so.max, se.max = e.MaxOutput, e.MaxOutput
	done := make(chan error, 1)
	go func() { _, err := stdcopy.StdCopy(&so, &se, att.Reader); done <- err }()
	res := ExecResult{}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.EOF) {
			return res, err
		}
	case <-runCtx.Done():
		res.TimedOut = true
		att.Close()
		// kill whatever is still running from this exec by signalling its process group
		_, _ = d.cli.ContainerExecCreate(ctx, id, container.ExecOptions{Cmd: []string{"sh", "-c", "pkill -KILL -P 1 -f . 2>/dev/null || true"}})
	}
	insp, err := d.cli.ContainerExecInspect(ctx, created.ID)
	if err == nil && !res.TimedOut {
		res.ExitCode = insp.ExitCode
	}
	if res.TimedOut {
		res.ExitCode = -1
	}
	res.Stdout, res.Stderr = so.buf.String(), se.buf.String()
	res.Truncated = so.dropped || se.dropped
	res.Duration = time.Since(start)
	return res, nil
}

// ExecTTY implements Runtime.
func (d *Docker) ExecTTY(ctx context.Context, id string, t TTYSpec) (*TTY, error) {
	created, err := d.cli.ContainerExecCreate(ctx, id, container.ExecOptions{
		Cmd: t.Cmd, Env: t.Env, WorkingDir: t.WorkingDir, Tty: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
		ConsoleSize: &[2]uint{t.Rows, t.Cols},
	})
	if err != nil {
		return nil, mapNotFound(err)
	}
	att, err := d.cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{Tty: true, ConsoleSize: &[2]uint{t.Rows, t.Cols}})
	if err != nil {
		return nil, err
	}
	return &TTY{
		Conn: att.Conn,
		Resize: func(c context.Context, rows, cols uint) error {
			return d.cli.ContainerExecResize(c, created.ID, container.ResizeOptions{Height: rows, Width: cols})
		},
		Close: att.Close,
	}, nil
}

// capBuffer retains at most max bytes, discarding the rest.
type capBuffer struct {
	buf     bytes.Buffer
	max     int
	dropped bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	room := c.max - c.buf.Len()
	if room <= 0 {
		c.dropped = true
		return len(p), nil
	}
	if len(p) > room {
		c.buf.Write(p[:room])
		c.dropped = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

// Stats implements Runtime.
func (d *Docker) Stats(ctx context.Context, id string) (Stats, error) {
	r, err := d.cli.ContainerStatsOneShot(ctx, id)
	if err != nil {
		return Stats{}, mapNotFound(err)
	}
	defer r.Body.Close()
	var v container.StatsResponse
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		return Stats{}, err
	}
	st := Stats{CPUNanos: v.CPUStats.CPUUsage.TotalUsage, MemoryBytes: int64(v.MemoryStats.Usage), MemoryLimit: int64(v.MemoryStats.Limit), Pids: int64(v.PidsStats.Current), At: time.Now()}
	cpuDelta := float64(v.CPUStats.CPUUsage.TotalUsage) - float64(v.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(v.CPUStats.SystemUsage) - float64(v.PreCPUStats.SystemUsage)
	if sysDelta > 0 && cpuDelta > 0 {
		n := float64(v.CPUStats.OnlineCPUs)
		if n == 0 {
			n = 1
		}
		st.CPUPercent = cpuDelta / sysDelta * n * 100
	}
	return st, nil
}

// UpdateCPU implements Runtime.
func (d *Docker) UpdateCPU(ctx context.Context, id string, cores float64) error {
	_, err := d.cli.ContainerUpdate(ctx, id, container.UpdateConfig{Resources: container.Resources{NanoCPUs: int64(cores * 1e9)}})
	return mapNotFound(err)
}

// List implements Runtime.
func (d *Docker) List(ctx context.Context) ([]ContainerInfo, error) {
	cs, err := d.cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", LabelManaged+"=true"))})
	if err != nil {
		return nil, err
	}
	var out []ContainerInfo
	for _, c := range cs {
		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
			if len(name) > 0 && name[0] == '/' {
				name = name[1:]
			}
		}
		out = append(out, ContainerInfo{ID: c.ID, Name: name, Labels: c.Labels, Running: c.State == "running", Paused: c.State == "paused", Created: time.Unix(c.Created, 0)})
	}
	return out, nil
}

// Inspect implements Runtime.
func (d *Docker) Inspect(ctx context.Context, id string) (*ContainerInfo, error) {
	c, err := d.cli.ContainerInspect(ctx, id)
	if err != nil {
		return nil, mapNotFound(err)
	}
	created, _ := time.Parse(time.RFC3339Nano, c.Created)
	ci := &ContainerInfo{ID: c.ID, Name: c.Name, Created: created}
	if c.Config != nil {
		ci.Labels = c.Config.Labels
	}
	if c.State != nil {
		ci.Running, ci.Paused = c.State.Running, c.State.Paused
	}
	return ci, nil
}

// ContainerIP implements Runtime.
func (d *Docker) ContainerIP(ctx context.Context, id, network string) (string, error) {
	c, err := d.cli.ContainerInspect(ctx, id)
	if err != nil {
		return "", mapNotFound(err)
	}
	if c.NetworkSettings != nil {
		if n, ok := c.NetworkSettings.Networks[network]; ok && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}
	return "", ErrNotFound
}

// Attach implements Runtime: stdin in, demultiplexed stdout out.
func (d *Docker) Attach(ctx context.Context, id string) (*Attachment, error) {
	hj, err := d.cli.ContainerAttach(ctx, id, container.AttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		return nil, mapNotFound(err)
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, io.Discard, hj.Reader)
		_ = pw.CloseWithError(err)
	}()
	return &Attachment{Stdin: writeCloser{hj}, Stdout: pr, Close: func() { hj.Close(); _ = pr.Close() }}, nil
}

type writeCloser struct{ h types.HijackedResponse }

func (w writeCloser) Write(p []byte) (int, error) { return w.h.Conn.Write(p) }
func (w writeCloser) Close() error                { return w.h.CloseWrite() }

// WriteVolumeFile implements Runtime: a created (never started) helper
// container with the volume mounted receives the file through the copy API.
func (d *Docker) WriteVolumeFile(ctx context.Context, vol, name, content, image string) error {
	if err := d.EnsureVolume(ctx, vol, map[string]string{LabelManaged: "true"}); err != nil {
		return err
	}
	resp, err := d.cli.ContainerCreate(ctx, &container.Config{Image: image, Cmd: []string{"true"}, User: "0", Labels: map[string]string{LabelHelper: "true"}},
		&container.HostConfig{Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: vol, Target: "/vol"}}, NetworkMode: "none", CapDrop: []string{"ALL"}}, nil, nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = d.cli.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true}) }()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return d.cli.CopyToContainer(ctx, resp.ID, "/vol", &buf, container.CopyToContainerOptions{})
}

// Logs implements Runtime.
func (d *Docker) Logs(ctx context.Context, id string, tail int) (string, error) {
	rc, err := d.cli.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: fmt.Sprint(tail)})
	if err != nil {
		return "", mapNotFound(err)
	}
	defer rc.Close()
	var out, errb bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &errb, rc); err != nil {
		return "", err
	}
	return out.String() + errb.String(), nil
}

// NetworkInfo implements Runtime.
func (d *Docker) NetworkInfo(ctx context.Context, name string) (string, string, error) {
	n, err := d.cli.NetworkInspect(ctx, name, network.InspectOptions{})
	if err != nil {
		return "", "", mapNotFound(err)
	}
	if len(n.IPAM.Config) == 0 {
		return "", "", ErrNotFound
	}
	return n.IPAM.Config[0].Subnet, n.IPAM.Config[0].Gateway, nil
}

var _ Runtime = (*Docker)(nil)

// ParseCreated reads the created label as a time (reaper helper).
func ParseCreated(labels map[string]string) (time.Time, bool) {
	n, err := strconv.ParseInt(labels[LabelCreated], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

var _ = fmt.Sprintf
