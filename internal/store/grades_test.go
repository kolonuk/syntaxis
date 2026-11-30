// SPDX-License-Identifier: GPL-2.0-or-later

package store

import (
	"errors"
	"testing"
	"time"
)

func newGradeSession(t *testing.T, s *SQLite, id string) int64 {
	t.Helper()
	now := time.Now()
	uid, err := s.CreateAccount(ctx, Account{Kind: KindUser, Email: id + "@example.com", Name: id, CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateChatSession(ctx, ChatSession{ID: id, UserID: uid, Title: "t", State: "idle", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return uid
}

// A session starts on gVisor, and only SetSessionGrade changes that: saving the session (which the
// server does after every turn) must never raise, lower or clear a grant.
func TestSessionGradeChangesOnlyThroughSetSessionGrade(t *testing.T) {
	s := open(t)
	newGradeSession(t, s, "s1")
	got, _ := s.GetChatSession(ctx, "s1")
	if got.Grade != "gvisor" || got.GradeKVM {
		t.Fatalf("a new session is not on the default grade: %+v", got)
	}
	if err := s.SetSessionGrade(ctx, "s1", "docker", true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetChatSession(ctx, "s1")
	if got.Grade != "docker" || !got.GradeKVM {
		t.Fatalf("grant not stored: %+v", got)
	}
	stale := *got
	stale.Grade, stale.GradeKVM = "gvisor", false // a copy read earlier, or one that tries to change the grade
	stale.Title = "renamed"
	if err := s.UpdateChatSession(ctx, stale); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetChatSession(ctx, "s1")
	if got.Title != "renamed" || got.Grade != "docker" || !got.GradeKVM {
		t.Fatalf("UpdateChatSession changed the grant: %+v", got)
	}
	if err := s.SetSessionGrade(ctx, "s1", "gvisor", true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetChatSession(ctx, "s1")
	if got.Grade != "gvisor" || got.GradeKVM {
		t.Fatalf("/dev/kvm survived a return to gVisor: %+v", got)
	}
	if err := s.SetSessionGrade(ctx, "nope", "docker", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown session: %v", err)
	}
}

func TestGradeRequestsAreStoredFilteredAndOneOpenPerSession(t *testing.T) {
	s := open(t)
	u1 := newGradeSession(t, s, "s1")
	u2 := newGradeSession(t, s, "s2")
	now := time.Now().Truncate(time.Second)
	r1 := GradeRequest{ID: "r1", SessionID: "s1", UserID: u1, Grade: "docker", KVM: true, Reason: "need QEMU", CreatedAt: now}
	if err := s.CreateGradeRequest(ctx, r1); err != nil {
		t.Fatal(err)
	}
	dup := r1
	dup.ID = "r1b"
	if err := s.CreateGradeRequest(ctx, dup); err == nil {
		t.Fatal("a second open request for one session was accepted")
	}
	if err := s.CreateGradeRequest(ctx, GradeRequest{ID: "r2", SessionID: "s2", UserID: u2, Grade: "docker", Reason: "x", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetGradeRequest(ctx, "r1")
	if err != nil || got.State != "open" || !got.KVM || got.Reason != "need QEMU" || !got.DecidedAt.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	got.State, got.GrantedGrade, got.GrantedKVM, got.DecidedBy, got.Note, got.DecidedAt = "granted", "docker", false, "admin:1", "no kvm", now
	if err := s.UpdateGradeRequest(ctx, *got); err != nil {
		t.Fatal(err)
	}
	// once decided, a new request for the session is allowed again
	if err := s.CreateGradeRequest(ctx, dup); err != nil {
		t.Fatalf("a new request after a decision: %v", err)
	}
	if l, _ := s.ListGradeRequests(ctx, GradeRequestFilter{State: "open"}); len(l) != 2 {
		t.Fatalf("open requests: %+v", l)
	}
	if l, _ := s.ListGradeRequests(ctx, GradeRequestFilter{UserID: u2}); len(l) != 1 || l[0].ID != "r2" {
		t.Fatalf("by user: %+v", l)
	}
	if l, _ := s.ListGradeRequests(ctx, GradeRequestFilter{SessionID: "s1"}); len(l) != 2 {
		t.Fatalf("by session: %+v", l)
	}
	g, _ := s.GetGradeRequest(ctx, "r1")
	if g.State != "granted" || g.GrantedGrade != "docker" || g.GrantedKVM || g.DecidedBy != "admin:1" || g.DecidedAt.IsZero() {
		t.Fatalf("decision not stored: %+v", g)
	}
	if _, err := s.GetGradeRequest(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing request: %v", err)
	}
}
