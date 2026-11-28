// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kolonuk/syntaxis/internal/agent"
	"github.com/kolonuk/syntaxis/internal/store"
)

// standIn is a local server that speaks the OpenAI chat API, records the model of every request and
// answers with the model's name, so a test can see which model did a job.
type standIn struct {
	srv  *httptest.Server
	mu   sync.Mutex
	used []string
	fail map[string]bool // models that answer HTTP 500
	last string          // the last user message
}

func newStandIn(t *testing.T) *standIn {
	t.Helper()
	s := &standIn{fail: map[string]bool{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		s.used = append(s.used, req.Model)
		bad := s.fail[req.Model]
		if n := len(req.Messages); n > 0 {
			s.last = req.Messages[n-1].Content
		}
		s.mu.Unlock()
		if bad {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		reply, _ := json.Marshal("written by " + req.Model)
		_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", reply)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":3}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *standIn) models() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.used...)
}

func (s *standIn) reset() {
	s.mu.Lock()
	s.used = nil
	s.mu.Unlock()
}

// draftFixture is a user with a session on a provider that points at the stand-in server.
func draftFixture(t *testing.T) (*App, *store.User, *store.ChatSession, *standIn, int64) {
	t.Helper()
	e := newEnv(t)
	si := newStandIn(t)
	ctx := context.Background()
	e.userSession("ann@example.com")
	u, err := e.st.GetUser(ctx, e.userID("ann@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.UpsertProvider(ctx, store.Provider{Name: "standin", Kind: "openai", BaseURL: si.srv.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// an OpenAI-compatible server cannot say which models are loaded: the admin asserts it
	_ = e.st.SetSetting(ctx, assertKey(pid), "true")
	sess := store.ChatSession{ID: "draft-1", UserID: u.ID, Title: "New session", ProviderID: pid, Model: "session-model", Autonomy: "ask", State: "idle", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := e.st.CreateChatSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	return e.app, u, &sess, si, pid
}

func TestCommitPullRequestAndPlanTextUseTheHelperWhenOneIsSet(t *testing.T) {
	a, u, s, si, pid := draftFixture(t)
	ctx := context.Background()
	if err := a.Store.SetSetting(ctx, helperKey(pid), "helper-model"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{agent.DraftCommit, agent.DraftPR, agent.DraftPlan} {
		si.reset()
		out, err := a.draftText(ctx, u, s, nil, kind, "the material")
		if err != nil || out != "written by helper-model" {
			t.Fatalf("%s: %q %v", kind, out, err)
		}
		if m := si.models(); len(m) != 1 || m[0] != "helper-model" {
			t.Fatalf("%s used %v, not the helper", kind, m)
		}
	}
}

func TestDraftsUseTheSessionsModelWithoutAHelperAndWhenTheHelperFails(t *testing.T) {
	a, u, s, si, pid := draftFixture(t)
	ctx := context.Background()
	out, err := a.draftText(ctx, u, s, nil, agent.DraftCommit, "diff")
	if err != nil || out != "written by session-model" || len(si.models()) != 1 {
		t.Fatalf("no helper: %q %v %v", out, err, si.models())
	}
	// a helper that fails: the session's model does the job
	_ = a.Store.SetSetting(ctx, helperKey(pid), "helper-model")
	si.fail["helper-model"] = true
	si.reset()
	out, err = a.draftText(ctx, u, s, nil, agent.DraftPR, "log")
	if err != nil || out != "written by session-model" {
		t.Fatalf("failing helper: %q %v", out, err)
	}
	if m := si.models(); len(m) != 2 || m[0] != "helper-model" || m[1] != "session-model" {
		t.Fatalf("tried %v", m)
	}
}

func TestDraftMaterialIsRedactedBeforeItLeaves(t *testing.T) {
	a, u, s, si, _ := draftFixture(t)
	redact := func(x string) string { return strings.ReplaceAll(x, "hunter2", "[secret]") }
	if _, err := a.draftText(context.Background(), u, s, redact, agent.DraftCommit, "+password=hunter2"); err != nil {
		t.Fatal(err)
	}
	si.mu.Lock()
	defer si.mu.Unlock()
	if strings.Contains(si.last, "hunter2") || !strings.Contains(si.last, "[secret]") {
		t.Fatalf("the model was sent %q", si.last)
	}
}

func TestDraftsCountAgainstTheUsersQuota(t *testing.T) {
	a, u, s, _, _ := draftFixture(t)
	ctx := context.Background()
	if _, err := a.draftText(ctx, u, s, nil, agent.DraftCommit, "diff"); err != nil {
		t.Fatal(err)
	}
	used, err := a.Store.GetUsage(ctx, u.ID, a.Now().UTC().Format("2006-01-02"))
	if err != nil || used.TokensIn+used.TokensOut == 0 {
		t.Fatalf("usage %+v %v (%s)", used, err, strconv.Itoa(int(u.ID)))
	}
}
