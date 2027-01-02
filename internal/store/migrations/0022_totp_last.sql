-- +goose Up
-- The 30-second step of the last two-factor code an account used. A code of that step or an earlier one
-- is refused, also after a restart.
ALTER TABLE admins ADD COLUMN totp_last INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN totp_last INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE users DROP COLUMN totp_last;
ALTER TABLE admins DROP COLUMN totp_last;
