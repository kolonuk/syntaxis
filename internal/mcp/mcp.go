// SPDX-License-Identifier: GPL-2.0-or-later

// Package mcp is the admin catalogue for Model Context Protocol servers: it
// browses a registry (the official MCP Registry by default, source is
// pluggable), summarises what an entry would do for review, records admin
// approvals, and builds the hardened container spec to run an approved server
// in its own gVisor sandbox. Running the stdio protocol bridge is not
// implemented yet; see docs/integrations.md.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/store"
)

// DefaultRegistry is the official MCP Registry. Verified at build time:
// GET /v0/servers?search=&limit=&cursor=&version=latest returns
// {"servers":[{"server":{...},"_meta":{...}}],"metadata":{"nextCursor","count"}}.
const DefaultRegistry = "https://registry.modelcontextprotocol.io"

// EnvVar is a variable a server wants.
type EnvVar struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
	Secret      bool   `json:"secret"`
	Default     string `json:"default"`
}

// Package is one way to run a server.
type Package struct {
	RegistryType string   `json:"registryType"` // npm | pypi | oci | nuget | mcpb
	Identifier   string   `json:"identifier"`
	Version      string   `json:"version"`
	RuntimeHint  string   `json:"runtimeHint"`
	Transport    string   `json:"transport"` // stdio | streamable-http | sse
	Env          []EnvVar `json:"env"`
}

// ociTag returns the tag of an image reference such as ghcr.io/org/app:1.2.3, or "" when it has
// none (or is pinned by digest).
func ociTag(identifier string) string {
	if strings.Contains(identifier, "@") {
		return ""
	}
	last := identifier[strings.LastIndex(identifier, "/")+1:]
	if i := strings.LastIndex(last, ":"); i >= 0 {
		return last[i+1:]
	}
	return ""
}

// PinVersion is the version that pins this package. A container image says its version in the tag
// of its reference (ghcr.io/org/app:1.2.3) and the registry leaves the version field empty.
func (p Package) PinVersion() string {
	if p.Version != "" {
		return p.Version
	}
	if p.RegistryType == "oci" {
		return ociTag(p.Identifier)
	}
	return ""
}

// Pinned reports whether the package is fixed to one exact version (or image digest), so what
// runs cannot change without the admin approving again. A tag such as "latest" or "1" is not one.
func (p Package) Pinned() bool {
	return exactVersion.MatchString(p.PinVersion()) || strings.Contains(p.Identifier, "@sha256:")
}

// Ref names the package for people: image references already carry their version.
func (p Package) Ref() string {
	if p.RegistryType == "oci" || p.Version == "" {
		return p.Identifier
	}
	return p.Identifier + "@" + p.Version
}

// Entry is a catalogue entry normalised from any source.
type Entry struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Version     string    `json:"version"`
	Repository  string    `json:"repository"`
	Packages    []Package `json:"packages"`
	Remotes     []string  `json:"remotes"`
	Status      string    `json:"status"`
}

// Source is a pluggable catalogue.
type Source interface {
	Search(ctx context.Context, query, cursor string, limit int) (entries []Entry, next string, err error)
}

// Registry is the MCP Registry client.
type Registry struct {
	BaseURL string
	Client  *http.Client
}

type regResponse struct {
	Servers []struct {
		Server struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Version     string `json:"version"`
			Repository  struct {
				URL string `json:"url"`
			} `json:"repository"`
			Packages []struct {
				RegistryType string `json:"registryType"`
				Identifier   string `json:"identifier"`
				Version      string `json:"version"`
				RuntimeHint  string `json:"runtimeHint"`
				Transport    struct {
					Type string `json:"type"`
				} `json:"transport"`
				EnvironmentVariables []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					IsRequired  bool   `json:"isRequired"`
					IsSecret    bool   `json:"isSecret"`
					Default     string `json:"default"`
				} `json:"environmentVariables"`
			} `json:"packages"`
			Remotes []struct {
				URL string `json:"url"`
			} `json:"remotes"`
		} `json:"server"`
		Meta map[string]struct {
			Status string `json:"status"`
		} `json:"_meta"`
	} `json:"servers"`
	Metadata struct {
		NextCursor string `json:"nextCursor"`
	} `json:"metadata"`
}

