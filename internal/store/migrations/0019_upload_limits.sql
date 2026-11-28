-- +goose Up
ALTER TABLE usage_daily ADD COLUMN upload_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN quota_upload_mb INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN uploads_disabled INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE users DROP COLUMN uploads_disabled;
ALTER TABLE users DROP COLUMN quota_upload_mb;
ALTER TABLE usage_daily DROP COLUMN upload_bytes;
