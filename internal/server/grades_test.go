// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/store"
)

type gradeEnv struct {
	e   *env
	usr *client
	adm *client
	sid string
}

func newGradeEnv(t *testing.T) *gradeEnv {
	t.Helper()
	e := newEnv(t)
	seedModel(e)
	g := &gradeEnv{e: e, usr: e.userSession("g@example.com"), adm: e.makeAdminSession()}
	code, s, raw := g.usr.do("POST", "/api/sessions", map[string]any{"model": "prov/m1"})
	if code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	g.sid = s["id"].(string)
	return g
}

func (g *gradeEnv) switchOn(kvm bool) {
	g.e.t.Helper()
	if code, _, raw := g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"enabled": true, "kvm": kvm}); code != 200 {
		g.e.t.Fatalf("%d %s", code, raw)
	}
}

func (g *gradeEnv) ask(kvm bool) (int, map[string]any) {
	code, m, _ := g.usr.do("POST", "/api/sessions/"+g.sid+"/grade-requests", map[string]any{"grade": "docker", "kvm": kvm, "reason": "run the integration tests in a VM"})
	return code, m
}

func (g *gradeEnv) session() (grade string, kvm bool) {
	s, _ := g.e.st.GetChatSession(context.Background(), g.sid)
	return s.Grade, s.GradeKVM
}

func (g *gradeEnv) effective() sandbox.Options {
	return g.e.app.sandboxOptions(context.Background(), g.sid)
}

func TestSandboxGradeRequestsAreOffUntilAnAdminSwitchesThemOn(t *testing.T) {
	g := newGradeEnv(t)
	if code, _ := g.ask(false); code != 403 {
		t.Fatalf("a request was accepted while the feature is off: %d", code)
	}
	if o := g.effective(); o.Grade != sandbox.GradeGVisor || o.KVM {
		t.Fatalf("the default is not gVisor: %+v", o)
	}
	code, m, _ := g.usr.do("GET", "/api/sessions/"+g.sid+"/grade", nil)
	if code != 200 || m["grade"] != "gvisor" || m["enabled"] != false {
		t.Fatalf("%d %v", code, m)
	}
}

func TestSandboxGradeRequestValidation(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(false)
	post := func(body map[string]any) int {
		code, _, _ := g.usr.do("POST", "/api/sessions/"+g.sid+"/grade-requests", body)
		return code
	}
	for name, body := range map[string]map[string]any{
		"no reason":          {"grade": "docker"},
		"blank reason":       {"grade": "docker", "reason": "   "},
		"long reason":        {"grade": "docker", "reason": strings.Repeat("x", 501)},
		"the default grade":  {"grade": "gvisor", "reason": "x"},
		"an unknown grade":   {"grade": "vm", "reason": "x"},
		"privileged":         {"grade": "privileged", "reason": "x"},
		"kvm while it's off": {"grade": "docker", "kvm": true, "reason": "x"},
	} {
		if code := post(body); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := post(map[string]any{"grade": "docker", "reason": "need real Docker"}); code != 201 {
		t.Fatalf("a good request: %d", code)
	}
	if code := post(map[string]any{"grade": "docker", "reason": "again"}); code != 409 {
		t.Fatalf("a second open request: %d", code)
	}
}

func TestSandboxGradeGrantNarrowRefuseAndWithdraw(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(true)
	code, req := g.ask(true)
	if code != 201 {
		t.Fatalf("%d %v", code, req)
	}
	rid := req["id"].(string)
	// an open request gives nothing
	if o := g.effective(); o.Grade != sandbox.GradeGVisor {
		t.Fatalf("a request that was not granted changed the sandbox: %+v", o)
	}
	if code, _, _ := g.adm.do("GET", "/api/grade-requests", nil); code != 200 {
		t.Fatal(code)
	}
	_, _, raw := g.adm.do("GET", "/api/grade-requests", nil)
	if !strings.Contains(string(raw), "g@example.com") || !strings.Contains(string(raw), "integration tests") {
		t.Fatalf("the admin must see who asked and why: %s", raw)
	}
	// an admin can grant less, never more
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid+"/grant", map[string]any{"grade": "vm"}); code != 400 {
		t.Fatalf("a wider or different grade was granted: %d", code)
	}
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid+"/grant", map[string]any{"kvm": false, "note": "no kvm for now"}); code != 200 {
		t.Fatalf("grant: %d", code)
	}
	if grade, kvm := g.session(); grade != "docker" || kvm {
		t.Fatalf("narrowed grant not stored: %s %t", grade, kvm)
	}
	if o := g.effective(); o.Grade != sandbox.GradeDocker || o.KVM {
		t.Fatalf("%+v", o)
	}
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid+"/grant", map[string]any{}); code != 409 {
		t.Fatalf("a decided request was granted again: %d", code)
	}
	_, m, _ := g.usr.do("GET", "/api/sessions/"+g.sid+"/grade", nil)
	if m["grade"] != "docker" || m["kvm"] != false || !strings.Contains(string(mustJSON(m["requests"])), "no kvm for now") {
		t.Fatalf("the user must see the grant and the note: %v", m)
	}
	// asking for something the session already has is refused
	if code, _ := g.ask(false); code != 409 {
		t.Fatalf("%d", code)
	}
	// asking for kvm on top is allowed, refusing it is recorded with the note
	code, req2 := g.ask(true)
	if code != 201 {
		t.Fatalf("%d", code)
	}
	rid2 := req2["id"].(string)
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid2+"/refuse", map[string]any{"note": "not needed"}); code != 200 {
		t.Fatal(code)
	}
	if _, kvm := g.session(); kvm {
		t.Fatal("a refused request changed the session")
	}
	// a request can be withdrawn by its owner only
	code, req3 := g.ask(true)
	if code != 201 {
		t.Fatalf("%d", code)
	}
	rid3 := req3["id"].(string)
	other := g.e.userSession("other@example.com")
	if code, _, _ := other.do("DELETE", "/api/sessions/"+g.sid+"/grade-requests/"+rid3, nil); code != 404 {
		t.Fatalf("another user withdrew a request: %d", code)
	}
	if code, _, _ := g.usr.do("DELETE", "/api/sessions/"+g.sid+"/grade-requests/"+rid3, nil); code != 200 {
		t.Fatalf("%d", code)
	}
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid3+"/grant", map[string]any{}); code != 409 {
		t.Fatalf("a withdrawn request was granted: %d", code)
	}
}

