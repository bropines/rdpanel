# Admin API for scripts

Everything the panel UI does goes through its JSON API under `/api/v1/admin`. Scripts and
automation (inventory exports, audit shipping, provisioning users) can call the same API
with a **personal API token** instead of a browser session.

The full contract (every path, parameter and schema) is [`api/openapi.yaml`](../api/openapi.yaml)
(OpenAPI 3.1; load it into Swagger UI, Insomnia or a client generator).

## Interactive docs

The panel serves Swagger UI for this contract at **`/api/v1/docs`** on the admin host
(linked from the user menu, About and Profile → API tokens), and the spec itself at
`/api/v1/openapi.yaml` and `/api/v1/openapi.json`. Everything is bundled into the binary
(no CDN) and works under the panel's CSP.

- **Try it out** runs requests as you, with your browser session; the page adds the
  `X-CSRF-Token` header itself. **Authorize** → `bearerAuth` takes a personal API token
  (`rdp_…`) instead, to check what a script with that token may do.
- When the spec is requested via the `RDPANEL_ADMIN_URL` host, its `servers` URLs are
  absolute (`https://desk-admin.internal.example.com/api/v1/admin`), ready for client generators.
- `RDPANEL_API_DOCS` (YAML `api_docs`): `auth` (default) requires a signed-in session or
  an API token (browsers are redirected to the login and back, other clients get 401);
  `public` makes the page and spec readable without login (API calls still need auth);
  `off` answers 404. This is the default; admins change it at runtime in **Settings → General
  → API docs**.
