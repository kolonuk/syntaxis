// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/secrets"
	"github.com/kolonuk/syntaxis/internal/store"
)

func TestScopeFailsClosed(t *testing.T) {
	s := &store.ChatSession{RepoKind: "github", RepoName: "Acme/Widgets"}
	for raw, want := range map[string]bool{"*": true, `["github:acme/widgets"]`: true, `["gitlab:acme/widgets"]`: false, `["github:acme/widgets2"]`: false,
		"[]": false, "": false, "null": false, `"*"`: false, `["*"]`: false, "nonsense": false} {
		if got := parseScope(raw).allows(s); got != want {
			t.Errorf("%q: %v", raw, got)
		}
	}
	if parseScope(`[":"]`).allows(&store.ChatSession{}) {
		t.Error("a session without a repository matched a list")
	}
}

// scopeEnv is a user with a credential of every kind.
func scopeEnv(t *testing.T) (*env, *client, int64) {
	t.Helper()
	e := newEnv(t)
	seedModel(e)
	u := e.userSession("a@example.com")
	uid := userID(t, e, "a@example.com")
	ctx := context.Background()
	for n, v := range map[string]string{"GITHUB_TOKEN": "gh-value-1", "AWS_ACCESS_KEY_ID": "aws-value-1", "AWS_SECRET_ACCESS_KEY": "aws-value-2"} {
		if err := e.app.Secrets.Put(ctx, secrets.ScopeUser, uid, n, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"github", "aws"} {
		if err := e.st.PutConnection(ctx, store.Connection{UserID: uid, Kind: k, Account: "x", Settings: map[string]string{}}); err != nil {
			t.Fatal(err)
		}
	}
	return e, u, uid
}

func names(m map[string]string) string {
	var l []string
	for _, n := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN", "NPM_TOKEN"} {
		if m[n] != "" {
			l = append(l, n)
		}
	}
	return strings.Join(l, " ")
}

