-- API token scope 'connect': read-only like 'read', plus
-- POST /api/v1/admin/auth/client-token, which mints a short-lived client
-- token (the JWT hbbs checks for MUST_LOGIN and ACLs) for the token's owner,
-- so an agent such as RdMCP needs no password. auth_tokens.api_token_id ties
-- such client tokens to the API token: revoking it revokes them.

-- +goose Up
CREATE TABLE api_tokens_new (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    prefix       TEXT    NOT NULL CHECK (length(prefix) BETWEEN 1 AND 16),
    token_sha256 BLOB    NOT NULL UNIQUE CHECK (length(token_sha256) = 32),
    scope        TEXT    NOT NULL CHECK (scope IN ('read', 'write', 'connect')),
    expires_at   INTEGER NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NULL,
    last_used_ip TEXT    NULL,
    revoked_at   INTEGER NULL
);
INSERT INTO api_tokens_new SELECT id, user_id, name, prefix, token_sha256, scope, expires_at, created_at,
    last_used_at, last_used_ip, revoked_at FROM api_tokens;
DROP TABLE api_tokens;
ALTER TABLE api_tokens_new RENAME TO api_tokens;
CREATE INDEX ix_api_tokens_user ON api_tokens (user_id, created_at);

ALTER TABLE auth_tokens ADD COLUMN api_token_id INTEGER NULL;
CREATE INDEX ix_auth_tokens_api_token ON auth_tokens (api_token_id) WHERE api_token_id IS NOT NULL;

-- +goose Down
DROP INDEX ix_auth_tokens_api_token;
ALTER TABLE auth_tokens DROP COLUMN api_token_id;

DELETE FROM api_tokens WHERE scope = 'connect';
CREATE TABLE api_tokens_old (
    id           INTEGER PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 64),
    prefix       TEXT    NOT NULL CHECK (length(prefix) BETWEEN 1 AND 16),
    token_sha256 BLOB    NOT NULL UNIQUE CHECK (length(token_sha256) = 32),
    scope        TEXT    NOT NULL CHECK (scope IN ('read', 'write')),
    expires_at   INTEGER NULL,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER NULL,
    last_used_ip TEXT    NULL,
    revoked_at   INTEGER NULL
);
INSERT INTO api_tokens_old SELECT id, user_id, name, prefix, token_sha256, scope, expires_at, created_at,
    last_used_at, last_used_ip, revoked_at FROM api_tokens;
DROP TABLE api_tokens;
ALTER TABLE api_tokens_old RENAME TO api_tokens;
CREATE INDEX ix_api_tokens_user ON api_tokens (user_id, created_at);