// /dev/kvm needs its own switch, and can only be granted when it was asked for.
func TestSandboxGradeKVMNeedsItsOwnSwitchAndTheRequest(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(true)
	_, req := g.ask(false)
	rid := req["id"].(string)
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+rid+"/grant", map[string]any{"kvm": true}); code != 400 {
		t.Fatalf("/dev/kvm was granted although it was not asked for: %d", code)
	}
	g.adm.do("POST", "/api/grade-requests/"+rid+"/refuse", map[string]any{})
	code, req2 := g.ask(true)
	if code != 201 {
		t.Fatalf("%d", code)
	}
	g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"kvm": false})
	if code, _, _ := g.adm.do("POST", "/api/grade-requests/"+req2["id"].(string)+"/grant", map[string]any{}); code != 400 {
		t.Fatalf("/dev/kvm was granted while its switch is off: %d", code)
	}
}

// Switching a feature off, or revoking, takes the access away at once, and a session that was
// granted /dev/kvm loses it when the kvm switch goes off.
func TestSandboxGradeRevokeAndSwitchesTakeAccessAway(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(true)
	_, req := g.ask(true)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	if o := g.effective(); o.Grade != sandbox.GradeDocker || !o.KVM {
		t.Fatalf("%+v", o)
	}
	// the kvm switch off: that session goes back to gVisor
	code, m, _ := g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"kvm": false})
	if code != 200 || m["revoked"] != float64(1) {
		t.Fatalf("%d %v", code, m)
	}
	if grade, _ := g.session(); grade != "gvisor" {
		t.Fatalf("the grant survived the kvm switch: %s", grade)
	}
	// grant again, then revoke one session
	g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"kvm": true})
	_, req = g.ask(true)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	if code, _, _ := g.adm.do("POST", "/api/sessions/"+g.sid+"/grade/revoke", nil); code != 200 {
		t.Fatalf("%d", code)
	}
	if grade, kvm := g.session(); grade != "gvisor" || kvm {
		t.Fatalf("%s %t", grade, kvm)
	}
	if code, _, _ := g.adm.do("POST", "/api/sessions/"+g.sid+"/grade/revoke", nil); code != 409 {
		t.Fatalf("revoking a session with no grant: %d", code)
	}
	// grant once more, then switch the whole feature off: the stored grade is kept but is not used
	_, req = g.ask(false)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"enabled": false})
	if o := g.effective(); o.Grade != sandbox.GradeGVisor || o.KVM {
		t.Fatalf("a grant works while the feature is off: %+v", o)
	}
	if grade, _ := g.session(); grade != "gvisor" {
		t.Fatalf("switching the feature off did not revoke the grant: %s", grade)
	}
	for _, action := range []string{"grade.request", "grade.grant", "grade.revoke", "grade.settings"} {
		_, _, raw := g.adm.do("GET", "/api/audit", nil)
		if !strings.Contains(string(raw), action) {
			t.Errorf("no audit entry %s: %s", action, raw)
		}
	}
}

