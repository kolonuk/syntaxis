// SPDX-License-Identifier: GPL-2.0-or-later

package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// A database from before sessions had their own workspace and credentials: nothing it holds may be lost,
// old sessions keep the shared workspace, and old credentials still reach every session.
func TestUpgradeToScopesAndWorkspaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(migrationsFS)
	goose.SetLogger(goose.NopLogger())
	_ = goose.SetDialect("sqlite3")
	if err := goose.UpTo(db, "migrations", 20); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id,email,name,created_at) VALUES (1,'a@example.com','A',1),(2,'b@example.com','B',1)`,
		`INSERT INTO chat_sessions (id,user_id,title,model,created_at,updated_at) VALUES ('s1',1,'t','m',1,1),('s2',1,'t','m',1,2)`,
		`INSERT INTO secrets (scope,owner_id,name,ciphertext,created_at) VALUES ('user',1,'TOK',x'01',1)`,
		`INSERT INTO connections (user_id,kind) VALUES (1,'github')`,
		`INSERT INTO checkpoint_marks (user_id,seq,session_id,message_id,label,created_at) VALUES (1,4,'s1',9,'before',1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = db.Close()

	s, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if c, err := s.GetChatSession(ctx, "s1"); err != nil || c.Workspace != "" {
		t.Fatalf("%+v %v", c, err)
	}
	if x, err := s.GetSecret(ctx, "user", 1, "TOK"); err != nil || x.Sessions != "*" {
		t.Fatalf("%+v %v", x, err)
	}
	if cs, err := s.ListConnections(ctx, 1); err != nil || len(cs) != 1 || cs[0].Sessions != "*" {
		t.Fatalf("%+v %v", cs, err)
	}
	if m, err := s.GetCheckpointMark(ctx, 1, "", 4); err != nil || m.MessageID != 9 {
		t.Fatalf("%+v %v", m, err)
	}
	// only the user who had sessions has an old shared workspace for retention to look after
	for id, want := range map[string]string{"1": "1", "2": ""} {
		if v, _ := s.GetSetting(ctx, "ws_legacy:"+id, ""); v != want {
			t.Errorf("user %s: %q", id, v)
		}
	}
	// what is added from now on starts with no session
	_ = s.PutSecret(ctx, Secret{Scope: "user", OwnerID: 1, Name: "NEW", Ciphertext: []byte{1}})
	if x, _ := s.GetSecret(ctx, "user", 1, "NEW"); x.Sessions != "[]" {
		t.Fatalf("a new secret reaches %q", x.Sessions)
	}
	// and the change can be undone
	if err := goose.DownTo(s.db, "migrations", 20); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(s.db, "migrations"); err != nil {
		t.Fatal(err)
	}
}
