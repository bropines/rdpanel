-- Agent access windows (docs/acl-policy.md#access-windows):
--  * users.access_windows: a service account in window mode may connect to a
--    device only while a consumed approval of its own covers that device
--    (and the panel setting agents.access_windows_enforce is on).
--  * approvals.window_seconds: how long the window opened by consuming the
--    approval lasts; approvals.window_until: its end (NULL until consumed;
--    set to the closing time when an admin closes the window early).

-- +goose Up
ALTER TABLE users ADD COLUMN access_windows INTEGER NOT NULL DEFAULT 0 CHECK (access_windows IN (0, 1));
ALTER TABLE approvals ADD COLUMN window_seconds INTEGER NOT NULL DEFAULT 900 CHECK (window_seconds BETWEEN 60 AND 3600);
ALTER TABLE approvals ADD COLUMN window_until INTEGER NULL;
CREATE INDEX ix_approvals_window ON approvals (requester_user_id, window_until);

-- +goose Down
DROP INDEX ix_approvals_window;
ALTER TABLE approvals DROP COLUMN window_until;
ALTER TABLE approvals DROP COLUMN window_seconds;
ALTER TABLE users DROP COLUMN access_windows;