// Search queries the registry (latest versions only).
func (r *Registry) Search(ctx context.Context, query, cursor string, limit int) ([]Entry, string, error) {
	base := r.BaseURL
	if base == "" {
		base = DefaultRegistry
	}
	cl := r.Client
	if cl == nil {
		cl = &http.Client{Timeout: 20 * time.Second}
	}
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := url.Values{"version": {"latest"}, "limit": {fmt.Sprint(limit)}}
	if query != "" {
		q.Set("search", query)
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/v0/servers?"+q.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("registry returned HTTP %d", resp.StatusCode)
	}
	var rr regResponse
	if err := json.NewDecoder(limitBody(resp)).Decode(&rr); err != nil {
		return nil, "", fmt.Errorf("unexpected registry response: %w", err)
	}
	var out []Entry
	for _, s := range rr.Servers {
		e := Entry{Name: s.Server.Name, Title: s.Server.Title, Description: s.Server.Description, Version: s.Server.Version, Repository: s.Server.Repository.URL}
		for _, m := range s.Meta {
			e.Status = m.Status
		}
		for _, p := range s.Server.Packages {
			pk := Package{RegistryType: p.RegistryType, Identifier: p.Identifier, Version: p.Version, RuntimeHint: p.RuntimeHint, Transport: p.Transport.Type}
			for _, ev := range p.EnvironmentVariables {
				pk.Env = append(pk.Env, EnvVar{Name: ev.Name, Description: ev.Description, Required: ev.IsRequired, Secret: ev.IsSecret, Default: ev.Default})
			}
			e.Packages = append(e.Packages, pk)
		}
		for _, rm := range s.Server.Remotes {
			e.Remotes = append(e.Remotes, rm.URL)
		}
		out = append(out, e)
	}
	return out, rr.Metadata.NextCursor, nil
}

func limitBody(r *http.Response) *limitedBody { return &limitedBody{r: r.Body, n: 8 << 20} }

type limitedBody struct {
	r interface{ Read([]byte) (int, error) }
	n int64
}

func (l *limitedBody) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("registry response too large")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// Local is a curated, offline catalogue.
type Local struct{ Entries []Entry }

