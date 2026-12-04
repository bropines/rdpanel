-- Access windows up to a day: approvals.window_seconds is now 60-86400 (the
-- panel settings agents.access_window_*_minutes pick the default and the cap).

-- +goose Up
ALTER TABLE approvals DROP CONSTRAINT approvals_window_seconds_check;
ALTER TABLE approvals ADD CONSTRAINT approvals_window_seconds_check CHECK (window_seconds BETWEEN 60 AND 86400);

-- +goose Down
UPDATE approvals SET window_seconds = 3600 WHERE window_seconds > 3600;
ALTER TABLE approvals DROP CONSTRAINT approvals_window_seconds_check;
ALTER TABLE approvals ADD CONSTRAINT approvals_window_seconds_check CHECK (window_seconds BETWEEN 60 AND 3600);