func TestSessionsAreGivenOnlyTheCredentialsChosenForThem(t *testing.T) {
	e, u, uid := scopeEnv(t)
	ctx := context.Background()
	plain := &store.ChatSession{}
	widgets := &store.ChatSession{RepoKind: "github", RepoName: "acme/widgets"}
	gadgets := &store.ChatSession{RepoKind: "github", RepoName: "acme/gadgets"}
	lab := &store.ChatSession{RepoKind: "gitlab", RepoName: "acme/widgets"}
	check := func(what string, s *store.ChatSession, want string) {
		t.Helper()
		env, red, _, err := e.app.sessionEnv(ctx, uid, s)
		if err != nil || names(env) != want {
			t.Errorf("%s: given %q, want %q (%v)", what, names(env), want, err)
		}
		// whatever a session is not given is still removed from what it prints
		if got := red.String("gh-value-1 aws-value-1 aws-value-2"); strings.Contains(got, "value") {
			t.Errorf("%s: not redacted: %s", what, got)
		}
	}
	// a new secret, with no choice made, reaches no session
	if code, _, raw := u.do("PUT", "/api/secrets/NPM_TOKEN", map[string]any{"value": "npm-value-1"}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	check("plain, by default", plain, "")
	check("github, by default", widgets, "GITHUB_TOKEN") // needed to clone and push
	check("gitlab, by default", lab, "")

	// chosen repositories
	set := func(path string, scope map[string]any) {
		t.Helper()
		if code, _, raw := u.do("PUT", path, scope); code != 200 {
			t.Fatalf("%s: %d %s", path, code, raw)
		}
	}
	set("/api/connections/aws/scope", map[string]any{"repos": []string{"github:Acme/Widgets"}})
	set("/api/secrets/NPM_TOKEN", map[string]any{"scope": map[string]any{"repos": []string{"github:acme/gadgets"}}})
	check("widgets", widgets, "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY GITHUB_TOKEN")
	check("gadgets", gadgets, "GITHUB_TOKEN NPM_TOKEN")
	check("the same name on another service", lab, "")
	check("plain", plain, "")

	// replacing a value does not widen who gets it
	set("/api/secrets/NPM_TOKEN", map[string]any{"value": "npm-value-2"})
	check("widgets after a new value", widgets, "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY GITHUB_TOKEN")
	_ = e.st.PutConnection(ctx, store.Connection{UserID: uid, Kind: "aws", Account: "y", Sessions: "*"})
	check("gadgets after saving the connection again", gadgets, "GITHUB_TOKEN NPM_TOKEN")

	// every session
	set("/api/connections/github/scope", map[string]any{"every_session": true})
	set("/api/secrets/NPM_TOKEN", map[string]any{"scope": map[string]any{"every_session": true}})
	check("plain, every session", plain, "GITHUB_TOKEN NPM_TOKEN")

	// the list says so, without values, and the changes are audited
	_, _, raw := u.do("GET", "/api/secrets", nil)
	if s := string(raw); strings.Contains(s, "value") || !strings.Contains(s, `"every_session":true`) || !strings.Contains(s, `"connection":"GitHub"`) {
		t.Fatalf("%s", raw)
	}
	es, _ := e.st.ListAudit(ctx, 0)
	var log string
	for _, x := range es {
		log += x.Action + " "
	}
	if !strings.Contains(log, "secret.scope") || !strings.Contains(log, "connection.scope") {
		t.Fatalf("not audited: %s", log)
	}
}

func TestScopeInputIsChecked(t *testing.T) {
	_, u, _ := scopeEnv(t)
	for _, repos := range [][]string{{"acme/widgets"}, {"aws:acme/widgets"}, {"github:widgets"}, {"github:../x"}, {"*"}, {""}} {
		if code, _, _ := u.do("PUT", "/api/connections/aws/scope", map[string]any{"repos": repos}); code != 400 {
			t.Errorf("%v: %d", repos, code)
		}
	}
	if code, _, _ := u.do("PUT", "/api/connections/gitlab/scope", map[string]any{"every_session": true}); code != 404 {
		t.Errorf("a service that is not connected: %d", code)
	}
	if code, _, _ := u.do("PUT", "/api/secrets/NOT_THERE", map[string]any{"scope": map[string]any{"every_session": true}}); code != 404 {
		t.Errorf("a secret that does not exist: %d", code)
	}
	if code, _, _ := u.do("PUT", "/api/secrets/NPM_TOKEN", map[string]any{}); code != 400 {
		t.Errorf("nothing to change: %d", code)
	}
}

// What was stored before sessions were chosen keeps working after the update.
func TestCredentialsFromBeforeStillReachEverySession(t *testing.T) {
	e, _, uid := scopeEnv(t)
	ctx := context.Background()
	for _, n := range []string{"GITHUB_TOKEN", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
		_ = e.st.SetSecretSessions(ctx, secrets.ScopeUser, uid, n, "*") // what the migration gives existing rows
	}
	_ = e.st.SetConnectionSessions(ctx, uid, "github", "*")
	_ = e.st.SetConnectionSessions(ctx, uid, "aws", "*")
	env, _, withheld, err := e.app.sessionEnv(ctx, uid, &store.ChatSession{})
	if err != nil || names(env) != "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY GITHUB_TOKEN" || len(withheld) != 0 {
		t.Fatalf("%v %v %v", env, withheld, err)
	}
}

// A stand-in model asks for one command; the agent runs it in a real gVisor sandbox. The command sees
// the credential chosen for the session and not the other one. The terminal is given the same.
func TestAgentAndTerminalSeeOnlyTheSessionsCredentials(t *testing.T) {
	e := newEnv(t)
	e.app.Sandbox = realSandbox(t, e)
	u := e.userSession("a@example.com")
	uid := userID(t, e, "a@example.com")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for n, v := range map[string]string{"CHOSEN_TOKEN": "chosen-value", "OTHER_TOKEN": "other-value"} {
		if err := e.app.Secrets.Put(ctx, secrets.ScopeUser, uid, n, v); err != nil {
			t.Fatal(err)
		}
	}
	_ = e.st.SetSecretSessions(ctx, secrets.ScopeUser, uid, "CHOSEN_TOKEN", "*")
	const probe = `echo "chosen=${#CHOSEN_TOKEN} other=${#OTHER_TOKEN}"`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role string } `json:"messages"`
			Tools    []any                   `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply := "done"
		if n := len(req.Messages); len(req.Tools) > 0 && n > 0 && req.Messages[n-1].Role == "user" {
			b, _ := json.Marshal(map[string]any{"name": "run_shell", "arguments": map[string]string{"command": probe}})
			reply = "<tool_call>" + string(b) + "</tool_call>"
		}
		b, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\ndata: [DONE]\n\n", b)
	}))
	defer srv.Close()
	pid, _ := e.st.UpsertProvider(ctx, store.Provider{Name: "prov", Kind: "openai", BaseURL: srv.URL, Concurrency: 1, Enabled: true})
	mid, _ := e.st.UpsertModel(ctx, store.Model{ProviderID: pid, Name: "m1", ToolsSupported: 1, ContextOverride: 32768})
	_ = e.st.SetModelEnabled(ctx, mid, true)
	e.app.RunAgent = e.app.RunAgentFunc(Wiring{})
	_, s, _ := u.do("POST", "/api/sessions", map[string]string{"model": "prov/m1"})
	id := s["id"].(string)
	if code, _, raw := u.do("POST", "/api/sessions/"+id+"/messages", map[string]string{"text": "go"}); code != 202 {
		t.Fatalf("%d %s", code, raw)
	}
	e.app.Runs.Get(id).Wait()
	const want = "chosen=12 other=0"
	ms, _ := e.st.ListMessages(ctx, id, false)
	var out string
	for _, m := range ms {
		if m.Role == "tool" {
			out += m.Content
		}
	}
	if !strings.Contains(out, want) {
		t.Fatalf("the agent's command saw %q, want %q", out, want)
	}

	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.user.URL, "http")+"/api/sessions/"+id+"/terminal?rows=30&cols=100", &websocket.DialOptions{HTTPClient: u.hc})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageBinary, []byte(probe+"\n")); err != nil {
		t.Fatal(err)
	}
	out = ""
	for !strings.Contains(out, "\nchosen=") || !strings.Contains(out[strings.Index(out, "\nchosen="):], "other=") {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("%v %q", err, out)
		}
		out += string(b)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("the terminal saw %q, want %q", out, want)
	}
}

// Files of one session cannot be reached from another of the same user; a branch shares its parent's;
// deleting the last session that uses them removes them. All in real gVisor sandboxes.
func TestSessionsDoNotShareFiles(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	e.app.Sandbox = realSandbox(t, e)
	u := e.userSession("a@example.com")
	uid := userID(t, e, "a@example.com")
	ctx := context.Background()
	usr, _ := e.st.GetUser(ctx, uid)
	usr.MaxSessions = 9
	_ = e.st.UpdateUserPolicy(ctx, *usr)
	run := func(id, script string) string {
		t.Helper()
		s, err := e.st.GetChatSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		cid, err := e.app.ensureSandbox(ctx, s, usr)
		if err != nil {
			t.Fatal(err)
		}
		r, err := e.app.Sandbox.Exec(ctx, id, cid, sandbox.ExecSpec{Cmd: []string{"sh", "-c", script}, Timeout: 30 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(r.Stdout)
	}
	create := func() string {
		t.Helper()
		code, s, raw := u.do("POST", "/api/sessions", map[string]string{"model": "prov/m1"})
		if code != 201 {
			t.Fatalf("%d %s", code, raw)
		}
		return s["id"].(string)
	}
	a, b := create(), create()
	run(a, "mkdir -p /workspace/repo/.git/hooks && echo from-a > /workspace/repo/note")
	if got := run(b, "ls -A /workspace; find / -name note -path '*repo*' 2>/dev/null"); got != "" {
		t.Fatalf("a second session sees the first one's files: %q", got)
	}
	_, _ = e.st.AppendMessage(ctx, store.Message{SessionID: a, Role: "user", Content: "hi", CreatedAt: e.now})
	code, f, raw := u.do("POST", "/api/sessions/"+a+"/fork", map[string]any{})
	if code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	branch := f["id"].(string)
	if got := run(branch, "cat /workspace/repo/note"); got != "from-a" {
		t.Fatalf("a branch must see its parent's files: %q", got)
	}
	vol := sandbox.SessionVolume(uid, a)
	has := func() bool { _, err := e.app.Sandbox.RT.VolumeUsage(ctx, vol); return err == nil }
	if code, _, _ := u.do("DELETE", "/api/sessions/"+a, nil); code != 200 || !has() {
		t.Fatalf("deleting the parent (%d) took the branch's files", code)
	}
	if code, _, _ := u.do("DELETE", "/api/sessions/"+branch, nil); code != 200 || has() {
		t.Fatalf("the files outlived the last session (%d)", code)
	}
}

func TestAllWorkspacesTogetherAreLimited(t *testing.T) {
	e := newEnv(t)
	seedModel(e)
	ctx := context.Background()
	wd := sandbox.NewWatchdog(sandbox.WatchdogConfig{DiskBytesLimit: 100 << 20})
	e.app.Monitor = sandbox.NewMonitor(nil, wd, 1, nil)
	u := e.userSession("a@example.com")
	var ids []string
	for i := 0; i < 5; i++ {
		_, s, _ := u.do("POST", "/api/sessions", map[string]string{"model": "prov/m1"})
		ids = append(ids, s["id"].(string))
		_ = e.st.SetWorkspaceBytes(ctx, ids[i], 90<<20)
	}
	s, _ := e.st.GetChatSession(ctx, ids[0])
	if why := e.app.workspaceFull(ctx, s); !strings.Contains(why, "all your sessions together take 450 MiB of the 400 MiB") {
		t.Fatalf("%q", why)
	}
	if code, _, _ := u.do("DELETE", "/api/sessions/"+ids[4], nil); code != 200 {
		t.Fatal("delete")
	}
	_ = e.st.WorkspaceRemoved(ctx, s.UserID, ids[4]) // the volume went with it (there is no Docker in this test)
	if why := e.app.workspaceFull(ctx, s); why != "" {
		t.Fatalf("still full after deleting a session: %q", why)
	}
}
