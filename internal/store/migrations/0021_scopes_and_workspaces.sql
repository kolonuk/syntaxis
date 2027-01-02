-- +goose Up
-- Each session has its own workspace volume. workspace names it: the id of the session it was made for
-- (a branched session shares its parent's). Empty is the one volume per user that sessions made before
-- this shared; they keep it. "-" on a deleted session means its volume has been removed.
-- workspace_bytes is its size when it was last measured.
ALTER TABLE chat_sessions ADD COLUMN workspace TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_sessions ADD COLUMN workspace_bytes INTEGER NOT NULL DEFAULT 0;
-- users who have a shared volume, so retention looks for one only where there is one
INSERT OR REPLACE INTO settings (key, value) SELECT DISTINCT 'ws_legacy:' || user_id, '1' FROM chat_sessions;

-- Which sessions' commands are given a credential: "*" for every session, or a JSON list of
-- repositories ("github:owner/name"). What was stored before this keeps reaching every session until
-- its owner narrows it; anything new starts with no session.
ALTER TABLE secrets ADD COLUMN sessions TEXT NOT NULL DEFAULT '*';
ALTER TABLE connections ADD COLUMN sessions TEXT NOT NULL DEFAULT '*';

-- checkpoints are numbered per workspace, not per user
CREATE TABLE checkpoint_marks_new (
  user_id INTEGER NOT NULL,
  workspace TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL,
  session_id TEXT NOT NULL,
  message_id INTEGER NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, workspace, seq)
);
INSERT INTO checkpoint_marks_new (user_id, workspace, seq, session_id, message_id, label, created_at)
  SELECT user_id, '', seq, session_id, message_id, label, created_at FROM checkpoint_marks;
DROP TABLE checkpoint_marks;
ALTER TABLE checkpoint_marks_new RENAME TO checkpoint_marks;

-- +goose Down
CREATE TABLE checkpoint_marks_old (
  user_id INTEGER NOT NULL,
  seq INTEGER NOT NULL,
  session_id TEXT NOT NULL,
  message_id INTEGER NOT NULL,
  label TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, seq)
);
INSERT INTO checkpoint_marks_old (user_id, seq, session_id, message_id, label, created_at)
  SELECT user_id, seq, session_id, message_id, label, created_at FROM checkpoint_marks WHERE workspace = '';
DROP TABLE checkpoint_marks;
ALTER TABLE checkpoint_marks_old RENAME TO checkpoint_marks;
ALTER TABLE connections DROP COLUMN sessions;
ALTER TABLE secrets DROP COLUMN sessions;
DELETE FROM settings WHERE key LIKE 'ws_legacy:%';
ALTER TABLE chat_sessions DROP COLUMN workspace_bytes;
ALTER TABLE chat_sessions DROP COLUMN workspace;
