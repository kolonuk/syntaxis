// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kolonuk/syntaxis/internal/redact"
	"github.com/kolonuk/syntaxis/internal/secrets"
	"github.com/kolonuk/syntaxis/internal/store"
)

// Which sessions are given a credential. Everything a session's commands can read, the code in its
// repository can read too (a build script, a test, a dependency's install step), so a credential goes
// only where its owner sent it:
//
//   - a secret, or a connection to a cloud service: every session, or sessions on chosen repositories;
//   - a connection to a git service: always sessions on that service's own repositories (they need it
//     to clone and push), and every other session only if its owner says so.
//
// A new one starts with no session chosen. What is withheld is still removed from output.

const (
	everySession  = "*" // how "every session" is stored
	maxScopeRepos = 50
)

// credScope is a stored choice of sessions.
type credScope struct {
	Every bool     `json:"every_session"`
	Repos []string `json:"repos"` // "github:owner/name"
}

// parseScope reads a stored choice. Anything it does not understand means no session.
func parseScope(raw string) credScope {
	c := credScope{Repos: []string{}}
	if raw == everySession {
		c.Every = true
		return c
	}
	var l []string
	if json.Unmarshal([]byte(raw), &l) == nil && l != nil {
		c.Repos = l
	}
	return c
}

func (c credScope) stored() string {
	if c.Every {
		return everySession
	}
	l := c.Repos
	if l == nil {
		l = []string{}
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func repoKey(kind, fullName string) string { return kind + ":" + strings.ToLower(fullName) }

// allows says whether a session is one of those chosen.
func (c credScope) allows(s *store.ChatSession) bool {
	if c.Every {
		return true
	}
	if s == nil || s.RepoName == "" {
		return false
	}
	for _, r := range c.Repos {
		if r == repoKey(s.RepoKind, s.RepoName) {
			return true
		}
	}
	return false
}

// checkScope tidies and checks a choice a user sent.
func (a *App) checkScope(c *credScope) error {
	if c.Every {
		c.Repos = nil
		return nil
	}
	if len(c.Repos) > maxScopeRepos {
		return fmt.Errorf("choose up to %d repositories", maxScopeRepos)
	}
	seen := map[string]bool{}
	out := []string{}
	for _, r := range c.Repos {
		kind, name, ok := strings.Cut(strings.TrimSpace(r), ":")
		if _, git := a.Connections.Git(kind); !ok || !git || !validFullName(name) {
			return errors.New("a repository is written as github:owner/name")
		}
		if k := repoKey(kind, name); !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	c.Repos = out
	return nil
}

// sessionEnv is what a session's commands are given: the user's credentials that are meant for it, and
// the values to remove from output, which are all of them. withheld names the ones it is not given.
func (a *App) sessionEnv(ctx context.Context, userID int64, s *store.ChatSession) (env map[string]string, red *redact.Redactor, withheld []string, err error) {
	all, red, err := a.Secrets.Snapshot(ctx, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	rows, err := a.Store.ListSecrets(ctx, secrets.ScopeUser, userID)
	if err != nil {
		return nil, red, nil, err
	}
	conns, err := a.Store.ListConnections(ctx, userID)
	if err != nil {
		return nil, red, nil, err
	}
	scope := map[string]credScope{} // by variable name
	for _, r := range rows {
		scope[r.Name] = parseScope(r.Sessions)
	}
	byKind := map[string]credScope{}
	for _, c := range conns {
		byKind[c.Kind] = parseScope(c.Sessions)
	}
	own := map[string]bool{} // what the session's own git service needs
	for _, k := range a.Connections.Kinds() {
		for _, f := range k.Fields {
			if c, ok := byKind[k.ID]; ok {
				scope[f.Name] = c
			}
			if k.Git && s != nil && s.RepoKind == k.ID {
				own[f.Name] = true
			}
		}
	}
	env = map[string]string{}
	for name, v := range all {
		if own[name] || scope[name].allows(s) {
			env[name] = v
		} else {
			withheld = append(withheld, name)
		}
	}
	sort.Strings(withheld)
	return env, red, withheld, nil
}

// handleConnectionScope changes which sessions are given a connection's credentials.
func (a *App) handleConnectionScope(w http.ResponseWriter, r *http.Request) {
	p, ok := a.provider(w, r)
	if !ok {
		return
	}
	var c credScope
	if !decode(w, r, &c) {
		return
	}
	if err := a.checkScope(&c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	uid := principal(r).Account.ID
	if err := a.Store.SetConnectionSessions(r.Context(), uid, p.Kind().ID, c.stored()); err != nil {
		writeErr(w, http.StatusNotFound, "this service is not connected")
		return
	}
	_, _ = a.Store.AppendAudit(r.Context(), fmt.Sprintf("user:%d", uid), "connection.scope", "connection:"+p.Kind().ID, c.stored())
	writeJSON(w, http.StatusOK, c)
}

// handleSecrets lists a user's secrets: names and which sessions are given them, never values. A
// connection's own fields are left out: they follow the connection.
func (a *App) handleSecrets(w http.ResponseWriter, r *http.Request) {
	uid := principal(r).Account.ID
	rows, err := a.Store.ListSecrets(r.Context(), secrets.ScopeUser, uid)
	if err != nil {
		writeErr(w, 500, "could not list secrets")
		return
	}
	conns, err := a.Store.ListConnections(r.Context(), uid)
	if err != nil {
		writeErr(w, 500, "could not list secrets")
		return
	}
	connected := map[string]bool{}
	for _, c := range conns {
		connected[c.Kind] = true
	}
	from := map[string]string{}
	for _, k := range a.Connections.Kinds() {
		for _, f := range k.Fields {
			if connected[k.ID] {
				from[f.Name] = k.Title
			}
		}
	}
	out := []map[string]any{}
	for _, s := range rows {
		m := map[string]any{"name": s.Name, "scope": parseScope(s.Sessions)}
		if t := from[s.Name]; t != "" {
			m["connection"] = t
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleSecretPut stores a secret's value, changes which sessions are given it, or both.
func (a *App) handleSecretPut(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Value string     `json:"value"`
		Scope *credScope `json:"scope"`
	}
	if !decode(w, r, &b) {
		return
	}
	uid, name := principal(r).Account.ID, chi.URLParam(r, "name")
	if b.Value == "" && b.Scope == nil {
		writeErr(w, 400, "the value is empty")
		return
	}
	if b.Scope != nil {
		if err := a.checkScope(b.Scope); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if b.Value != "" {
		if err := a.Secrets.Put(r.Context(), secrets.ScopeUser, uid, name, b.Value); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if b.Scope != nil {
		if err := a.Store.SetSecretSessions(r.Context(), secrets.ScopeUser, uid, name, b.Scope.stored()); err != nil {
			writeErr(w, 404, "there is no secret with that name")
			return
		}
		_, _ = a.Store.AppendAudit(r.Context(), fmt.Sprintf("user:%d", uid), "secret.scope", name, b.Scope.stored())
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
