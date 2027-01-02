// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kolonuk/syntaxis/internal/agent"
	"github.com/kolonuk/syntaxis/internal/mcp"
	"github.com/kolonuk/syntaxis/internal/store"
)

// resetsSent waits until no password reset is being worked on.
func (e *env) resetsSent() {
	e.t.Helper()
	for i := 0; i < cap(e.app.resets); i++ {
		select {
		case e.app.resets <- struct{}{}:
		case <-time.After(20 * time.Second):
			e.t.Fatal("a password reset did not finish")
		}
	}
	for i := 0; i < cap(e.app.resets); i++ {
		<-e.app.resets
	}
}

func TestClientAddressCannotBeForged(t *testing.T) {
	trusted := []string{"10.0.0.0/8", "172.31.250.2"}
	for name, c := range map[string]struct {
		peer string
		xff  []string
		want string
	}{
		"no proxy":                        {"203.0.113.9:1", nil, "203.0.113.9"},
		"header from an untrusted peer":   {"203.0.113.9:1", []string{"198.51.100.1"}, "203.0.113.9"},
		"proxy that replaces":             {"172.31.250.2:1", []string{"203.0.113.9"}, "203.0.113.9"},
		"proxy that appends, client lied": {"10.0.0.1:1", []string{"198.51.100.1, 203.0.113.9"}, "203.0.113.9"},
		"two proxies, client lied":        {"10.0.0.1:1", []string{"198.51.100.1, 203.0.113.9, 10.0.0.7"}, "203.0.113.9"},
		"client claims to be a proxy":     {"10.0.0.1:1", []string{"198.51.100.1, 10.9.9.9, 203.0.113.9"}, "203.0.113.9"},
		"header sent twice":               {"10.0.0.1:1", []string{"198.51.100.1", "203.0.113.9"}, "203.0.113.9"},
		"with a port":                     {"10.0.0.1:1", []string{"203.0.113.9:5555"}, "203.0.113.9"},
		"IPv6":                            {"10.0.0.1:1", []string{"2001:db8::1"}, "2001:db8::1"},
		"IPv6 with a port":                {"10.0.0.1:1", []string{"[2001:db8::1]:443"}, "2001:db8::1"},
		"IPv4 written as IPv6, peer too":  {"[::ffff:10.0.0.1]:1", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
		"nonsense stops the reading":      {"10.0.0.1:1", []string{"203.0.113.9, junk, 10.0.0.7"}, "10.0.0.7"},
		"nothing in the header":           {"10.0.0.1:1", []string{""}, "10.0.0.1"},
		"only proxies":                    {"10.0.0.1:1", []string{"10.0.0.8, 10.0.0.7"}, "10.0.0.8"},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.peer
		for _, h := range c.xff {
			r.Header.Add("X-Forwarded-For", h)
		}
		if got := clientIP(r, trusted); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestForgottenPasswordIsLimitedAndSaysNothing(t *testing.T) {
	e := newEnv(t)
	e.userSession("a@example.com")
	before := len(e.mail.Sent)
	c := e.client(e.user.URL)
	ask := func(email string) string {
		code, _, raw := c.do("POST", "/api/password/forgot", map[string]string{"email": email})
		return fmt.Sprint(code, string(raw))
	}
	first := ask("a@example.com")
	for i := 0; i < 6; i++ {
		if got := ask(" A@example.com "[i%2 : 14+i%2]); got != first { // spelling does not get round the limit
			t.Fatalf("the answer changed: %s", got)
		}
	}
	e.resetsSent()
	if n := len(e.mail.Sent) - before; n != 3 {
		t.Fatalf("%d emails to one account, want 3", n)
	}
	// and one address cannot go through a list of accounts
	for i := 0; i < 12; i++ {
		if got := ask(fmt.Sprintf("user%d@example.com", i)); got != first {
			t.Fatalf("the answer changed: %s", got)
		}
	}
	e.userSession("late@example.com")
	n := len(e.mail.Sent)
	ask("late@example.com")
	e.resetsSent()
	if len(e.mail.Sent) != n {
		t.Fatal("the limit for one address does not hold")
	}
}

func TestPasswordChangeAndSignOutEverywhereEndAPITokens(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u := e.userSession("a@example.com")
	uid := userID(t, e, "a@example.com")
	valid := func() int {
		n := 0
		ts, _ := e.st.ListAPITokens(ctx, uid)
		for _, x := range ts {
			if x.RevokedAt.IsZero() {
				n++
			}
		}
		return n
	}
	token := func() string {
		code, m, raw := u.do("POST", "/api/tokens", map[string]any{"name": "ci", "scope": "read"})
		if code != 201 {
			t.Fatalf("%d %s", code, raw)
		}
		return m["token"].(string)
	}
	signIn := func(password string) {
		u = e.client(e.user.URL)
		if code, m := u.login("/api/login", "a@example.com", password); code != 200 {
			t.Fatalf("%d %v", code, m)
		}
		_, me, _ := u.do("GET", "/api/me", nil)
		u.csrf, _ = me["csrf"].(string)
	}
	raw := token()
	if _, _, err := e.app.authenticateToken(ctx, raw); err != nil {
		t.Fatal(err)
	}
	const second = "a second long passphrase"
	if code, _, b := u.do("POST", "/api/password/change", map[string]any{"current": pw, "new": second, "keep_tokens": true}); code != 200 || valid() != 1 {
		t.Fatalf("kept: %d %s, %d valid", code, b, valid())
	}
	signIn(second)
	if code, _, b := u.do("POST", "/api/password/change", map[string]any{"current": second, "new": "a third long passphrase"}); code != 200 || valid() != 0 {
		t.Fatalf("not kept: %d %s, %d valid", code, b, valid())
	}
	if _, _, err := e.app.authenticateToken(ctx, raw); err == nil {
		t.Fatal("the token still works")
	}
	signIn("a third long passphrase")
	token()
	if code, _, _ := u.do("POST", "/api/logout-all", nil); code != 200 || valid() != 0 {
		t.Fatalf("sign out everywhere: %d, %d valid", code, valid())
	}
	signIn("a third long passphrase")
	token()
	c := e.client(e.user.URL)
	c.do("POST", "/api/password/forgot", map[string]string{"email": "a@example.com"})
	e.resetsSent()
	msg, _ := e.mail.Last()
	tok := tokRe.FindStringSubmatch(msg.Body)[1]
	if code, _, b := c.do("POST", "/api/password/reset", map[string]string{"token": tok, "password": "a fourth long passphrase"}); code != 200 || valid() != 0 {
		t.Fatalf("reset: %d %s, %d valid", code, b, valid())
	}
}

func TestSharedLinkEndsWithItsOwnersAccount(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	ctx := context.Background()
	u := e.userSession("a@example.com")
	uid := userID(t, e, "a@example.com")
	_, s, _ := u.do("POST", "/api/sessions", map[string]string{"model": "prov/m1"})
	_, sh, _ := u.do("POST", "/api/sessions/"+s["id"].(string)+"/shares", map[string]any{"hours": 6})
	url := sh["url"].(string)
	get := func() int {
		code, _, _ := e.client(e.user.URL).do("GET", "/api/shared/"+url[strings.LastIndex(url, "/")+1:], nil)
		return code
	}
	for _, disabled := range []bool{false, true, false} {
		a, _ := e.st.GetAccount(ctx, store.KindUser, uid)
		a.Disabled = disabled
		_ = e.st.UpdateAccount(ctx, *a)
		if want := map[bool]int{false: 200, true: 404}[disabled]; get() != want {
			t.Fatalf("owner disabled=%v: %d, want %d", disabled, get(), want)
		}
	}
}

// What the user chooses while the agent works is what the agent's next action reads, and the run saving
// its own state does not undo it.
func TestAutonomyChangedDuringARunHolds(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	ctx := context.Background()
	u := e.userSession("a@example.com")
	_, s, _ := u.do("POST", "/api/sessions", map[string]string{"model": "prov/m1", "autonomy": "full"})
	id := s["id"].(string)
	stale, _ := e.st.GetChatSession(ctx, id) // what a run in progress holds
	if got := e.app.liveAutonomy(ctx, id); got != agent.Full {
		t.Fatalf("%s", got)
	}
	if code, m, raw := u.do("PATCH", "/api/sessions/"+id, map[string]string{"autonomy": "ask"}); code != 200 || m["autonomy"] != "ask" {
		t.Fatalf("%d %s", code, raw)
	}
	stale.State = "idle"
	_ = e.st.UpdateChatSession(ctx, *stale)
	e.app.setState(ctx, id, "idle", 1, 1)
	if got := e.app.liveAutonomy(ctx, id); got != agent.AskAll {
		t.Fatalf("the change was lost: %s", got)
	}
	if got := e.app.liveAutonomy(ctx, "no-such-session"); got != agent.AskAll {
		t.Fatalf("unreadable: %s", got)
	}
}

func TestOnlyAnAdminLetsAnMCPToolRunWithoutAsking(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	adm := e.makeAdminSession()
	ap := e.app.mcpApprovals()
	entry := mcp.Entry{Name: "com.example/fs", Packages: []mcp.Package{{RegistryType: "npm", Identifier: "@example/fs", Version: "1.0.0", Transport: "stdio"}}}
	if err := ap.Approve(ctx, "admin:1", entry, 0, nil); err != nil {
		t.Fatal(err)
	}
	put := func(tools ...string) int {
		code, _, _ := adm.do("PUT", "/api/mcp/approved/no-ask", map[string]any{"name": entry.Name, "tools": tools})
		return code
	}
	if put("read") != 400 {
		t.Fatal("a tool the server has never offered was accepted")
	}
	ap.RecordTools(ctx, entry.Name, []mcp.SeenTool{{Name: "read", ReadOnly: true}, {Name: "write"}})
	noAsk := func() string { l, _ := ap.List(ctx); return strings.Join(l[0].NoAsk, ",") }
	if noAsk() != "" {
		t.Fatal("a tool's own claim was believed")
	}
	if put("read", "read") != 200 || noAsk() != "read" {
		t.Fatalf("%q", noAsk())
	}
	_, _, raw := adm.do("GET", "/api/mcp/approved", nil)
	if !strings.Contains(string(raw), `"no_ask":["read"]`) || !strings.Contains(string(raw), `"says_read_only":true`) {
		t.Fatalf("%s", raw)
	}
	if code, _, _ := e.userSession("a@example.com").do("PUT", "/api/mcp/approved/no-ask", map[string]any{"name": entry.Name, "tools": []string{"write"}}); code == 200 {
		t.Fatal("a user changed it")
	}
	// another version is another program: the decision does not carry over
	entry.Packages[0].Version = "2.0.0"
	if err := ap.Approve(ctx, "admin:1", entry, 0, nil); err != nil || noAsk() != "" || len(ap.SeenTools(ctx, entry.Name)) != 0 {
		t.Fatalf("%v %q", err, noAsk())
	}
}
