// SPDX-License-Identifier: GPL-2.0-or-later
package server

import (
	"context"
	"testing"
)

// A user can move an existing session to another model they may use, for example when the one it
// started on has been removed from the server. The history stays; the model is checked as it is
// when a session is created.
func TestSessionModelCanBeChanged(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	u := e.userSession("a@example.com")
	_, s, _ := u.do("POST", "/api/sessions", map[string]any{"model": "prov/m1"})
	id := s["id"].(string)
	ctx := context.Background()

	code, got, raw := u.do("PATCH", "/api/sessions/"+id, map[string]any{"model": "prov/m2"})
	if code != 200 || got["model"] != "m2" {
		t.Fatalf("%d %s", code, raw)
	}
	if sess, _ := e.st.GetChatSession(ctx, id); sess.Model != "m2" {
		t.Fatalf("the change was not saved: %s", sess.Model)
	}
	if code, _, _ := u.do("PATCH", "/api/sessions/"+id, map[string]any{"model": "prov/nope"}); code != 403 {
		t.Fatalf("a model nobody offers was accepted: %d", code)
	}
	if code, _, _ := u.do("PATCH", "/api/sessions/"+id, map[string]any{"model": "m2"}); code != 403 {
		t.Fatalf("a bare model name was accepted: %d", code)
	}
	if sess, _ := e.st.GetChatSession(ctx, id); sess.Model != "m2" {
		t.Fatalf("a refused change altered the session: %s", sess.Model)
	}
	// someone else's session is not theirs to change
	other := e.userSession("b@example.com")
	if code, _, _ := other.do("PATCH", "/api/sessions/"+id, map[string]any{"model": "prov/m1"}); code != 404 && code != 403 {
		t.Fatalf("another user changed the model: %d", code)
	}
}

// A user whose admin limits them to some models cannot switch a session to one outside the list.
func TestSessionModelChangeFollowsTheUsersAllowList(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	u := e.userSession("a@example.com")
	_, s, _ := u.do("POST", "/api/sessions", map[string]any{"model": "prov/m1"})
	id := s["id"].(string)
	adm := e.makeAdminSession()
	sess, _ := e.st.GetChatSession(context.Background(), id)
	if code, _, raw := adm.do("PATCH", "/api/users/"+itoa(sess.UserID), map[string]any{"allowed_models": []string{"prov/m1"}}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if code, _, _ := u.do("PATCH", "/api/sessions/"+id, map[string]any{"model": "prov/m2"}); code != 403 {
		t.Fatalf("a model outside the allow-list was accepted: %d", code)
	}
}
