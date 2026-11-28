// SPDX-License-Identifier: GPL-2.0-or-later

package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kolonuk/syntaxis/internal/sandbox"
)

func draftBox(diff string) *box {
	b := newBox()
	b.run = func(argv []string) (sandbox.ExecResult, bool) {
		j := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(j, "git diff --cached"):
			return sandbox.ExecResult{Stdout: diff}, true
		case strings.HasPrefix(j, "git log"):
			return sandbox.ExecResult{Stdout: "commit abc\n\n    add a thing\n"}, true
		}
		return sandbox.ExecResult{Stdout: "done"}, true
	}
	return b
}

func TestCommitWithoutAMessageIsWrittenFromTheStagedDiff(t *testing.T) {
	b := draftBox("+++ b/a.txt\n+hello\n")
	var kind, material string
	x := &Executor{Exec: b.exec, Model: "test-model", Draft: func(_ context.Context, k, m string) (string, error) {
		kind, material = k, m
		return "```\nAdd a greeting\n\nSays hello.\n```", nil
	}}
	o := run(x, ToolGit, `{"action":"commit"}`)
	if o.IsError {
		t.Fatal(o.Text)
	}
	if kind != DraftCommit || !strings.Contains(material, "+hello") {
		t.Fatalf("the draft was asked for %q from %q", kind, material)
	}
	last := b.cmds[len(b.cmds)-1]
	if !strings.HasPrefix(last, "git commit -m Add a greeting\n\nSays hello.") || strings.Contains(last, "```") {
		t.Fatalf("committed with %q", last)
	}
}

func TestACommitMessageTheModelGaveIsNotRewritten(t *testing.T) {
	b := draftBox("+x\n")
	asked := false
	x := &Executor{Exec: b.exec, Draft: func(context.Context, string, string) (string, error) { asked = true; return "other", nil }}
	run(x, ToolGit, `{"action":"commit","message":"fix: mine"}`)
	if asked || !strings.Contains(b.cmds[len(b.cmds)-1], "fix: mine") {
		t.Fatalf("asked=%v, ran %v", asked, b.cmds)
	}
}

func TestCommitDraftFailureOrNothingStagedIsAnError(t *testing.T) {
	x := &Executor{Exec: draftBox("+x\n").exec, Draft: func(context.Context, string, string) (string, error) { return "", errors.New("down") }}
	if o := run(x, ToolGit, `{"action":"commit"}`); !o.IsError || !strings.Contains(o.Text, "needs a message") {
		t.Fatalf("%+v", o)
	}
	x = &Executor{Exec: draftBox("").exec, Draft: func(context.Context, string, string) (string, error) { return "m", nil }}
	if o := run(x, ToolGit, `{"action":"commit"}`); !o.IsError || !strings.Contains(o.Text, "nothing is staged") {
		t.Fatalf("%+v", o)
	}
}

func TestPullRequestWithoutATitleIsWrittenFromTheCommits(t *testing.T) {
	b := draftBox("")
	var title, body string
	x := &Executor{Exec: b.exec, Draft: func(context.Context, string, string) (string, error) {
		return "Add a thing\n\nIt adds a thing.", nil
	}, OpenPR: func(_ context.Context, ti, bo string) (string, error) {
		title, body = ti, bo
		return "https://example.com/pr/1", nil
	}}
	if o := run(x, ToolGit, `{"action":"pr"}`); o.IsError || !strings.Contains(o.Text, "https://example.com/pr/1") {
		t.Fatalf("%+v", o)
	}
	if title != "Add a thing" || !strings.Contains(body, "It adds a thing.") {
		t.Fatalf("title %q body %q", title, body)
	}
	// the model's own title is kept
	run(x, ToolGit, `{"action":"pr","title":"Mine","body":"B"}`)
	if title != "Mine" || body != "B" {
		t.Fatalf("title %q body %q", title, body)
	}
}

func TestProposedPlanIsTidiedAndTheOutlineKeptIfThatFails(t *testing.T) {
	x := &Executor{Exec: newBox().exec, Draft: func(_ context.Context, k, m string) (string, error) {
		if k != DraftPlan {
			t.Fatalf("kind %q", k)
		}
		return "1. Edit a.go: " + m, nil
	}}
	if o := run(x, ToolPlan, `{"plan":"change a.go"}`); o.Plan != "1. Edit a.go: change a.go" {
		t.Fatalf("%q", o.Plan)
	}
	x.Draft = func(context.Context, string, string) (string, error) { return "", errors.New("down") }
	if o := run(x, ToolPlan, `{"plan":"change a.go"}`); o.Plan != "change a.go" {
		t.Fatalf("%q", o.Plan)
	}
	x.Draft = nil
	if o := run(x, ToolPlan, `{"plan":"change a.go"}`); o.Plan != "change a.go" {
		t.Fatalf("%q", o.Plan)
	}
}
