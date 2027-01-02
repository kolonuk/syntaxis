// SPDX-License-Identifier: GPL-2.0-or-later

// Package server wires everything into two HTTP handlers: the chat-user app
// and the admin app. They share no routes, cookies or credentials.
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kolonuk/syntaxis/internal/auth"
	"github.com/kolonuk/syntaxis/internal/config"
	"github.com/kolonuk/syntaxis/internal/connections"
	"github.com/kolonuk/syntaxis/internal/egress"
	"github.com/kolonuk/syntaxis/internal/health"
	"github.com/kolonuk/syntaxis/internal/lifecycle"
	"github.com/kolonuk/syntaxis/internal/mail"
	"github.com/kolonuk/syntaxis/internal/mcp"
	"github.com/kolonuk/syntaxis/internal/provider"
	"github.com/kolonuk/syntaxis/internal/quota"
	"github.com/kolonuk/syntaxis/internal/safehttp"
	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/secrets"
	"github.com/kolonuk/syntaxis/internal/signing"
	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/update"
	"github.com/kolonuk/syntaxis/internal/watch"
)

// Cookie names differ per account kind so a cookie can never be replayed
// across the two apps.
const (
	CookieUser  = "syx_user"
	CookieAdmin = "syx_admin"
)

// App holds shared dependencies.
type App struct {
	hookMu    sync.Mutex
	hookTimes map[string]time.Duration // session id to time its hooks have run
	Cfg       *config.Config
	Store     store.Store
	Auth      *auth.Service
	Quota     *quota.Service
	Secrets   *secrets.Service
	Signing   *signing.Service
	Mail      mail.Mailer
	Health    *health.Engine
	Sandbox   *sandbox.Manager // may be nil (sandboxes unavailable)
	// FirewallState describes the running sandboxes and allowlisted addresses for the host
	// firewall sync service; nil when the resolver is not running.
	FirewallState func(ctx context.Context) ([]egress.SandboxEntry, []egress.HostEntry)
	fwMu          sync.Mutex
	fwSeen        time.Time
	// WatchClient makes the requests watches need; it refuses private addresses.
	WatchClient *http.Client
	Updates     *update.Source // where releases are looked up; nil = the project's own
	updAgent    updateAgent
	Connections *connections.Registry // the services users can connect their own accounts to
	Terms       *Terminals            // open interactive terminals
	Monitor     *sandbox.Monitor      // CPU/memory sampling and limits; may be nil
	Log         *slog.Logger
	Runs        *Runs
	Web         http.Handler // embedded frontend (may be nil)
	Now         func() time.Time
	RunAgent    RunFunc
	Queues      *Queues
	benchRuns   sync.Map // model id -> benchRun: running benchmarks and ones that could not start
	MCPSource   mcp.Source
	Lifecycle   *lifecycle.Job
	AdminWeb    http.Handler
	NewProvider func(p *store.Provider) (provider.Provider, error)
	// userProviderTest lets tests run a user's provider on this machine (http, loopback). Never set in production.
	userProviderTest bool
	// TerminalRecheck is how often open terminals re-check their sign-in (0 = default).
	TerminalRecheck time.Duration

	mu         sync.Mutex
	healthSnap []health.Finding
	// RefreshHealth, when set, re-runs the health checks. Changes that the findings depend on (the
	// configuration, the admin accounts) call it so Health is not stale until the next scheduled run.
	RefreshHealth func()

	resets      chan struct{} // password reset emails being sent
	restartMu   sync.Mutex
	restartKeys map[string]time.Time // options saved since start that need a restart to take effect
}

// New builds an App; callers set optional fields afterwards.
func New(cfg *config.Config, st store.Store, as *auth.Service, q *quota.Service, sec *secrets.Service, m mail.Mailer, log *slog.Logger) *App {
	if log == nil {
		log = slog.Default()
	}
	a := &App{Cfg: cfg, Store: st, Auth: as, Quota: q, Secrets: sec, Mail: m, Log: log, Health: health.NewEngine(health.DefaultThresholds()), Now: time.Now}
	a.Runs = NewRuns()
	a.resets = make(chan struct{}, 16)
	a.Terms = NewTerminals()
	a.Connections = connections.New(a.ConnectionsClient())
	a.WatchClient = watch.NewClient()
	return a
}

// ConnectionsClient is the HTTP client for users' connections: public addresses only, plus
// any private ranges in SYNTAXIS_CONNECTIONS_ALLOW_PRIVATE (never loopback or link-local).
func (a *App) ConnectionsClient() *http.Client {
	allow, err := safehttp.ParseAllow(a.Cfg.ConnectionsAllowPrivate)
	if err != nil {
		a.Log.Warn("ignoring SYNTAXIS_CONNECTIONS_ALLOW_PRIVATE", "err", err)
		allow = nil
	}
	return safehttp.NewClient(15*time.Second, allow...)
}

// ---- helpers ----

type ctxKey int

const keyPrincipal ctxKey = 1

