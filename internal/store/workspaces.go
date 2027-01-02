// SPDX-License-Identifier: GPL-2.0-or-later

package store

import (
	"context"
	"time"
)

// WorkspaceGone marks a deleted session whose workspace volume has been removed.
const WorkspaceGone = "-"

// Workspace is one workspace volume: whose it is and how it was last used.
type Workspace struct {
	UserID   int64
	Name     string // ChatSession.Workspace; empty is the user's old shared one
	LastUsed time.Time
	Sessions int // sessions that still use it
}

// SetWorkspaceBytes records the measured size of a session's workspace.
func (s *SQLite) SetWorkspaceBytes(ctx context.Context, sessionID string, n int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE chat_sessions SET workspace_bytes=? WHERE id=?`, n, sessionID)
	return err
}

// WorkspaceBytes is the size of all of a user's workspaces together, as last measured. Sessions that
// share a workspace count once.
func (s *SQLite) WorkspaceBytes(ctx context.Context, userID int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(b),0) FROM (SELECT MAX(workspace_bytes) AS b FROM chat_sessions
WHERE user_id=? AND workspace<>? AND (deleted=0 OR workspace<>'') GROUP BY workspace)`, userID, WorkspaceGone).Scan(&n)
	return n, err
}

// ListWorkspaces lists a user's workspaces, for retention. Deleted sessions count towards when the old
// shared one was last used: its files outlive them.
func (s *SQLite) ListWorkspaces(ctx context.Context, userID int64) ([]Workspace, error) {
	return s.queryWorkspaces(ctx, `SELECT user_id,workspace,MAX(updated_at),SUM(deleted=0) FROM chat_sessions
WHERE user_id=? AND (deleted=0 OR workspace='') GROUP BY workspace ORDER BY workspace`, userID)
}

// OrphanWorkspaces lists workspaces whose sessions have all been deleted and whose volume may still exist.
func (s *SQLite) OrphanWorkspaces(ctx context.Context) ([]Workspace, error) {
	return s.queryWorkspaces(ctx, `SELECT user_id,workspace,MAX(updated_at),SUM(deleted=0) AS live FROM chat_sessions
WHERE workspace NOT IN ('',?) GROUP BY user_id,workspace HAVING live=0`, WorkspaceGone)
}

func (s *SQLite) queryWorkspaces(ctx context.Context, q string, args ...any) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var at int64
		if err := rows.Scan(&w.UserID, &w.Name, &at, &w.Sessions); err != nil {
			return nil, err
		}
		w.LastUsed = fromTS(at)
		out = append(out, w)
	}
	return out, rows.Err()
}

// WorkspaceRemoved records that a workspace's volume is gone: live sessions start with an empty one,
// deleted ones are done with.
func (s *SQLite) WorkspaceRemoved(ctx context.Context, userID int64, name string) error {
	if name == "" {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE chat_sessions SET workspace_bytes=0 WHERE user_id=? AND workspace=?`, userID, name); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE chat_sessions SET workspace=? WHERE user_id=? AND workspace=? AND deleted=1`, WorkspaceGone, userID, name)
	return err
}

// SetSecretSessions sets which sessions are given a user's secret.
func (s *SQLite) SetSecretSessions(ctx context.Context, scope string, ownerID int64, name, sessions string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE secrets SET sessions=? WHERE scope=? AND owner_id=? AND name=?`, sessions, scope, ownerID, name)
	return affected(res, err)
}

// SetConnectionSessions sets which sessions are given a connection's credentials.
func (s *SQLite) SetConnectionSessions(ctx context.Context, userID int64, kind, sessions string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE connections SET sessions=? WHERE user_id=? AND kind=?`, sessions, userID, kind)
	return affected(res, err)
}
