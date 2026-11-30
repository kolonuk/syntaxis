-- +goose Up
-- A session starts on the default sandbox grade (gvisor). An administrator can grant it a higher
-- grade; the grant is the session's grade and grade_kvm columns, and grade_requests is the record
-- of who asked, why and what was decided. Only the grant path changes these columns.
ALTER TABLE chat_sessions ADD COLUMN grade TEXT NOT NULL DEFAULT 'gvisor';
ALTER TABLE chat_sessions ADD COLUMN grade_kvm INTEGER NOT NULL DEFAULT 0;

CREATE TABLE grade_requests (
    id            TEXT PRIMARY KEY,
    session_id    TEXT NOT NULL,
    user_id       INTEGER NOT NULL,
    grade         TEXT NOT NULL,
    kvm           INTEGER NOT NULL DEFAULT 0,
    reason        TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL DEFAULT 'open', -- open, granted, refused, withdrawn, revoked
    granted_grade TEXT NOT NULL DEFAULT '',
    granted_kvm   INTEGER NOT NULL DEFAULT 0,
    note          TEXT NOT NULL DEFAULT '',
    decided_by    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    decided_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX grade_requests_session ON grade_requests (session_id);
CREATE INDEX grade_requests_state ON grade_requests (state);
-- a session has at most one open request
CREATE UNIQUE INDEX grade_requests_one_open ON grade_requests (session_id) WHERE state = 'open';

-- +goose Down
DROP INDEX grade_requests_one_open;
DROP INDEX grade_requests_state;
DROP INDEX grade_requests_session;
DROP TABLE grade_requests;
ALTER TABLE chat_sessions DROP COLUMN grade_kvm;
ALTER TABLE chat_sessions DROP COLUMN grade;
