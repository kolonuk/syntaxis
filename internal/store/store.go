// SPDX-License-Identifier: GPL-2.0-or-later

// Package store defines persistence behind the Store interface. The default
// implementation is SQLite (pure Go, WAL). SQL is kept portable (standard
// syntax, `?` placeholders rebound per dialect) so PostgreSQL can be added.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/kolonuk/syntaxis/internal/audit"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("store: not found")

// ErrConflict is returned on unique-constraint violations.
var ErrConflict = errors.New("store: conflict")

// Account kinds. Admins and chat users live in separate tables on purpose.
const (
	KindAdmin = "admin"
	KindUser  = "user"
)

// Account is the shared shape of an admin or chat user for auth code.
type Account struct {
	Kind              string
	ID                int64
	Email             string
	Name              string
	PasswordHash      string
	TOTPSecret        []byte // encrypted by caller
	TOTPEnabled       bool
	Disabled          bool
	CreatedAt         time.Time
	PasswordChangedAt time.Time
	Remind2FAAfter    time.Time // users only
}

// User is a chat user including quota/policy fields.
type User struct {
	Account
	QuotaDailyTokens   int64
	QuotaMonthlyTokens int64
	MaxSessions        int
	EgressMode         string // "" = instance default
	AllowedModels      []string
	CloudToolsDisabled bool
	TerminalDisabled   bool // admin switch: this user may not open an interactive terminal
	QuotaCPUMinutes    int64
	QuotaUploadMB      int64  // daily upload total in MiB; 0 follows the level, group and instance, -1 is unlimited
	UploadsDisabled    bool   // admin switch: this user may not upload files
	Level              string // "user" | "poweruser" | "admin"
	GroupID            int64  // 0 = no group
}

// User levels.
const (
	LevelUser      = "user"
	LevelPowerUser = "poweruser"
	LevelAdmin     = "admin"
)

// PolicyData is a set of permissions and settings that a level or a group can carry. Every
// field is optional: nil/zero means "not set here", and the next layer decides.
type PolicyData struct {
	DailyTokens   int64    `json:"daily_tokens,omitempty"`
	MonthlyTokens int64    `json:"monthly_tokens,omitempty"`
	MaxSessions   int      `json:"max_sessions,omitempty"`
	CPUMinutes    int64    `json:"cpu_minutes,omitempty"`
	EgressMode    string   `json:"egress_mode,omitempty"`
	AllowedModels []string `json:"allowed_models,omitempty"`
	NoTerminal    bool     `json:"no_terminal,omitempty"`
	NoCloudTools  bool     `json:"no_cloud_tools,omitempty"`
	DailyUploadMB int64    `json:"daily_upload_mb,omitempty"` // daily upload total in MiB; -1 unlimited
	NoUploads     bool     `json:"no_uploads,omitempty"`
}

// Connection is the record of one user's connection to an external service. The credentials
// themselves are secrets in the user's vault; Settings holds the non-secret fields.
type Connection struct {
	UserID    int64
	Kind      string
	Account   string
	Detail    string
	Settings  map[string]string
	CheckedAt time.Time
	// Sessions says which sessions are given the credentials (see Secret.Sessions). PutConnection uses
	// it only for a new connection; SetConnectionSessions changes it.
	Sessions string
}

// Automation starts a run by itself: on a schedule, when a webhook is called, or when a watch finds
// something new. It belongs to one user and runs as them, with their limits.
type Automation struct {
	ID         string
	UserID     int64
	Name       string
	Enabled    bool
	Trigger    string // "schedule" | "webhook" | "watch"
	Config     map[string]string
	Prompt     string
	Model      string
	Autonomy   string
	Repo       string // JSON repository spec, or ""
	Notify     map[string]string
	TokenHash  string
	State      string
	NextRunAt  time.Time
	LastRunAt  time.Time
	LastStatus string
	LastError  string
	FailCount  int
	CreatedAt  time.Time
}

// AutomationRun is one start of an automation.
type AutomationRun struct {
	ID           int64
	AutomationID string
	SessionID    string
	StartedAt    time.Time
	Source       string
	Detail       string
}

// APIToken is a personal API token. The token itself is never stored, only its hash.
type APIToken struct {
	ID         int64
	UserID     int64
	Name       string
	Prefix     string // the first characters, to recognise it in a list
	Scope      string // "read" or "run"
	CreatedAt  time.Time
	ExpiresAt  time.Time // zero = does not expire
	LastUsedAt time.Time
	RevokedAt  time.Time
}

