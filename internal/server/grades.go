// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/kolonuk/syntaxis/internal/agent"
	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/store"
)

// Sandbox grades. Every session starts on gVisor. A person (never the model: there is no tool for
// it, and the sandbox cannot reach these routes) can ask, from the app, for the docker grade for
// one session; an administrator grants it, narrows it or refuses it. A grant has no time limit: it
// lasts until it is revoked or the session is deleted. It belongs to that session only; a branch,
// a parallel attempt or an automation starts on gVisor.
const (
	settingGrades    = "sandbox_grades"     // the administrator has switched requests on
	settingGradesKVM = "sandbox_grades_kvm" // and allows /dev/kvm with the docker grade
	maxGradeReason   = 500
	maxGradeNote     = 500
)

// gradeMu serialises grants and revocations of one instance, so a grant and a revoke cannot cross.
var gradeMu sync.Mutex

func (a *App) gradesEnabled(ctx context.Context) bool {
	return a.settingBool(ctx, settingGrades, false)
}
func (a *App) gradesKVMEnabled(ctx context.Context) bool {
	return a.gradesEnabled(ctx) && a.settingBool(ctx, settingGradesKVM, false)
}

// sandboxOptions says how a session's sandbox is started and on which workspace. It reads the grant from the store, never
// from the caller, and a grant counts only while the administrator still has the feature on.
func (a *App) sandboxOptions(ctx context.Context, sessionID string) sandbox.Options {
	s, err := a.Store.GetChatSession(ctx, sessionID)
	if err != nil { // a session that cannot be read gets nothing that belongs to another
		return sandbox.Options{Grade: sandbox.GradeGVisor, Workspace: strings.ToLower(sessionID)}
	}
	if s.Grade != string(sandbox.GradeDocker) || !a.gradesEnabled(ctx) {
		return sandbox.Options{Grade: sandbox.GradeGVisor, Workspace: s.Workspace}
	}
	return sandbox.Options{Grade: sandbox.GradeDocker, KVM: s.GradeKVM && a.gradesKVMEnabled(ctx), Workspace: s.Workspace}
}

// gradeJSON is what the session screen needs: the grade, whether asking is possible, and the
// session's requests (newest first).
func (a *App) gradeJSON(ctx context.Context, s *store.ChatSession) map[string]any {
	reqs, _ := a.Store.ListGradeRequests(ctx, store.GradeRequestFilter{SessionID: s.ID})
	out := make([]map[string]any, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, gradeRequestJSON(r))
	}
	return map[string]any{
		"grade": gradeName(s.Grade), "kvm": s.GradeKVM,
		"enabled": a.gradesEnabled(ctx), "kvm_enabled": a.gradesKVMEnabled(ctx),
		"requests": out,
	}
}

func gradeName(g string) string {
	if g == "" {
		return string(sandbox.GradeGVisor)
	}
	return g
}

func gradeRequestJSON(r store.GradeRequest) map[string]any {
	m := map[string]any{
		"id": r.ID, "session": r.SessionID, "grade": r.Grade, "kvm": r.KVM, "reason": r.Reason,
		"state": r.State, "note": r.Note, "created_at": r.CreatedAt,
	}
	if r.State == "granted" || r.State == "revoked" {
		m["granted_grade"], m["granted_kvm"] = r.GrantedGrade, r.GrantedKVM
	}
	if !r.DecidedAt.IsZero() {
		m["decided_at"] = r.DecidedAt
	}
	return m
}

// handleGradeGet shows a session's grade and its requests to the session's owner.
func (a *App) handleGradeGet(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.ownSession(w, r); ok {
		writeJSON(w, http.StatusOK, a.gradeJSON(r.Context(), s))
	}
}