// Search filters the curated list.
func (l Local) Search(_ context.Context, query, _ string, limit int) ([]Entry, string, error) {
	var out []Entry
	q := strings.ToLower(query)
	for _, e := range l.Entries {
		if q == "" || strings.Contains(strings.ToLower(e.Name+" "+e.Description), q) {
			out = append(out, e)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, "", nil
}

// Review is what the admin sees before approving.
type Review struct {
	Name            string   `json:"name"`
	Source          string   `json:"source"`
	Version         string   `json:"version"`
	RunsAs          string   `json:"runs_as"`
	NeedsCredential []string `json:"needs_credentials"`
	Capabilities    []string `json:"capabilities"`
	Warnings        []string `json:"warnings"`
	Pinnable        bool     `json:"pinnable"`
	// PullCommand is set for a container image: Syntaxis cannot download images, so the image has
	// to be on the Docker host before the server can run.
	PullCommand string `json:"pull_command,omitempty"`
}

var exactVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+([\-+][\w.\-+]+)?$`)

// Summarise builds a review for one package (index pkg) of an entry.
func Summarise(e Entry, pkg int) (Review, error) {
	if pkg < 0 || pkg >= len(e.Packages) {
		if len(e.Remotes) > 0 {
			return Review{Name: e.Name, Version: e.Version, RunsAs: "remote (hosted by a third party)", Source: e.Repository,
				Warnings: []string{"Remote servers run outside your infrastructure and receive everything the agent sends them. Syntaxis only runs servers in its own gVisor containers, so remote entries cannot be approved."}}, errors.New("mcp: remote servers cannot be run in a sandbox")
		}
		return Review{}, errors.New("mcp: no such package")
	}
	p := e.Packages[pkg]
	r := Review{Name: e.Name, Source: e.Repository, Version: p.PinVersion(), Pinnable: p.Pinned()}
	r.RunsAs = fmt.Sprintf("%s package %s over %s", p.RegistryType, p.Ref(), p.Transport)
	for _, ev := range p.Env {
		if ev.Required || ev.Secret {
			r.NeedsCredential = append(r.NeedsCredential, ev.Name)
		}
	}
	sort.Strings(r.NeedsCredential)
	r.Capabilities = append(r.Capabilities, "executes third-party code in its own sandbox", "its tool output is untrusted content for the agent")
	if len(r.NeedsCredential) > 0 {
		r.Capabilities = append(r.Capabilities, "receives each user's own credentials for: "+strings.Join(r.NeedsCredential, ", ")+" (every user supplies their own; no shared credential is ever sent)")
	}
	r.Capabilities = append(r.Capabilities, "uses the sandbox egress policy for network access")
	if p.Transport != "stdio" {
		r.Warnings = append(r.Warnings, "only stdio servers can be run by Syntaxis; transport is "+p.Transport)
	}
	if !r.Pinnable {
		r.Warnings = append(r.Warnings, "version is not an exact release; it cannot be pinned")
	}
	if e.Status == "deprecated" || e.Status == "deleted" {
		r.Warnings = append(r.Warnings, "the registry marks this server as "+e.Status)
	}
	switch p.RegistryType {
	case "npm", "pypi":
	case "oci":
		r.PullCommand = "docker pull " + p.Identifier
		r.Capabilities = append(r.Capabilities, "runs as a container image that must already be on the Docker host")
		if !strings.Contains(p.Identifier, "@sha256:") && r.Pinnable {
			r.Warnings = append(r.Warnings, "the image is fixed by its version tag, not by a digest: its publisher could move that tag. Pull it yourself and check it first.")
		}
	default:
		r.Warnings = append(r.Warnings, "package type "+p.RegistryType+" is not supported")
	}
	return r, nil
}

// Approval records an admin decision to run a server.
type Approval struct {
	Name    string  `json:"name"`
	Package Package `json:"package"`
	// EnvSecrets maps each server env var to the NAME of a credential in the vault of the user the
	// server runs for (a connection field such as GITHUB_TOKEN, or a secret that user added). It holds
	// no value, and no instance-wide secret is ever involved.
	EnvSecrets map[string]string `json:"env_secrets"`
	// SharedBefore lists env vars that took an instance-wide secret before releases that gave every
	// user their own credentials. Those secrets are no longer sent; the admin is told once.
	SharedBefore []string  `json:"shared_before,omitempty"`
	ApprovedBy   string    `json:"approved_by"`
	At           time.Time `json:"at"`
	Enabled      bool      `json:"enabled"`
	// NoAsk names the tools the admin lets run without asking the user first. What a server says about
	// its own tools is never enough. Approving the server again, for another version say, clears it.
	NoAsk []string `json:"no_ask,omitempty"`
}

// SeenTool is a tool a running server has offered, for the admin to decide about.
type SeenTool struct {
	Name     string `json:"name"`
	ReadOnly bool   `json:"says_read_only"` // the server's own claim
}

const maxSeenTools = 200

func seenKey(name string) string { return "mcp_tools:" + name }

// RecordTools remembers which tools a server offers.
func (a *Approvals) RecordTools(ctx context.Context, name string, tools []SeenTool) {
	if len(tools) > maxSeenTools {
		tools = tools[:maxSeenTools]
	}
	b, _ := json.Marshal(tools)
	if old, _ := a.Store.GetSetting(ctx, seenKey(name), ""); old != string(b) {
		_ = a.Store.SetSetting(ctx, seenKey(name), string(b))
	}
}

// SeenTools lists the tools a server offered when it last ran (none before its first run).
func (a *Approvals) SeenTools(ctx context.Context, name string) []SeenTool {
	raw, _ := a.Store.GetSetting(ctx, seenKey(name), "[]")
	out := []SeenTool{}
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// SetNoAsk sets which of a server's tools run without asking. Only tools the server has offered count.
func (a *Approvals) SetNoAsk(ctx context.Context, admin, name string, tools []string) error {
	m, err := a.load(ctx)
	if err != nil {
		return err
	}
	ap, ok := m[name]
	if !ok {
		return store.ErrNotFound
	}
	seen := map[string]bool{}
	for _, t := range a.SeenTools(ctx, name) {
		seen[t.Name] = true
	}
	ap.NoAsk = nil
	for _, t := range tools {
		if !seen[t] {
			return fmt.Errorf("this server has no tool named %q", t)
		}
		if !slices.Contains(ap.NoAsk, t) {
			ap.NoAsk = append(ap.NoAsk, t)
		}
	}
	sort.Strings(ap.NoAsk)
	m[name] = ap
	if err := a.save(ctx, m); err != nil {
		return err
	}
	_, _ = a.Store.AppendAudit(ctx, admin, "mcp.no-ask", name, strings.Join(ap.NoAsk, ", "))
	return nil
}

// ErrNotApprovable explains why an entry cannot be approved.
var ErrNotApprovable = errors.New("mcp: entry cannot be approved")

// Approvals persists approvals in the settings table.
type Approvals struct {
	Store store.Store
	Now   func() time.Time
}

const settingKey = "mcp_approvals"

func (a *Approvals) load(ctx context.Context) (map[string]Approval, error) {
	raw, err := a.Store.GetSetting(ctx, settingKey, "{}")
	if err != nil {
		return nil, err
	}
	m := map[string]Approval{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("mcp: corrupt approvals: %w", err)
	}
	// approvals written before every credential became per-user are converted once
	if done, _ := a.Store.GetSetting(ctx, migratedKey, ""); done == "" {
		for name, ap := range m {
			migrateCredentials(&ap)
			m[name] = ap
		}
		if err := a.save(ctx, m); err != nil {
			return nil, err
		}
		if err := a.Store.SetSetting(ctx, migratedKey, "1"); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// migratedKey records that older approvals have been converted to per-user credentials.
const migratedKey = "mcp_credentials_per_user"

// userPrefix marked a credential that came from each user's connection, before every credential did.
const userPrefix = "user:"

// migrateCredentials turns an approval written for an older release into the per-user form: a
// "user:NAME" mapping becomes NAME, and a mapping to an instance secret becomes the env var's own
// name, which each user now supplies themselves (the env var is listed in SharedBefore).
func migrateCredentials(ap *Approval) {
	for env, c := range ap.EnvSecrets {
		if name, ok := strings.CutPrefix(c, userPrefix); ok {
			ap.EnvSecrets[env] = name
		} else if c != "" {
			ap.EnvSecrets[env] = env
			ap.SharedBefore = append(ap.SharedBefore, env)
		}
	}
	sort.Strings(ap.SharedBefore)
}

// ClearSharedNotice forgets which env vars used a shared secret, once the admin has been told.
func (a *Approvals) ClearSharedNotice(ctx context.Context, admin string) error {
	m, err := a.load(ctx)
	if err != nil {
		return err
	}
	for name, ap := range m {
		ap.SharedBefore = nil
		m[name] = ap
	}
	_, _ = a.Store.AppendAudit(ctx, admin, "mcp.shared-notice-dismissed", "", "")
	return a.save(ctx, m)
}

// credentialName is the form of a credential name in a user's vault.
var credentialName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// ValidCredentialName reports whether s can name a credential in a user's vault.
func ValidCredentialName(s string) bool { return credentialName.MatchString(s) }

func (a *Approvals) save(ctx context.Context, m map[string]Approval) error {
	b, _ := json.Marshal(m)
	return a.Store.SetSetting(ctx, settingKey, string(b))
}

// Approve records approval after enforcing the safety rules: exact version
// pin, supported package type, stdio transport, and every required credential mapped.
func (a *Approvals) Approve(ctx context.Context, admin string, e Entry, pkg int, envSecrets map[string]string) error {
	rv, err := Summarise(e, pkg)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotApprovable, err)
	}
	p := e.Packages[pkg]
	if !rv.Pinnable || p.Transport != "stdio" || (p.RegistryType != "npm" && p.RegistryType != "pypi" && p.RegistryType != "oci") {
		return fmt.Errorf("%w: %s", ErrNotApprovable, strings.Join(rv.Warnings, "; "))
	}
	// each value names a credential in the vault of the user the server runs for; an env var the
	// package needs and the admin left unmapped takes the credential of its own name
	creds := map[string]string{}
	declared := map[string]EnvVar{}
	for _, ev := range p.Env {
		declared[ev.Name] = ev
	}
	for env, c := range envSecrets {
		if !ValidCredentialName(env) { // an environment variable name has the same plain form
			return fmt.Errorf("%w: %q is not a valid environment variable name", ErrNotApprovable, env)
		}
		c = strings.TrimPrefix(c, userPrefix)
		if !ValidCredentialName(c) {
			return fmt.Errorf("%w: %q is not a valid credential name", ErrNotApprovable, c)
		}
		creds[env] = c
	}
	for _, ev := range p.Env {
		if creds[ev.Name] == "" && ev.Required && ev.Default == "" {
			creds[ev.Name] = ev.Name
		}
	}
	envSecrets = creds
	m, err := a.load(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	p.Version = p.PinVersion() // what an image's tag says is its version is kept as the version
	m[e.Name] = Approval{Name: e.Name, Package: p, EnvSecrets: envSecrets, ApprovedBy: admin, At: now, Enabled: true}
	if err := a.save(ctx, m); err != nil {
		return err
	}
	_ = a.Store.DeleteSetting(ctx, seenKey(e.Name)) // another version may offer other tools
	_, _ = a.Store.AppendAudit(ctx, admin, "mcp.approve", e.Name, p.Ref())
	return nil
}

// List returns approvals by name.
func (a *Approvals) List(ctx context.Context) ([]Approval, error) {
	m, err := a.load(ctx)
	if err != nil {
		return nil, err
	}
	var out []Approval
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Revoke removes an approval.
func (a *Approvals) Revoke(ctx context.Context, admin, name string) error {
	m, err := a.load(ctx)
	if err != nil {
		return err
	}
	if _, ok := m[name]; !ok {
		return store.ErrNotFound
	}
	delete(m, name)
	_ = a.Store.DeleteSetting(ctx, seenKey(name))
	_, _ = a.Store.AppendAudit(ctx, admin, "mcp.revoke", name, "")
	return a.save(ctx, m)
}

var safeIdent = regexp.MustCompile(`^[@A-Za-z0-9][A-Za-z0-9@/._:\-]*$`)

// Owner is the user an MCP server runs for. Its container carries their user id, so the
// resolver and the host firewall apply that user's egress mode to it as to their sandboxes;
// NoNetwork is set when that mode is "none".
type Owner struct {
	UserID    int64
	NoNetwork bool
}

// ContainerSpec builds the hardened spec to run an approved server: its own
// gVisor container, no workspace mount, no host mounts, only the secrets mapped
// to it, the sandbox network under its owner's egress policy, pinned version.
func ContainerSpec(cfg sandbox.Config, ap Approval, secretValues map[string]string, owner Owner) (sandbox.Spec, error) {
	p := ap.Package
	if !safeIdent.MatchString(p.Identifier) || !p.Pinned() {
		return sandbox.Spec{}, fmt.Errorf("%w: unsafe or unpinned package", ErrNotApprovable)
	}
	var cmd []string
	image := cfg.Image
	switch p.RegistryType {
	case "npm":
		cmd = []string{"npx", "--yes", p.Identifier + "@" + p.PinVersion()}
	case "pypi":
		cmd = []string{"uvx", p.Identifier + "==" + p.PinVersion()}
	case "oci":
		image, cmd = p.Identifier, nil
	default:
		return sandbox.Spec{}, fmt.Errorf("%w: unsupported package type", ErrNotApprovable)
	}
	env := map[string]string{}
	for k, secretName := range ap.EnvSecrets {
		v, ok := secretValues[secretName]
		if !ok {
			return sandbox.Spec{}, fmt.Errorf("mcp: secret %q is not available", secretName)
		}
		env[k] = v
	}
	s, err := sandbox.BuildSpec(cfg, owner.UserID, "mcp-"+sanitize(ap.Name), env, owner.NoNetwork)
	if err != nil {
		return s, err
	}
	s.Image, s.Cmd = image, cmd
	// an MCP server never sees any workspace: keep only the shared read-only resolver config
	var keep []sandbox.Mount
	for _, m := range s.Mounts {
		if m.Volume == sandbox.DNSVolume {
			keep = append(keep, m)
		}
	}
	s.Mounts = keep
	s.SecurityOpt = []string{"no-new-privileges:true"} // it builds no images, so Docker's own filter stays
	s.Name = "syntaxis-mcp-" + sanitize(ap.Name)
	s.Labels["io.syntaxis.mcp"] = ap.Name
	return s, sandbox.Validate(s, owner.UserID)
}

func sanitize(s string) string {
	return regexp.MustCompile(`[^a-zA-Z0-9_.-]`).ReplaceAllString(s, "_")
}