func principal(r *http.Request) *auth.Principal {
	p, _ := r.Context().Value(keyPrincipal).(*auth.Principal)
	return p
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// clientIP is the address a request came from, for sign-in limits and the log. X-Forwarded-For counts
// only when a trusted proxy sent the request, and is read from its end: each proxy adds the address it
// saw, so what the last trusted proxy added is real and anything before that may have been typed by the
// client. The first address from the end that is not a trusted proxy is the client.
func clientIP(r *http.Request, trusted []string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !isTrusted(host, trusted) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if h, _, err := net.SplitHostPort(hop); err == nil {
			hop = h // some proxies add the port
		}
		ip, err := netip.ParseAddr(strings.Trim(hop, "[]"))
		if err != nil {
			break // not something a proxy writes: believe nothing from here on
		}
		host = ip.Unmap().WithZone("").String()
		if !isTrusted(host, trusted) {
			break
		}
	}
	return host
}

func isTrusted(host string, trusted []string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, t := range trusted {
		if p, err := netip.ParsePrefix(t); err == nil && p.Contains(ip) {
			return true
		}
		if a, err := netip.ParseAddr(t); err == nil && a == ip {
			return true
		}
	}
	return false
}

func (a *App) secureCookie() bool { return strings.HasPrefix(a.Cfg.BaseURL, "https://") }

func (a *App) setCookie(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: a.secureCookie(), SameSite: http.SameSiteStrictMode,
		Expires: a.Now().Add(ttl), MaxAge: int(ttl.Seconds())})
}

func (a *App) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", HttpOnly: true, Secure: a.secureCookie(), SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// ---- middleware ----

const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; worker-src 'self'; manifest-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func (a *App) secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if a.secureCookie() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, code: 200}
		next.ServeHTTP(sw, r)
		// the host's firewall-sync service polls once a second; logging each poll would be 86,000
		// lines a day of nothing. Failures are still logged.
		if sw.code == http.StatusOK && strings.HasPrefix(r.URL.Path, "/internal/firewall") {
			return
		}
		a.Log.Info("http", "method", r.Method, "path", logPath(r.URL.Path), "status", sw.code, "ms", time.Since(start).Milliseconds())
	})
}

// logPath is a request path as it may be logged. The address of a webhook and of a shared link holds the
// secret that opens it, so everything from there on is left out.
func logPath(p string) string {
	const hidden = "[hidden]"
	seg := strings.Split(strings.TrimLeft(p, "/"), "/")
	for i, s := range seg {
		keep := -1
		switch s {
		case "hooks": // /hooks/{id}/{token}; /api/hooks and /api/users/{id}/hooks have nothing after them
			keep = i + 2
		case "shared", "s": // /api/shared/{token} and the page that shows it, /s/{token}
			keep = i + 1
		}
		if keep >= 0 && keep < len(seg) {
			return "/" + strings.Join(append(append([]string{}, seg[:keep]...), hidden), "/")
		}
	}
	return p
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController (and WebSocket upgrades) reach the real writer.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Hijack supports WebSocket upgrades.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijacking is not supported")
	}
	s.code = http.StatusSwitchingProtocols
	return h.Hijack()
}

// sameOrigin rejects cross-origin state-changing requests (strict same-origin).
func (a *App) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true // non-browser clients; CSRF token still required
	}
	return strings.TrimRight(o, "/") == "http://"+r.Host || strings.TrimRight(o, "/") == "https://"+r.Host
}