// Defence in depth: even a grant that is in the database (restored from a backup, or left behind by
// a failed revoke) does nothing while the administrator has the feature, or /dev/kvm, switched off.
func TestSandboxGradeStoredGrantIsIgnoredWhileTheSwitchesAreOff(t *testing.T) {
	g := newGradeEnv(t)
	ctx := context.Background()
	if err := g.e.st.SetSessionGrade(ctx, g.sid, "docker", true); err != nil {
		t.Fatal(err)
	}
	if o := g.effective(); o.Grade != sandbox.GradeGVisor || o.KVM {
		t.Fatalf("a stored grant is used while requests are off: %+v", o)
	}
	g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"enabled": true, "kvm": false})
	if o := g.effective(); o.Grade != sandbox.GradeDocker || o.KVM {
		t.Fatalf("/dev/kvm is passed while its switch is off: %+v", o)
	}
	g.adm.do("PUT", "/api/sandbox-grades", map[string]any{"kvm": true})
	if o := g.effective(); o.Grade != sandbox.GradeDocker || !o.KVM {
		t.Fatalf("%+v", o)
	}
	// an unknown grade in the database is not a grade
	if err := g.e.st.SetSessionGrade(ctx, g.sid, "root-on-host", false); err != nil {
		t.Fatal(err)
	}
	if o := g.effective(); o.Grade != sandbox.GradeGVisor {
		t.Fatalf("an unknown stored grade was used: %+v", o)
	}
}

