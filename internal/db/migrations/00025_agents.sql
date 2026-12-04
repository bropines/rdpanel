-- Agents (RdMCP and similar):
--  * users.is_service marks a service account: no password, no interactive
--    sign-in, never an admin (enforced in the store and at every sign-in
--    path); it works only through the API tokens an admin issues for it.
--  * approvals: a request from an agent that a human (not the requester)
--    approves or denies in the panel; an approved request is consumed once,
--    for the exact call (args_sha256) and device set it was asked for.
--  * agent_audit: the agent's own journal (what it ran, where, the outcome),
--    sent to the panel; event_id makes resending harmless.

-- +goose Up
ALTER TABLE users ADD COLUMN is_service INTEGER NOT NULL DEFAULT 0 CHECK (is_service IN (0, 1));

CREATE TABLE approvals (
    id                 TEXT    PRIMARY KEY CHECK (length(id) BETWEEN 16 AND 64),
    requester_user_id  INTEGER NULL REFERENCES users (id) ON DELETE SET NULL,
    requester_name     TEXT    NOT NULL DEFAULT '',
    api_token_id       INTEGER NULL,
    actor              TEXT    NOT NULL DEFAULT '' CHECK (length(actor) <= 128),
    summary            TEXT    NOT NULL CHECK (length(summary) BETWEEN 1 AND 2000),
    level              TEXT    NOT NULL CHECK (length(level) BETWEEN 1 AND 128),
    targets            TEXT    NOT NULL DEFAULT '[]',
    targets_sha256     TEXT    NOT NULL CHECK (length(targets_sha256) = 64),
    args_sha256        TEXT    NOT NULL CHECK (length(args_sha256) = 64),
    why                TEXT    NOT NULL DEFAULT '[]',
    status             TEXT    NOT NULL CHECK (status IN ('pending', 'approved', 'denied', 'consumed')),
    decided_by_user_id INTEGER NULL REFERENCES users (id) ON DELETE SET NULL,
    decided_by_name    TEXT    NOT NULL DEFAULT '',
    decision_reason    TEXT    NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    expires_at         INTEGER NOT NULL,
    decided_at         INTEGER NULL,
    consumed_at        INTEGER NULL
);
CREATE INDEX ix_approvals_status ON approvals (status, created_at);
CREATE INDEX ix_approvals_created ON approvals (created_at);

CREATE TABLE agent_audit (
    id            INTEGER PRIMARY KEY,
    event_id      TEXT    NOT NULL CHECK (length(event_id) BETWEEN 1 AND 128),
    user_id       INTEGER NULL REFERENCES users (id) ON DELETE SET NULL,
    user_name     TEXT    NOT NULL DEFAULT '',
    occurred_at   INTEGER NOT NULL,
    received_at   INTEGER NOT NULL,
    actor         TEXT    NOT NULL DEFAULT '',
    tool          TEXT    NOT NULL CHECK (length(tool) BETWEEN 1 AND 128),
    level         TEXT    NOT NULL DEFAULT '',
    decision      TEXT    NOT NULL DEFAULT '',
    approved_by   TEXT    NOT NULL DEFAULT '',
    targets       TEXT    NOT NULL DEFAULT '[]',
    error         TEXT    NOT NULL DEFAULT '',
    record        TEXT    NOT NULL,
    UNIQUE (user_id, event_id)
);
CREATE INDEX ix_agent_audit_occurred ON agent_audit (occurred_at);
CREATE INDEX ix_agent_audit_received ON agent_audit (received_at);

-- +goose Down
DROP TABLE agent_audit;
DROP TABLE approvals;
ALTER TABLE users DROP COLUMN is_service;
