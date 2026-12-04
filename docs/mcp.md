# MCP server for AI agents

RD Panel ships a [Model Context Protocol](https://modelcontextprotocol.io) server so AI agents
(Claude Code, Claude Desktop and other MCP clients) can administer the panel: list devices and
who is online, look into users, groups, address books, ACLs and the audit logs, check hbbs/hbbr,
and, when you allow it, change things.

It does **not** control remote devices (connecting, screenshots, file transfer): that is the job
of a RustDesk client. The MCP server only does what the panel's admin API does.

## How it works

Every tool is one admin API call made with **your personal API token** ([api.md](api.md#create-a-token)).
The MCP layer adds no rights:

- the token acts as its user with that user's **current role**: a `user`-role token sees only
  their own devices and books, and admin-only tools are not even offered;
- a **Read only** token gets read tools only (the panel would refuse anything else with
  `403 insufficient_scope`);
- the panel's rate limits apply, and every change lands in the admin audit log with
  `via_api_token`;
- tools never return secrets: the API keeps passwords write-only, endpoints that hand out
  secrets (web client credentials, enrollment tokens, share-link tokens, TOTP seeds) are not
  reachable, and any field named like a password, secret or token reads `[redacted]`.
  Passwords cannot be set through MCP at all: use the panel or `rdpanel user reset-password`.

On top of that you choose a **tier**. Tools above it are not registered, so the agent never
sees them:

| tier | how to enable | tools |
|---|---|---|
| `read` | default | `whoami`, `about`, `dashboard`, `server_health`; devices (`list_devices`, `get_device`, `device_facets`); users and groups (`list_users`, `get_user`, `list_user_sessions`, `list_user_api_tokens`, `lookup_users`, `lookup_user_groups`, `list_user_groups`, `list_device_groups`); address books (`list_address_books`, `get_address_book`, `list_address_book_entries`, `list_address_book_shares`, `list_address_book_tags`); audit (`audit_connections`, `audit_files`, `audit_logins`, `audit_admin`, `audit_alarms`); access control (`list_acls`, `get_acl`, `get_acl_policy`, `test_acl`, `test_acl_policy`, `list_control_roles`, `list_strategies`, `get_strategy`); hbbs/hbbr (`get_server_settings`, `get_client_config`, `get_client_options`, `list_blocked_ips`, `list_ip_changes`, `list_punch_requests`, `relay_usage`, `server_logs`, `list_console_commands`); relays (`list_relays`, `get_relay`, `relay_sessions`, `relay_traffic`, `list_federation_peers`, `list_share_links`); settings (`get_panel_settings`, `get_email_settings`, `get_ldap_settings`, `list_identity_providers`); `api_get` (read-only GET of any other admin API path) |
| `write` | `--allow-write` / `RDPANEL_MCP=write` | `update_device`, `create_user` (role `user`, no password), `update_user` (profile only), user/device group create/update, address books (create, rename, add/update entries, add devices, tag entries, create tags, share, change share), ACL rules, control roles and client strategies create/update, `ldap_sync`, `reapply_server_settings` |
| `dangerous` | `--allow-dangerous` / `RDPANEL_MCP=dangerous` | deletions (`delete_device`, `delete_user`, groups, books, entries, tags, shares, ACLs, roles, strategies), `bulk_devices`, `kick_device`, `set_user_access` (role, enable/disable, 2FA requirement), `reset_user_totp` (turns a user's 2FA off), `revoke_user_sessions`, `revoke_user_session`, `apply_acl_policy`, `update_server_settings` (hbbs/hbbr), `update_panel_settings`, `unblock_ip`, `forget_ip_changes`, `hbbs_console` |

`test_acl` and `test_acl_policy` change nothing, but they are `POST` requests, so a read-only
token does not get them.

Dangerous tools are marked `[DANGEROUS]` in their description and annotated
`destructiveHint: true`; read tools are annotated `readOnlyHint: true`, so clients that ask
before running non-read-only tools (Claude Code does by default) ask you. Each dangerous tool
also takes a `confirm` argument that must repeat the target (the id, the IP, the command, or
the word `apply` for policy and settings changes); a call with a wrong or missing `confirm` is
refused before anything reaches the panel.

The panel shows ready-made commands for both under **Profile & security → Connect an AI agent
(MCP)**, with the endpoint state; admins switch the endpoint mode right there or in
**Settings → General**. **Generate token** there creates a personal API token (read only or
read and write, lifetime in days or none) and fills it into the commands.

The token can stay out of the agent's chat: with **In an environment variable** you run one
command yourself that stores it in `RDPANEL_TOKEN` for your user
(`[Environment]::SetEnvironmentVariable(...)` on Windows, `~/.profile` elsewhere), and the
commands for the agent only reference the variable: `rdpanel mcp` reads `RDPANEL_TOKEN` itself,
and Claude Code expands `${RDPANEL_TOKEN}` in an HTTP server's headers (`claude mcp add-json`
or a project `.mcp.json`). Restart the terminal and the agent after setting it.

Two ways to run it:

- **stdio** (`rdpanel mcp`): the agent starts the `rdpanel` binary on your machine; it talks to
  the panel's admin API over HTTPS. Nothing to enable on the server.
- **Streamable HTTP** inside the panel (`/api/v1/mcp`): off by default; an admin enables it in
  the panel (or `RDPANEL_MCP` sets the default) and every MCP client authenticates with its own
  API token.

## stdio: `rdpanel mcp`

```
rdpanel mcp [--url URL] [--token-file FILE] [--allow-write] [--allow-dangerous]
```

| setting | meaning |
|---|---|
| `--url` / `RDPANEL_URL` | the panel's admin host, e.g. `https://desk-admin.example.com` (with [split hosts](deploy.md#split-hosts-public-client-api--internal-admin-panel), the internal one: the public host does not accept API tokens) |
| `RDPANEL_TOKEN` or `--token-file` | the API token (`rdp_…`). Never passed as a flag: command lines are visible to other processes |
| `--allow-write`, `--allow-dangerous` | raise the tier (`--allow-dangerous` includes write) |

On start it checks the token with `GET /auth/me` and prints one line to stderr
(`rdpanel mcp: https://… as alice (role admin, token write), tier read, 53 tools`); a refused
token stops it with a clear error. Stdout carries only the protocol.

Getting the binary on your workstation, any of:

- `go install github.com/bropines/rdpanel/cmd/rdpanel@latest` (Go 1.26+; Windows, macOS, Linux);
- `make build` in a checkout (`bin/rdpanel`);
- the image, without a local binary:
  `docker run -i --rm -e RDPANEL_URL -e RDPANEL_TOKEN --entrypoint /usr/bin/rdpanel ghcr.io/bropines/rdpanel:latest mcp`.

### Claude Code

Create a token in the panel (Profile & security → **API tokens**; *Read only* is enough to look
around), then:

```sh
claude mcp add rdpanel --scope user \
  --env RDPANEL_URL=https://desk-admin.example.com \
  --env RDPANEL_TOKEN=rdp_... \
  -- rdpanel mcp
```

`--env` values are stored in plain text in `~/.claude.json`. To keep the token in a file only
you can read instead:

```sh
claude mcp add rdpanel --scope user --env RDPANEL_URL=https://desk-admin.example.com \
  -- rdpanel mcp --token-file ~/.config/rdpanel/token
```

Allow changes by appending `--allow-write` (or `--allow-dangerous`) after `rdpanel mcp`, ideally
with a *Full access* token used for nothing else. Check with `claude mcp list`, or `/mcp` inside
Claude Code.

### Claude Desktop

Settings → Developer → **Edit Config** opens `claude_desktop_config.json`; add:

```json
{
  "mcpServers": {
    "rdpanel": {
      "command": "C:\\Tools\\rdpanel.exe",
      "args": ["mcp", "--url", "https://desk-admin.example.com", "--token-file", "C:\\Users\\me\\.rdpanel-token"]
    }
  }
}
```

(macOS/Linux: `"command": "/usr/local/bin/rdpanel"`, a POSIX token path.) Restart Claude
Desktop; the tools appear under the connector menu. Other MCP clients (Cursor, VS Code, …) use
the same command and arguments.

## Streamable HTTP: `/api/v1/mcp`

| variable (yaml key) | default | meaning |
|---|---|---|
| `RDPANEL_MCP` (`mcp`) | `off` | `off` = 404; `read`, `write` or `dangerous` = the highest tier offered |

That is the default. The mode is a panel setting (`mcp.mode` in `PATCH /settings`): admins
change it in **Settings → General** or under **Profile & security → Connect an AI agent**; it
takes effect on the next request, and once saved it overrides `RDPANEL_MCP`.

- Only `Authorization: Bearer rdp_…` is accepted: no token is `401` (with `WWW-Authenticate`), a
  panel session cookie is `403 api_token_required` (it would let any page you visit drive the
  panel).
- Each request is served for its own token: the tool list depends on the tier, that token's
  scope and its user's role, and tool calls run in-process as that token (same audit IP and
  rate limits as a direct API call).
- Stateless streamable HTTP with JSON responses (no sessions, no server-to-client stream).
- It lives under `/api/v1/`, so a reverse proxy that keeps `/api/v1/*` internal (split hosts)
  keeps it internal too.

Claude Code:

```sh
claude mcp add --transport http rdpanel https://desk-admin.example.com/api/v1/mcp \
  --header "Authorization: Bearer rdp_..."
```

Claude Desktop's connector UI expects OAuth, which the panel does not offer; use the stdio
setup above there.

## Agents that act on devices

An agent that changes devices itself (RdMCP) should run as a **service account** with a
`connect` token, ask for **approvals** before risky actions and send its **journal** to the
panel; see [api.md → AI agents](api.md#ai-agents-mcp). Approval requests reach admins in
the Approvals page, the webhook and Telegram ([configuration.md → Telegram](configuration.md#telegram)).
A person can give the agent's service account part of their personal address book: share it
by a tag, read-only ([api.md](api.md#sharing-a-personal-address-book)). The agent cannot
share a personal book with its own token; with **Settings → Personal book sharing by API
token** on, an agent given the owner's write token can tag the entries and share them itself.
With [access windows](acl-policy.md#access-windows) it may connect only to devices an
approval covers, for 15 minutes by default (Settings → General sets the default and the
longest window, up to a day).

## Tips for agents and humans

- Devices have an internal `device_id` and the `rustdesk_id` users type; `list_devices` with
  `q` finds either.
- Lists are paginated: `page` from 1, `page_size` up to 500 (default 50).
- `api_get` reaches any other GET endpoint of [`api/openapi.yaml`](../api/openapi.yaml)
  (for example `/relays/3/usage`); secret, download and streaming endpoints are refused.
- `rdcli` has its own MCP server for working *on* devices over the RustDesk protocol; the two
  complement each other.