// A session that was fully autonomous is brought down to "ask before risky actions" when it is
// granted more access; one that already asks keeps its level.
func TestSandboxGradeGrantLowersFullAutonomy(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(false)
	ctx := context.Background()
	if code, _, raw := g.usr.do("PATCH", "/api/sessions/"+g.sid, map[string]any{"autonomy": "full"}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	_, req := g.ask(false)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	if s, _ := g.e.st.GetChatSession(ctx, g.sid); s.Autonomy != "workspace" {
		t.Fatalf("a granted session is still fully autonomous: %s", s.Autonomy)
	}
	g.adm.do("POST", "/api/sessions/"+g.sid+"/grade/revoke", nil)
	g.usr.do("PATCH", "/api/sessions/"+g.sid, map[string]any{"autonomy": "ask"})
	_, req = g.ask(false)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	if s, _ := g.e.st.GetChatSession(ctx, g.sid); s.Autonomy != "ask" {
		t.Fatalf("a stricter level was changed: %s", s.Autonomy)
	}
}

// A grant belongs to one session. A branch of it, and any session created some other way, starts
// on gVisor.
func TestSandboxGradeIsNotInheritedByBranches(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(true)
	_, req := g.ask(true)
	g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{})
	for _, m := range []store.Message{{SessionID: g.sid, Role: "user", Content: "q", CreatedAt: g.e.now}, {SessionID: g.sid, Role: "assistant", Content: "a", CreatedAt: g.e.now}} {
		if _, err := g.e.st.AppendMessage(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	code, b, raw := g.usr.do("POST", "/api/sessions/"+g.sid+"/fork", map[string]any{})
	if code != 201 {
		t.Fatalf("%d %s", code, raw)
	}
	if b["grade"] != "gvisor" || b["grade_kvm"] != false {
		t.Fatalf("a branch inherited the grant: %v", b)
	}
	bs, _ := g.e.st.GetChatSession(context.Background(), b["id"].(string))
	if bs.Grade != "gvisor" || bs.GradeKVM {
		t.Fatalf("%+v", bs)
	}
	if o := g.e.app.sandboxOptions(context.Background(), bs.ID); o.Grade != sandbox.GradeGVisor {
		t.Fatalf("%+v", o)
	}
	_, s, _ := g.usr.do("POST", "/api/sessions", map[string]any{"model": "prov/m1"})
	if s["grade"] != "gvisor" {
		t.Fatalf("%v", s)
	}
}

// Nobody but the owner sees a session's requests, and neither the owner nor anyone else can reach
// the administrator's decisions from the user app.
func TestSandboxGradeRoutesAreOwnerAndAdminOnly(t *testing.T) {
	g := newGradeEnv(t)
	g.switchOn(true)
	_, req := g.ask(false)
	rid := req["id"].(string)
	other := g.e.userSession("other@example.com")
	if code, _, _ := other.do("GET", "/api/sessions/"+g.sid+"/grade", nil); code != 404 {
		t.Fatalf("another user read a session's requests: %d", code)
	}
	if code, _, _ := other.do("POST", "/api/sessions/"+g.sid+"/grade-requests", map[string]any{"grade": "docker", "reason": "x"}); code != 404 {
		t.Fatalf("another user asked for a session that is not theirs: %d", code)
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/grade-requests/" + rid + "/grant"},
		{"POST", "/api/grade-requests/" + rid + "/refuse"},
		{"POST", "/api/sessions/" + g.sid + "/grade/revoke"},
		{"PUT", "/api/sandbox-grades"},
		{"GET", "/api/grade-requests"},
	} {
		if code, _, _ := g.usr.do(c.method, c.path, map[string]any{"enabled": true}); code == 200 || code == 201 {
			t.Errorf("the user app served the admin route %s %s: %d", c.method, c.path, code)
		}
	}
	if grade, _ := g.session(); grade != "gvisor" {
		t.Fatalf("the session was raised without an admin: %s", grade)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// With a real Docker host: a granted session gets a real docker-grade container, the firewall
// network and the same workspace, revoking removes it, and the next sandbox is gVisor again.
func TestSandboxGradeStartsARealDockerGradeSandboxAndRevokeRemovesIt(t *testing.T) {
	g := newGradeEnv(t)
	g.e.app.Sandbox = realSandbox(t, g.e)
	cleanupSandboxes(t, g.e)
	g.switchOn(false)
	ctx := context.Background()
	start := func() string {
		sess, _ := g.e.st.GetChatSession(ctx, g.sid)
		u, _ := g.e.st.GetUser(ctx, sess.UserID)
		cid, err := g.e.app.ensureSandbox(ctx, sess, u)
		if err != nil {
			t.Fatal(err)
		}
		return cid
	}
	if got := dockerInspect(t, start(), "{{.HostConfig.Runtime}} {{index .Config.Labels \"io.syntaxis.grade\"}}"); got != "runsc gvisor" {
		t.Fatalf("the default sandbox: %s", got)
	}
	_, req := g.ask(false)
	// a grant drops the running sandbox, so the next start is on the new grade
	if code, _, raw := g.adm.do("POST", "/api/grade-requests/"+req["id"].(string)+"/grant", map[string]any{}); code != 200 {
		t.Fatalf("%d %s", code, raw)
	}
	if s, _ := g.e.st.GetChatSession(ctx, g.sid); s.SandboxID != "" {
		t.Fatal("the old sandbox was kept after the grant")
	}
	cid := start()
	if got := dockerInspect(t, cid, "{{.HostConfig.Runtime}} {{index .Config.Labels \"io.syntaxis.grade\"}} {{.HostConfig.Privileged}} {{len .HostConfig.Devices}}"); got != "runc docker false 0" {
		t.Fatalf("the docker-grade sandbox: %s", got)
	}
	if r, err := g.e.app.Sandbox.Exec(ctx, g.sid, cid, execSpec("id -u; test -e /dev/kvm && echo kvm")); err != nil || strings.TrimSpace(r.Stdout) != "10001" {
		t.Fatalf("%v %+v", err, r)
	}
	g.adm.do("POST", "/api/sessions/"+g.sid+"/grade/revoke", nil)
	if s, _ := g.e.st.GetChatSession(ctx, g.sid); s.SandboxID != "" || s.Grade != "gvisor" {
		t.Fatalf("revoke left the sandbox or the grade: %+v", s)
	}
	if got := dockerInspect(t, start(), "{{.HostConfig.Runtime}}"); got != "runsc" {
		t.Fatalf("after the revoke the sandbox is %s", got)
	}
}
