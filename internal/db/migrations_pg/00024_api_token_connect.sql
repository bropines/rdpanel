-- API token scope 'connect': read-only like 'read', plus
-- POST /api/v1/admin/auth/client-token, which mints a short-lived client
-- token (the JWT hbbs checks for MUST_LOGIN and ACLs) for the token's owner,
-- so an agent such as RdMCP needs no password. auth_tokens.api_token_id ties
-- such client tokens to the API token: revoking it revokes them.

-- +goose Up
ALTER TABLE api_tokens DROP CONSTRAINT api_tokens_scope_check;
ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('read', 'write', 'connect'));

ALTER TABLE auth_tokens ADD COLUMN api_token_id BIGINT NULL;
CREATE INDEX ix_auth_tokens_api_token ON auth_tokens (api_token_id) WHERE api_token_id IS NOT NULL;

-- +goose Down
DROP INDEX ix_auth_tokens_api_token;
ALTER TABLE auth_tokens DROP COLUMN api_token_id;

DELETE FROM api_tokens WHERE scope = 'connect';
ALTER TABLE api_tokens DROP CONSTRAINT api_tokens_scope_check;
ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_scope_check CHECK (scope IN ('read', 'write'));