- The routes live under `/api/v1/`, so your reverse proxy decides where they are
  reachable: with [split hosts](deploy.md#split-hosts-public-client-api--internal-admin-panel)
  the public vhost 404s `/api/v1/*` and the docs stay internal.

```sh
curl -H "Authorization: Bearer $RDPANEL_TOKEN" https://desk-admin.internal.example.com/api/v1/openapi.json -o rdpanel-openapi.json
```

## Where the API lives

The admin API is served on the panel's host: `RDPANEL_ADMIN_URL` when the panel has its
own (internal) host, otherwise `RDPANEL_PUBLIC_URL`. With split hosts
([deploy.md](deploy.md#split-hosts-public-client-api--internal-admin-panel)) scripts must
reach the internal admin host; the public host only serves the RustDesk client API, and
API tokens are **not** accepted there (`/api/*` keeps using client tokens).

## Create a token

Profile & security → **API tokens** → **Create token**:

- **Name**: to recognise it later ("backup script", "Grafana").
- **Access**: *Read only* allows only `GET`/`HEAD` requests (any other method answers 403
  `insufficient_scope`); *Full access* can do everything you can do in the panel;
  *Connect (agents)* (`connect`) is read only too, and can also mint client tokens, request
  and use approvals and send the agent's journal (below).
- **Expires**: any number of days (1-3650), or never.

The token (`rdp_` followed by 40 letters and digits) is shown **once**; copy it into your
secrets manager. The panel stores only its SHA-256 hash and shows the first characters
(`rdp_7Hq2xK…`), the last use time and IP.

A token acts as you with your **current** role: if you are demoted to `user`, it loses admin
endpoints; if your account is disabled, or the token is expired or revoked, requests get 401.
Revoke tokens in the same card; admins can list and revoke anyone's tokens in the user's
drawer (Users → user → Security). Creating and revoking tokens is recorded in the admin
audit log, and actions performed with a token carry `via_api_token` in their details.

Limits by design: a token cannot create or revoke tokens, and cannot use the
`/me/security/*` endpoints (password, 2FA, passkeys, sessions); those answer 403
`cookie_session_required`. Failed token attempts are rate-limited per client IP like logins
(429 with `Retry-After`). Requests with a token need no CSRF header.

## Examples

```sh
export RDPANEL=https://desk-admin.internal.example.com
export RDPANEL_TOKEN=rdp_...   # from the panel; keep it out of shell history and logs
```

Who am I:

```sh
curl -fsS -H "Authorization: Bearer $RDPANEL_TOKEN" "$RDPANEL/api/v1/admin/auth/me"
```

List online devices (paginated: `page`, `page_size` up to 500):

```sh
curl -fsS -H "Authorization: Bearer $RDPANEL_TOKEN" \
  "$RDPANEL/api/v1/admin/devices?online=true&page_size=500" | jq '.items[] | {rustdesk_id, hostname, os}'
```

Admin audit since a date (admin role):

```sh
curl -fsS -H "Authorization: Bearer $RDPANEL_TOKEN" \
  "$RDPANEL/api/v1/admin/audit/admin?from=2026-10-01T00:00:00Z&page_size=100"
```

Connection audit:

```sh
curl -fsS -H "Authorization: Bearer $RDPANEL_TOKEN" "$RDPANEL/api/v1/admin/audit/connections?page_size=50"
```

Live events (Server-Sent Events; presence changes, device updates, connections):

```sh
curl -N -H "Authorization: Bearer $RDPANEL_TOKEN" "$RDPANEL/api/v1/events"
```

A write call with a *Full access* token (no CSRF header needed):

```sh
curl -fsS -X POST -H "Authorization: Bearer $RDPANEL_TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"ops"}' "$RDPANEL/api/v1/admin/user-groups"
```

## Sharing a personal address book

A personal address book can be shared read-only with a user or a user group: the whole
book, or only the entries with one of its tags. Readers see exactly that, in the panel and
in RustDesk clients (it appears among their shared address books as
"*owner* (personal)"), with only the shared tag names.

- Only the owner shares (admins can view and remove shares but not add them), always with
  `permission: "read"`; changing a share answers 409 `personal_book`, delete it and share
  again instead.
- The owner confirms in the same request with `password`, `code` (TOTP or recovery) or
  `passkey`: `POST /me/security/step-up/passkey` returns a ceremony, run
  `navigator.credentials.get()` and pass `{ceremony_id, credential}`. Without one the answer
  is 401 `reauth_required`. API tokens cannot confirm, so scripts and agents cannot share
  a personal book, unless an admin turns on **Settings → Personal book sharing by API
  token** (`agents.personal_share_api_tokens`, off by default): then the owner's own
  write API token shares without a confirmation (still read-only, still owner only), and
  the audit records `confirmed_with: "api_token"` with the token prefix.
- Deleting the tag deletes its shares: a share never widens to the whole book.
- Recorded in the admin audit log as `address_book.share.create` with `personal`,
  `confirmed_with` and the tag.

```json
POST /address-books/{book_id}/shares
{"grantee_type": "user", "grantee_id": 42, "permission": "read", "tag_id": 7, "password": "..."}
```

## Declarative Access Policy (HuJSON)

Manage all connection ACL rules, roles, and automated test assertions in a single version-controlled HuJSON file:

- **Get current policy:** `GET /api/v1/admin/acls/policy`
- **Dry-run validation / test:** `POST /api/v1/admin/acls/policy/test`
- **Atomic update:** `PUT /api/v1/admin/acls/policy`

```sh
# Dry-run validate policy with assertions
curl -fsS -X POST -H "Authorization: Bearer $RDPANEL_TOKEN" -H "Content-Type: application/json" \
  -d "{\"policy\": $(jq -Rs . < policy.hujson)}" \
  "$RDPANEL/api/v1/admin/acls/policy/test"

# Apply policy
curl -fsS -X PUT -H "Authorization: Bearer $RDPANEL_TOKEN" -H "Content-Type: application/json" \
  -d "{\"policy\": $(jq -Rs . < policy.hujson)}" \
  "$RDPANEL/api/v1/admin/acls/policy"
```

Full specification and GitOps workflow guide: [`docs/acl-policy.md`](acl-policy.md).

Errors always have the body `{"error":{"code":"...","message":"..."}}`; the codes are
listed at the top of `api/openapi.yaml`.

## AI agents (MCP)

The same tokens drive the MCP server for AI agents: `rdpanel mcp` (stdio) or the opt-in
`/api/v1/mcp` endpoint. `GET /auth/me` reports the token's access as `api_token_scope`
(`read`, `write` or `connect`) so clients can hide what they cannot do. See [mcp.md](mcp.md).

Agents that connect to devices themselves (RdMCP) use two more endpoints:

- `GET /auth/me/access`: the devices I may connect to, filtered and paged like `/devices`,
  each with the decision hbbs would get (`cause`, `rule`, `role`, `capabilities`) and what my
  address books say about it (`tags`, `books`, `password_available`). Admins get every device.
- `POST /auth/client-token` (API token with `connect` or `write` access): a client token for
  my account that lives at most an hour (`expires_in`, 60-3600 s) and never past the API
  token's expiry. hbbs accepts it like a signed-in client's (MUST_LOGIN, connection rules)
  and so does the client API (`/api/ab/*`). Request a new one before `expires_at`. Each call
  is audited (`api_token.client_token`); revoking the API token revokes the client tokens
  minted from it.

See [acl-policy.md → AI agents](acl-policy.md#ai-agents) for the setup.

### Service accounts

An agent should not run as a person. Users → **New user** → *Service account* creates an
account that cannot sign in with a password (or OIDC, passkeys, the client login), cannot be
an admin and has no 2FA; it works only through API tokens an admin issues for it in its
drawer (**Issue token**, or `POST /users/{user_id}/api-tokens` with the same body as
`POST /me/api-tokens`). Give it a user group, connection rules and address books like any
user; hbbs and `/auth/me/access` treat it the same way. An account is a service account
from its creation on (`is_service` is create-only). With `access_windows`
(`PATCH /users/{id}`, service accounts only) it may connect only within access windows
([acl-policy.md → Access windows](acl-policy.md#access-windows)).

### Approvals

Before a risky action an agent asks a person:

- `POST /approvals` (`connect` or `write` token): `summary` (what a person reads,
  up to 2000 characters), `level` (up to 128 characters), optional `actor` (the agent's
  client, shown to the admin), `targets` (device ids), `targets_sha256`,
  `args_sha256` (sha256 hex of the exact command or arguments, computed by the agent),
  optional `why` (reasons), `ttl_seconds` (60-3600, default 600) and `window_seconds`
  (60-3600, default 900: the access window consuming opens). `targets_sha256` is the
  sha256 hex of the sorted, de-duplicated device ids joined with `\n`; the panel checks it
  against `targets` (400 otherwise). At most 20 pending requests per account (409
  `approval_limit`) and 30 requests a minute.
- Admins see the queue in **Approvals** (the sidebar shows how many wait), in the webhook
  and in Telegram (`approval.requested`, with a link). `POST /approvals/{id}/decision`
  (`{"decision": "approve"|"deny", "reason"}`) needs a signed-in admin in the browser (not
  an API token) who is not the requester (403 `self_approval`).
- Every answer carries `url`, the request in the panel, to show a person.
- The agent polls `GET /approvals/{id}` (only the requester and admins see a request) and,
  right before it acts, calls `POST /approvals/{id}/consume` with the same `args_sha256`
  and `targets_sha256`. That works once: 409 `approval_pending`, `approval_denied`,
  `approval_expired` or `approval_consumed`; 422 `approval_mismatch` if the command or
  the device set differs (audited; the approval stays usable for the real command). A
  request of someone else, or none at all, answers 404. The answer names the admin who
  approved in `decided_by.name`, and `window_until` ends the access window it opened for
  `targets`.
- An admin can end that window early: **Close window** on the card, or
  `POST /approvals/{id}/close-window` (browser session; 409 `approval_window_closed`
  without an open window).

Every step is in the admin audit log (`approval.request`, `approval.approve`,
`approval.deny`, `approval.consume`, `approval.mismatch`, `approval.window_close`). Requests that nobody decides
expire.

### Agent journal

`POST /audit/external` (`connect` or `write` token) stores what the agent did:
`{"records": [...]}` with 1-500 records, each with `event_id` (1-128 characters, unique per
account), `time`, `tool` and optionally `actor`, `level`, `decision`, `approved_by`,
`targets`, `error`; other fields are kept as sent. A record may be up to 64 KiB, a request
up to 8 MiB (413), 120 requests a minute. Sending a record again is harmless: the answer
`{"accepted", "duplicates"}` counts records already stored. Admins read the journal in
Audit → **Agents** (`GET /audit/agents`, filters `user_id`, `tool`, `decision`, `target`,
`q`, `from`, `to`); it is kept for the `agent_audit` retention (365 days by default).

## Monitoring

`rdpanel_auth_api_token_requests_total{result="success|failure|rate_limited"}` counts
requests that presented a token ([monitoring.md](monitoring.md)). Tokens never appear in
logs.

