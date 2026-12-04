-- Access windows up to a day: approvals.window_seconds is now 60-86400 (the
-- panel settings agents.access_window_*_minutes pick the default and the cap).
-- SQLite cannot change a column CHECK, so the column is rebuilt.

-- +goose Up
ALTER TABLE approvals ADD COLUMN window_seconds_new INTEGER NOT NULL DEFAULT 900 CHECK (window_seconds_new BETWEEN 60 AND 86400);
UPDATE approvals SET window_seconds_new = window_seconds;
ALTER TABLE approvals DROP COLUMN window_seconds;
ALTER TABLE approvals RENAME COLUMN window_seconds_new TO window_seconds;

-- +goose Down
ALTER TABLE approvals ADD COLUMN window_seconds_old INTEGER NOT NULL DEFAULT 900 CHECK (window_seconds_old BETWEEN 60 AND 3600);
UPDATE approvals SET window_seconds_old = MIN(window_seconds, 3600);
ALTER TABLE approvals DROP COLUMN window_seconds;
ALTER TABLE approvals RENAME COLUMN window_seconds_old TO window_seconds;