func isSafe(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// requireAuth authenticates the cookie for kind, enforces CSRF on unsafe methods.
func (a *App) requireAuth(kind string) func(http.Handler) http.Handler {
	cookie := CookieUser
	if kind == store.KindAdmin {
		cookie = CookieAdmin
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := r.Cookie(cookie)
			if err != nil {
				// a personal API token: the chat app only, never with a cookie, never for settings
				if raw := bearerToken(r); raw != "" && kind == store.KindUser {
					p, tok, terr := a.authenticateToken(r.Context(), raw)
					if terr != nil {
						writeErr(w, http.StatusUnauthorized, "invalid or expired token")
						return
					}
					if !tokenAllowed(tok.Scope, r.Method, r.URL.Path) {
						writeErr(w, http.StatusForbidden, "this token's scope does not allow that")
						return
					}
					if !isSafe(r.Method) {
						_, _ = a.Store.AppendAudit(r.Context(), fmt.Sprintf("token:%d", tok.ID), "api.request", fmt.Sprintf("user:%d", tok.UserID), r.Method+" "+r.URL.Path)
					}
					ctx := context.WithValue(context.WithValue(r.Context(), keyPrincipal, p), ctxTokenKey{}, tok)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
				writeErr(w, http.StatusUnauthorized, "not signed in")
				return
			}
			p, err := a.Auth.Authenticate(r.Context(), kind, c.Value)
			if err != nil {
				writeErr(w, http.StatusUnauthorized, "not signed in")
				return
			}
			if !isSafe(r.Method) {
				if !a.sameOrigin(r) || !auth.CheckCSRF(p.Session, r.Header.Get("X-CSRF-Token")) {
					writeErr(w, http.StatusForbidden, "invalid CSRF token")
					return
				}
			}
			ctx := context.WithValue(r.Context(), keyPrincipal, p)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// publicPost guards unauthenticated state-changing endpoints with the same-origin check.
func (a *App) publicPost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.sameOrigin(r) {
			writeErr(w, http.StatusForbidden, "cross-origin request refused")
			return
		}
		next(w, r)
	}
}

// ---- shared auth endpoints (parameterised by kind) ----

type loginBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (a *App) cookieFor(kind string) string {
	if kind == store.KindAdmin {
		return CookieAdmin
	}
	return CookieUser
}

func (a *App) handleLogin(kind string) http.HandlerFunc {
	return a.publicPost(func(w http.ResponseWriter, r *http.Request) {
		var b loginBody
		if !decode(w, r, &b) {
			return
		}
		res, err := a.Auth.Login(r.Context(), kind, b.Email, b.Password, clientIP(r, a.Cfg.ProxyAuth.Trusted))
		switch {
		case errors.Is(err, auth.ErrLocked):
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		case err != nil:
			writeErr(w, http.StatusUnauthorized, auth.ErrInvalidCredentials.Error())
			return
		}
		ttl := auth.SessionTTL
		if res.NeedsMFA {
			ttl = auth.PendingMFATTL
		}
		a.setCookie(w, a.cookieFor(kind), res.SessionToken, ttl)
		writeJSON(w, http.StatusOK, a.loginJSON(r, res))
	})
}

func (a *App) loginJSON(r *http.Request, res *auth.LoginResult) map[string]any {
	return map[string]any{
		"needs_mfa": res.NeedsMFA, "must_change_password": res.MustChangePassword, "must_setup_2fa": res.MustSetup2FA,
		"remind_2fa": res.Remind2FA, "password_days_left": res.PasswordDaysLeft, "csrf": res.CSRF,
		"name": res.Account.Name,
	}
}

func (a *App) handleMFA(kind string) http.HandlerFunc {
	return a.publicPost(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Code string `json:"code"`
		}
		if !decode(w, r, &b) {
			return
		}
		c, err := r.Cookie(a.cookieFor(kind))
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "not signed in")
			return
		}
		res, err := a.Auth.VerifyMFA(r.Context(), kind, c.Value, b.Code, clientIP(r, a.Cfg.ProxyAuth.Trusted))
		switch {
		case errors.Is(err, auth.ErrLocked):
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		case err != nil:
			writeErr(w, http.StatusUnauthorized, "invalid code")
			return
		}
		a.setCookie(w, a.cookieFor(kind), res.SessionToken, auth.SessionTTL)
		must, left := a.Auth.RotationStatus(r.Context(), res.Account)
		out := a.loginJSON(r, res)
		out["must_change_password"], out["password_days_left"] = must, left
		writeJSON(w, http.StatusOK, out)
	})
}

func (a *App) handleLogout(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(a.cookieFor(kind)); err == nil {
			_ = a.Auth.Logout(r.Context(), c.Value)
		}
		a.clearCookie(w, a.cookieFor(kind))
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (a *App) handleLogoutAll(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	_ = a.Auth.LogoutEverywhere(r.Context(), p.Account.Kind, p.Account.ID)
	a.clearCookie(w, a.cookieFor(p.Account.Kind))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handle2FABegin(w http.ResponseWriter, r *http.Request) {
	s, err := a.Auth.BeginTOTP(r.Context(), principal(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resp := map[string]string{"secret": s.Secret, "url": s.URL}
	// the QR code saves typing the key; if it cannot be drawn the key and link still work
	if img, err := qrDataURL(s.URL); err == nil {
		resp["qr"] = img
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handle2FAConfirm(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &b) {
		return
	}
	codes, err := a.Auth.ConfirmTOTP(r.Context(), principal(r), b.Code)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.refreshHealth() // an admin finishing 2FA clears the "no 2FA" finding at once
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (a *App) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Current string `json:"current"`
		New     string `json:"new"`
		// KeepTokens leaves the user's API tokens working; without it they are revoked.
		KeepTokens bool `json:"keep_tokens"`
	}
	if !decode(w, r, &b) {
		return
	}
	p := principal(r)
	if err := a.Auth.ChangePassword(r.Context(), p, b.Current, b.New, b.KeepTokens); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, auth.ErrInvalidCredentials) {
			code = http.StatusUnauthorized
		}
		writeErr(w, code, err.Error())
		return
	}
	a.clearCookie(w, a.cookieFor(p.Account.Kind)) // all sessions were revoked; sign in again
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func chiParam(r *http.Request, k string) string { return chi.URLParam(r, k) }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// decodeOptional decodes a body if present; empty bodies are fine.
func decodeOptional(r *http.Request, v any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}