// Share is a disposable read-only link to a session.
type Share struct {
	ID           string
	SessionID    string
	UserID       int64
	Name         string
	TokenHash    string
	TokenEnc     []byte
	IncludeTools bool
	CreatedAt    time.Time
	ExpiresAt    time.Time
	Revoked      bool
	Views        int
	LastViewAt   time.Time
}

// CheckpointMark ties a workspace checkpoint to the point in a conversation where it was taken, so
// restoring can also rewind the conversation.
type CheckpointMark struct {
	UserID    int64
	Workspace string // checkpoints are numbered per workspace
	Seq       int
	SessionID string
	MessageID int64
	Label     string
	CreatedAt time.Time
}

// Policy is a named PolicyData: a user level ("level") or a user group ("group").
type Policy struct {
	ID   int64
	Kind string // "level" | "group"
	Name string
	Data PolicyData
}

// AuthSession is a server-side login session.
type AuthSession struct {
	IDHash     string
	Kind       string
	OwnerID    int64
	CSRF       string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	PendingMFA bool
	IP         string
}

// Token is a single-use invite/reset token (stored hashed).
type Token struct {
	Hash      string
	Kind      string
	UserID    int64
	ExpiresAt time.Time
	UsedAt    time.Time
}

// AttemptRule says how many attempts are allowed within a window and how long the lock after them lasts.
type AttemptRule struct {
	Max     int
	Window  time.Duration
	Lockout time.Duration
}

// Attempt tracks failed logins for rate limiting.
type Attempt struct {
	Key         string
	Failures    int
	WindowStart time.Time
	LockedUntil time.Time
}

// Provider is a configured LLM provider.
type Provider struct {
	ID          int64
	Name        string
	Kind        string
	BaseURL     string
	APIKeyEnc   []byte
	Concurrency int
	Enabled     bool
	// OwnerID is 0 for a provider the admin manages, or the user who brought it (a hosted service
	// with that user's own key). Name is unique across both; a user's is "@<id>:<DisplayName>".
	OwnerID     int64
	DisplayName string
}

// ImageTemplate is an environment an admin has approved.
type ImageTemplate struct {
	Name        string
	Image       string
	Matches     []string
	Description string
	Managed     bool      // built from the catalog by Syntaxis, so it may be removed when unused
	LastUsed    time.Time // when a session last started in it (zero = never)
}

// Probe is the result of a live check of a model server.
type Probe struct {
	ProviderID int64
	Model      string // "" for a result about the provider
	Kind       string // "tools" | "streaming"
	OK         bool
	Detail     string
	At         time.Time
}

// Model is a discovered model on a provider.
type Model struct {
	ID              int64
	ProviderID      int64
	Name            string
	Enabled         bool
	ContextOverride int
	Digest          string
	ToolsSupported  int // -1 unknown, 0 no, 1 yes
	Recommended     bool
	SeenAt          time.Time
}

// ChatSession is one agent session.
type ChatSession struct {
	ID         string
	UserID     int64
	Title      string
	ProviderID int64
	Model      string
	Autonomy   string
	State      string
	SandboxID  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	TokensIn   int64
	TokensOut  int64
	// Repo is the repository this session works on, if it was started from one.
	RepoKind   string // "github", "gitlab", "gitea"
	RepoName   string // owner/name
	RepoURL    string // https clone address
	RepoBranch string // the working branch the agent commits to
	RepoBase   string // the branch to merge into
	// PlanMode makes the agent propose a plan first; nothing is changed until the user approves it.
	PlanMode  bool
	PlanState string // "" | "proposed" | "approved"
	PlanText  string
	// BatchID groups attempts at the same task that were started together to be compared.
	BatchID string
	// Image is the sandbox image this session runs in ("" = the default); EnvNote says why.
	Image, EnvNote string
	// Grade is the sandbox grade an administrator granted this session: "gvisor" (the default),
	// "docker". GradeKVM says /dev/kvm was granted with it. Only SetSessionGrade changes them, so
	// updating a session can never raise or lower its grade by accident.
	Grade    string
	GradeKVM bool
	// Workspace names the session's workspace volume: the id of the session it was made for, or empty for
	// the one volume per user that sessions made before this shared. It is set when the session is made.
	Workspace string
}