// handleGradeRequest records the owner's request for the docker grade for this session.
func (a *App) handleGradeRequest(w http.ResponseWriter, r *http.Request) {
	s, ok := a.ownSession(w, r)
	if !ok {
		return
	}
	var b struct {
		Grade  string `json:"grade"`
		KVM    bool   `json:"kvm"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx := r.Context()
	if !a.gradesEnabled(ctx) {
		writeErr(w, http.StatusForbidden, "your administrator has not switched on requests for more sandbox access")
		return
	}
	if b.Grade != string(sandbox.GradeDocker) {
		writeErr(w, http.StatusBadRequest, "the only grade you can ask for is \"docker\"")
		return
	}
	if b.KVM && !a.gradesKVMEnabled(ctx) {
		writeErr(w, http.StatusBadRequest, "your administrator does not allow /dev/kvm")
		return
	}
	b.Reason = strings.TrimSpace(b.Reason)
	if b.Reason == "" || len(b.Reason) > maxGradeReason {
		writeErr(w, http.StatusBadRequest, "say why you need it, in up to 500 characters")
		return
	}
	if s.Grade == b.Grade && (s.GradeKVM || !b.KVM) {
		writeErr(w, http.StatusConflict, "this session already has that access")
		return
	}
	u := a.user(r)
	req := store.GradeRequest{ID: newID(), SessionID: s.ID, UserID: u.ID, Grade: b.Grade, KVM: b.KVM, Reason: b.Reason, State: "open", CreatedAt: a.Now().UTC()}
	if err := a.Store.CreateGradeRequest(ctx, req); err != nil {
		if open, _ := a.Store.ListGradeRequests(ctx, store.GradeRequestFilter{SessionID: s.ID, State: "open"}); len(open) > 0 {
			writeErr(w, http.StatusConflict, "this session already has a request waiting; withdraw it first")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save the request")
		return
	}
	_, _ = a.Store.AppendAudit(ctx, fmt.Sprintf("user:%d", u.ID), "grade.request", "session:"+s.ID, fmt.Sprintf("%s kvm=%t", req.Grade, req.KVM))
	writeJSON(w, http.StatusCreated, gradeRequestJSON(req))
}

// handleGradeWithdraw lets the owner take back a request that is still waiting.
func (a *App) handleGradeWithdraw(w http.ResponseWriter, r *http.Request) {
	s, ok := a.ownSession(w, r)
	if !ok {
		return
	}
	req, err := a.Store.GetGradeRequest(r.Context(), chi.URLParam(r, "rid"))
	if err != nil || req.SessionID != s.ID {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if req.State != "open" {
		writeErr(w, http.StatusConflict, "this request has already been decided")
		return
	}
	req.State, req.DecidedAt = "withdrawn", a.Now().UTC()
	if err := a.Store.UpdateGradeRequest(r.Context(), *req); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not withdraw the request")
		return
	}
	_, _ = a.Store.AppendAudit(r.Context(), fmt.Sprintf("user:%d", a.user(r).ID), "grade.withdraw", "session:"+s.ID, req.ID)
	writeJSON(w, http.StatusOK, gradeRequestJSON(*req))
}

// ---- administrator ----

// adminGradeSettingsGet shows whether requests are switched on.
func (a *App) adminGradeSettingsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": a.gradesEnabled(r.Context()), "kvm": a.settingBool(r.Context(), settingGradesKVM, false),
		"raised": len(a.raisedSessions(r.Context())),
	})
}

// adminGradeSettingsPut switches requests and /dev/kvm on or off. Switching one off takes the
// access it covered away from every session that has it, at once.
func (a *App) adminGradeSettingsPut(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Enabled *bool `json:"enabled"`
		KVM     *bool `json:"kvm"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx := r.Context()
	wasOn, wasKVM := a.gradesEnabled(ctx), a.settingBool(ctx, settingGradesKVM, false)
	set := func(key string, v bool) {
		_ = a.Store.SetSetting(ctx, key, fmt.Sprint(v))
	}
	if b.Enabled != nil {
		set(settingGrades, *b.Enabled)
	}
	if b.KVM != nil {
		set(settingGradesKVM, *b.KVM)
	}
	on, kvm := a.gradesEnabled(ctx), a.settingBool(ctx, settingGradesKVM, false)
	_, _ = a.Store.AppendAudit(ctx, a.actor(r), "grade.settings", "instance", fmt.Sprintf("enabled=%t kvm=%t", on, kvm))
	revoked := 0
	switch {
	case wasOn && !on:
		revoked = a.revokeWhere(ctx, a.actor(r), func(store.ChatSession) bool { return true })
	case wasKVM && !kvm:
		revoked = a.revokeWhere(ctx, a.actor(r), func(s store.ChatSession) bool { return s.GradeKVM })
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": on, "kvm": kvm, "revoked": revoked})
}

// raisedSessions lists the sessions that hold a grant.
func (a *App) raisedSessions(ctx context.Context) []store.ChatSession {
	all, _ := a.Store.ListAllChatSessions(ctx)
	var out []store.ChatSession
	for _, s := range all {
		if gradeName(s.Grade) != string(sandbox.GradeGVisor) {
			out = append(out, s)
		}
	}
	return out
}

// adminGradeRequests lists requests (open ones by default; ?state=all for every one).
func (a *App) adminGradeRequests(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "open"
	}
	f := store.GradeRequestFilter{}
	if state != "all" {
		f.State = state
	}
	reqs, err := a.Store.ListGradeRequests(r.Context(), f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not list requests")
		return
	}
	out := make([]map[string]any, 0, len(reqs))
	for _, q := range reqs {
		m := gradeRequestJSON(q)
		if u, err := a.Store.GetUser(r.Context(), q.UserID); err == nil {
			m["user"] = u.Email
		}
		if s, err := a.Store.GetChatSession(r.Context(), q.SessionID); err == nil {
			m["title"], m["repo"], m["current_grade"], m["current_kvm"] = s.Title, s.RepoName, gradeName(s.Grade), s.GradeKVM
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

// adminGradeGrant grants a request, as asked or with less. It can never grant more than was asked.
func (a *App) adminGradeGrant(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Grade string `json:"grade"`
		KVM   *bool  `json:"kvm"`
		Note  string `json:"note"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx := r.Context()
	gradeMu.Lock()
	defer gradeMu.Unlock()
	req, err := a.Store.GetGradeRequest(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if req.State != "open" {
		writeErr(w, http.StatusConflict, "this request has already been decided")
		return
	}
	if !a.gradesEnabled(ctx) {
		writeErr(w, http.StatusConflict, "requests are switched off")
		return
	}
	grade := b.Grade
	if grade == "" {
		grade = req.Grade
	}
	if grade != req.Grade { // the only grade above gVisor is the one that was asked for
		writeErr(w, http.StatusBadRequest, "a request can be granted as asked or narrowed, not widened")
		return
	}
	kvm := req.KVM
	if b.KVM != nil {
		kvm = *b.KVM
	}
	if kvm && !req.KVM {
		writeErr(w, http.StatusBadRequest, "/dev/kvm was not asked for")
		return
	}
	if kvm && !a.gradesKVMEnabled(ctx) {
		writeErr(w, http.StatusBadRequest, "/dev/kvm is switched off; switch it on first or grant without it")
		return
	}
	note := strings.TrimSpace(b.Note)
	if len(note) > maxGradeNote {
		writeErr(w, http.StatusBadRequest, "the note is up to 500 characters")
		return
	}
	s, err := a.Store.GetChatSession(ctx, req.SessionID)
	if err != nil { // the session was deleted
		req.State, req.DecidedAt, req.DecidedBy, req.Note = "withdrawn", a.Now().UTC(), a.actor(r), "the session no longer exists"
		_ = a.Store.UpdateGradeRequest(ctx, *req)
		writeErr(w, http.StatusGone, "the session no longer exists")
		return
	}
	if run := a.Runs.Get(s.ID); run != nil && run.IsRunning() {
		writeErr(w, http.StatusConflict, "the session is working; grant it when it is idle")
		return
	}
	if err := a.Store.SetSessionGrade(ctx, s.ID, grade, kvm); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save the grant")
		return
	}
	a.dropSandbox(ctx, s) // the sandbox is rebuilt on the new grade at the next message
	// a raised session starts at "ask before risky actions": a fully autonomous one is brought down
	// (the user can raise it again, knowing what the session has)
	if cur, err := a.Store.GetChatSession(ctx, s.ID); err == nil && cur.Autonomy == string(agent.Full) {
		cur.Autonomy = string(agent.Workspace)
		_ = a.Store.UpdateChatSession(ctx, *cur)
	}
	req.State, req.GrantedGrade, req.GrantedKVM, req.Note, req.DecidedBy, req.DecidedAt = "granted", grade, kvm, note, a.actor(r), a.Now().UTC()
	_ = a.Store.UpdateGradeRequest(ctx, *req)
	_, _ = a.Store.AppendAudit(ctx, a.actor(r), "grade.grant", "session:"+s.ID, fmt.Sprintf("%s kvm=%t user=%d", grade, kvm, s.UserID))
	writeJSON(w, http.StatusOK, gradeRequestJSON(*req))
}

// adminGradeRefuse refuses a request, with a note the user can read.
func (a *App) adminGradeRefuse(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Note string `json:"note"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx := r.Context()
	gradeMu.Lock()
	defer gradeMu.Unlock()
	req, err := a.Store.GetGradeRequest(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if req.State != "open" {
		writeErr(w, http.StatusConflict, "this request has already been decided")
		return
	}
	if len(strings.TrimSpace(b.Note)) > maxGradeNote {
		writeErr(w, http.StatusBadRequest, "the note is up to 500 characters")
		return
	}
	req.State, req.Note, req.DecidedBy, req.DecidedAt = "refused", strings.TrimSpace(b.Note), a.actor(r), a.Now().UTC()
	if err := a.Store.UpdateGradeRequest(ctx, *req); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save the decision")
		return
	}
	_, _ = a.Store.AppendAudit(ctx, a.actor(r), "grade.refuse", "session:"+req.SessionID, req.ID)
	writeJSON(w, http.StatusOK, gradeRequestJSON(*req))
}

// adminGradeRevoke takes a session's grant away at once: its turn is stopped, its sandbox removed
// (the workspace stays) and the next message starts a gVisor sandbox.
func (a *App) adminGradeRevoke(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, err := a.Store.GetChatSession(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	gradeMu.Lock()
	defer gradeMu.Unlock()
	if gradeName(s.Grade) == string(sandbox.GradeGVisor) {
		writeErr(w, http.StatusConflict, "this session has no extra access")
		return
	}
	a.revokeSession(ctx, a.actor(r), s)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminGradeRevokeAll removes every grant on the instance.
func (a *App) adminGradeRevokeAll(w http.ResponseWriter, r *http.Request) {
	n := a.revokeWhere(r.Context(), a.actor(r), func(store.ChatSession) bool { return true })
	writeJSON(w, http.StatusOK, map[string]any{"revoked": n})
}

func (a *App) revokeWhere(ctx context.Context, actor string, match func(store.ChatSession) bool) int {
	gradeMu.Lock()
	defer gradeMu.Unlock()
	n := 0
	for _, s := range a.raisedSessions(ctx) {
		if match(s) {
			s := s
			a.revokeSession(ctx, actor, &s)
			n++
		}
	}
	return n
}

// revokeSession returns a session to gVisor. The caller holds gradeMu.
func (a *App) revokeSession(ctx context.Context, actor string, s *store.ChatSession) {
	_ = a.Store.SetSessionGrade(ctx, s.ID, string(sandbox.GradeGVisor), false)
	if run := a.Runs.Get(s.ID); run != nil {
		run.Stop()
	}
	a.dropSandbox(ctx, s)
	if reqs, err := a.Store.ListGradeRequests(ctx, store.GradeRequestFilter{SessionID: s.ID, State: "granted"}); err == nil {
		for _, q := range reqs {
			q.State, q.DecidedAt = "revoked", a.Now().UTC()
			_ = a.Store.UpdateGradeRequest(ctx, q)
		}
	}
	_, _ = a.Store.AppendAudit(ctx, actor, "grade.revoke", "session:"+s.ID, fmt.Sprintf("was %s kvm=%t user=%d", gradeName(s.Grade), s.GradeKVM, s.UserID))
}

// dropSandbox removes a session's sandbox container so the next start uses the current grade. The
// workspace volume is not touched.
func (a *App) dropSandbox(ctx context.Context, s *store.ChatSession) {
	if s.SandboxID == "" || a.Sandbox == nil {
		return
	}
	if err := a.Sandbox.Destroy(ctx, s.ID, s.SandboxID); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
		a.Log.Warn("could not remove a sandbox after a grade change", "session", s.ID, "err", err)
	}
	cur, err := a.Store.GetChatSession(ctx, s.ID)
	if err != nil {
		return
	}
	cur.SandboxID = ""
	_ = a.Store.UpdateChatSession(ctx, *cur)
}