// GradeRequest is a user's request for a higher sandbox grade for one session, and what an
// administrator decided.
type GradeRequest struct {
	ID        string
	SessionID string
	UserID    int64
	Grade     string
	KVM       bool
	Reason    string
	// State is open, granted, refused, withdrawn or revoked.
	State        string
	GrantedGrade string
	GrantedKVM   bool
	Note         string // the administrator's note
	DecidedBy    string
	CreatedAt    time.Time
	DecidedAt    time.Time
}

// GradeRequestFilter narrows ListGradeRequests; zero fields match everything.
type GradeRequestFilter struct {
	UserID    int64
	SessionID string
	State     string
}

// MemoryNote is a note the agent keeps across sessions.
type MemoryNote struct {
	ID        int64
	UserID    int64
	Scope     string // "user" or "repo"
	ScopeKey  string // owner/name for a repo note
	Content   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Message is a stored conversation message.
type Message struct {
	ID         int64
	SessionID  string
	Branch     int
	Abandoned  bool
	Role       string
	Content    string
	ToolCalls  string
	ToolCallID string
	TokensIn   int
	TokensOut  int
	CreatedAt  time.Time
}

// Usage is a per-day token usage row.
type Usage struct {
	UserID         int64
	Day            string
	TokensIn       int64
	TokensOut      int64
	SandboxSeconds int64
	CPUSeconds     int64 // CPU time actually used by the sandbox processes
	UploadBytes    int64 // bytes of files uploaded today
}

// Secret is an encrypted secret row.
type Secret struct {
	ID         int64
	Scope      string // "instance" | "user"
	OwnerID    int64
	Name       string
	Ciphertext []byte
	CreatedAt  time.Time
	// Sessions says which sessions' commands are given a user's secret: "*" for every session, or a JSON
	// list of repositories. PutSecret uses it only for a new secret (none when empty);
	// SetSecretSessions changes it.
	Sessions string
}

// EgressEntry is a sandbox network metadata record.
type EgressEntry struct {
	ID        int64
	Time      time.Time
	UserID    int64
	SessionID string
	DestHost  string
	DestIP    string
	Port      int
	Protocol  string
	Bytes     int64
	Allowed   bool
	DNS       bool
}

// Benchmark is a stored benchmark result (admin only).
type Benchmark struct {
	ID      int64
	ModelID int64
	Time    time.Time
	Digest  string
	Result  string
}

// Store is the persistence interface.
type Store interface {
	Close() error

	// accounts (kind selects admins or users table)
	CreateAccount(ctx context.Context, a Account) (int64, error)
	GetAccountByEmail(ctx context.Context, kind, email string) (*Account, error)
	GetAccount(ctx context.Context, kind string, id int64) (*Account, error)
	UpdateAccount(ctx context.Context, a Account) error
	CountAccounts(ctx context.Context, kind string) (int, error)
	// DeleteAccount removes an admin account with its sessions, recovery codes and setup links.
	DeleteAccount(ctx context.Context, kind string, id int64) error
	ListAccounts(ctx context.Context, kind string) ([]Account, error)

	// chat-user policy
	GetUser(ctx context.Context, id int64) (*User, error)
	UpdateUserPolicy(ctx context.Context, u User) error
	ListUsers(ctx context.Context) ([]User, error)

	// automations
	CreateAutomation(ctx context.Context, a Automation) error
	UpdateAutomation(ctx context.Context, a Automation) error
	GetAutomation(ctx context.Context, id string) (*Automation, error)
	ListAutomations(ctx context.Context, userID int64) ([]Automation, error)
	DueAutomations(ctx context.Context, now time.Time, limit int) ([]Automation, error)
	DeleteAutomation(ctx context.Context, id string) error
	AddAutomationRun(ctx context.Context, r AutomationRun) error
	ListAutomationRuns(ctx context.Context, automationID string, limit int) ([]AutomationRun, error)
	CountAutomationRunsSince(ctx context.Context, automationID string, since time.Time) (int, error)

	// checkpoint marks
	PutCheckpointMark(ctx context.Context, m CheckpointMark) error
	GetCheckpointMark(ctx context.Context, userID int64, workspace string, seq int) (*CheckpointMark, error)
	ListCheckpointMarks(ctx context.Context, userID int64, workspace string) ([]CheckpointMark, error)

	// shared session links
	CreateAPIToken(ctx context.Context, t APIToken, hash string) (int64, error)
	GetAPITokenByHash(ctx context.Context, hash string) (*APIToken, error)
	ListAPITokens(ctx context.Context, userID int64) ([]APIToken, error)
	RevokeAPIToken(ctx context.Context, userID, id int64, at time.Time) error
	RevokeAPITokensFor(ctx context.Context, userID int64, at time.Time) (int64, error)
	DeleteAPIToken(ctx context.Context, userID, id int64) error
	TouchAPIToken(ctx context.Context, id int64, at time.Time) error
	CreateShare(ctx context.Context, s Share) error
	GetShareByHash(ctx context.Context, hash string) (*Share, error)
	GetShare(ctx context.Context, id string) (*Share, error)
	ListShares(ctx context.Context, userID int64) ([]Share, error)
	RevokeShare(ctx context.Context, id string) error
	RecordShareView(ctx context.Context, id string, at time.Time) error
	CountActiveShares(ctx context.Context, userID int64, now time.Time) (int, error)

	// connections to external services (per user)
	ListConnections(ctx context.Context, userID int64) ([]Connection, error)
	PutConnection(ctx context.Context, c Connection) error
	DeleteConnection(ctx context.Context, userID int64, kind string) error

	// levels and groups
	ListPolicies(ctx context.Context, kind string) ([]Policy, error)
	GetPolicy(ctx context.Context, kind, name string) (*Policy, error)
	GetPolicyByID(ctx context.Context, id int64) (*Policy, error)
	UpsertPolicy(ctx context.Context, p Policy) (int64, error)
	DeletePolicy(ctx context.Context, id int64) error

	// Reseal passes every value sealed with the master key through fn, all or nothing (key rotation).
	Reseal(ctx context.Context, settings []string, fn func(Sealed) ([]byte, error)) error

	// workspaces and which sessions may use a credential
	SetWorkspaceBytes(ctx context.Context, sessionID string, n int64) error
	WorkspaceBytes(ctx context.Context, userID int64) (int64, error)
	ListWorkspaces(ctx context.Context, userID int64) ([]Workspace, error)
	OrphanWorkspaces(ctx context.Context) ([]Workspace, error)
	WorkspaceRemoved(ctx context.Context, userID int64, name string) error
	SetSecretSessions(ctx context.Context, scope string, ownerID int64, name, sessions string) error
	SetConnectionSessions(ctx context.Context, userID int64, kind, sessions string) error

	// UseTOTPStep records that an account used the two-factor code of a time step. It is false when that
	// step or a later one has been used already.
	UseTOTPStep(ctx context.Context, kind string, id, step int64) (bool, error)

	// recovery codes
	ReplaceRecoveryCodes(ctx context.Context, kind string, id int64, hashes []string) error
	UseRecoveryCode(ctx context.Context, kind string, id int64, hash string) (bool, error)
	CountRecoveryCodes(ctx context.Context, kind string, id int64) (int, error)

	// single-use tokens
	PutToken(ctx context.Context, t Token) error
	ConsumeToken(ctx context.Context, hash, kind string, now time.Time) (*Token, error)
	PeekToken(ctx context.Context, hash, kind string, now time.Time) (*Token, error)

	// auth sessions
	PutAuthSession(ctx context.Context, s AuthSession) error
	GetAuthSession(ctx context.Context, idHash string) (*AuthSession, error)
	UpdateAuthSession(ctx context.Context, s AuthSession) error
	DeleteAuthSession(ctx context.Context, idHash string) error
	DeleteAuthSessionsFor(ctx context.Context, kind string, ownerID int64) error
	PurgeExpiredAuthSessions(ctx context.Context, now time.Time) (int64, error)

	// login attempts
	GetAttempt(ctx context.Context, key string) (*Attempt, error)
	// ReserveAttempt counts an attempt for every key before it is checked, all or none: ok is false (and
	// nothing is counted) when any of them is locked. locked names the keys this attempt used up.
	ReserveAttempt(ctx context.Context, rule AttemptRule, now time.Time, keys ...string) (ok bool, locked []string, err error)
	// ReleaseAttempt takes back one counted attempt (it turned out not to be a failure).
	ReleaseAttempt(ctx context.Context, rule AttemptRule, key string) error
	ClearAttempt(ctx context.Context, key string) error

	// providers + models
	UpsertProvider(ctx context.Context, p Provider) (int64, error)
	SetProbe(ctx context.Context, p Probe) error
	// memory notes (every call is scoped to one user)
	ListMemory(ctx context.Context, userID int64) ([]MemoryNote, error)
	AddMemory(ctx context.Context, n MemoryNote) (int64, error)
	UpdateMemory(ctx context.Context, userID, id int64, content string, at time.Time) error
	DeleteMemory(ctx context.Context, userID, id int64) error
	ListImageTemplates(ctx context.Context) ([]ImageTemplate, error)
	UpsertImageTemplate(ctx context.Context, t ImageTemplate) error
	DeleteImageTemplate(ctx context.Context, name string) error
	TouchImageTemplate(ctx context.Context, image string, at time.Time) error
	ImageInUse(ctx context.Context, image string) (bool, error)
	ListProbes(ctx context.Context) ([]Probe, error)
	// ListProviders returns the admin's providers only; a user's own are never in it.
	ListProviders(ctx context.Context) ([]Provider, error)
	// ListUserProviders returns the providers users brought: one user's (ownerID > 0) or everyone's (0).
	ListUserProviders(ctx context.Context, ownerID int64) ([]Provider, error)
	GetProvider(ctx context.Context, id int64) (*Provider, error)
	DeleteProvider(ctx context.Context, id int64) error
	UpsertModel(ctx context.Context, m Model) (int64, error)
	// ListModels lists one provider's models; providerID 0 lists the admin providers' models only.
	ListModels(ctx context.Context, providerID int64) ([]Model, error)
	SetModelEnabled(ctx context.Context, id int64, enabled bool) error
	SetModelContext(ctx context.Context, id int64, tokens int) error
	SetModelRecommended(ctx context.Context, id int64, rec bool) error
	GetModel(ctx context.Context, id int64) (*Model, error)

	// chat sessions + messages
	CreateChatSession(ctx context.Context, s ChatSession) error
	GetChatSession(ctx context.Context, id string) (*ChatSession, error)
	ListChatSessions(ctx context.Context, userID int64) ([]ChatSession, error)
	ListAllChatSessions(ctx context.Context) ([]ChatSession, error)
	UpdateChatSession(ctx context.Context, s ChatSession) error
	SetSessionAutonomy(ctx context.Context, id, autonomy string) error
	DeleteChatSession(ctx context.Context, id string) error
	// SetSessionGrade is the only way a session's sandbox grade changes.
	SetSessionGrade(ctx context.Context, id, grade string, kvm bool) error
	CreateGradeRequest(ctx context.Context, r GradeRequest) error
	GetGradeRequest(ctx context.Context, id string) (*GradeRequest, error)
	ListGradeRequests(ctx context.Context, f GradeRequestFilter) ([]GradeRequest, error)
	UpdateGradeRequest(ctx context.Context, r GradeRequest) error
	AppendMessage(ctx context.Context, m Message) (int64, error)
	ListMessages(ctx context.Context, sessionID string, includeAbandoned bool) ([]Message, error)
	AbandonMessagesAfter(ctx context.Context, sessionID string, afterID int64) (int64, error)

	// usage
	AddUsage(ctx context.Context, userID int64, day string, in, out, sandboxSeconds int64) error
	// AddUploadBytes accumulates the size of files a user uploaded today.
	AddUploadBytes(ctx context.Context, userID int64, day string, n int64) error
	// AddCPUSeconds accumulates CPU time used by a user's sandboxes today.
	AddCPUSeconds(ctx context.Context, userID int64, day string, seconds int64) error
	GetUsage(ctx context.Context, userID int64, day string) (*Usage, error)
	SumUsage(ctx context.Context, userID int64, dayPrefix string) (*Usage, error)
	ResetUsage(ctx context.Context, userID int64, day string) error

	// secrets
	PutSecret(ctx context.Context, s Secret) error
	GetSecret(ctx context.Context, scope string, ownerID int64, name string) (*Secret, error)
	ListSecrets(ctx context.Context, scope string, ownerID int64) ([]Secret, error)
	DeleteSecret(ctx context.Context, scope string, ownerID int64, name string) error

	// audit (hash chained)
	AppendAudit(ctx context.Context, actor, action, target, detail string) (audit.Entry, error)
	ListAudit(ctx context.Context, limit int) ([]audit.Entry, error)

	// egress log
	AddEgress(ctx context.Context, e EgressEntry) error
	ListEgress(ctx context.Context, userID int64, limit int) ([]EgressEntry, error)

	// benchmarks
	AddBenchmark(ctx context.Context, modelID int64, digest, resultJSON string) error
	ListBenchmarks(ctx context.Context, modelID int64) ([]Benchmark, error)

	// settings
	GetSetting(ctx context.Context, key, def string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
	// DeleteSetting removes a saved value so the environment's (or the default) applies again.
	DeleteSetting(ctx context.Context, key string) error
}
