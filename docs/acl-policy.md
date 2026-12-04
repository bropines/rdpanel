# Declarative Access Policy (HuJSON / JSON API)

RD Panel provides a declarative, Tailscale-style access control policy engine.
Instead of clicking through multiple forms and modal dialogs to manage individual
rules and roles, administrators can define the entire authorization posture in a
single version-controlled policy file formatted in **HuJSON** (JSON with comments
and trailing commas).

The policy file is managed via the panel UI (**Access Control → Policy Editor**),
the admin REST API, or an automated GitOps pipeline.

---

## 1. File Format and Structure

The policy file is written in **HuJSON** (`.hujson` / `.jsonc`). Standard single-line
`//` and block `/* */` comments as well as trailing commas are fully supported and
preserved.

### Example Policy

```jsonc
{
  // Schema version (currently 1)
  "version": 1,

  // Custom Control Roles defining session permissions
  "roles": {
    "view-only": {
      "note": "Read-only screen observation without control",
      "allow_keyboard_mouse": false,
      "allow_clipboard": false,
      "allow_file_transfer": false,
      "allow_audio": true,
      "allow_tcp_tunneling": false,
      "allow_terminal": false,
      "allow_restart": false
    },
    "support-tier1": {
      "note": "Standard IT support without reboot or tunneling",
      "allow_keyboard_mouse": true,
      "allow_clipboard": true,
      "allow_file_transfer": true,
      "allow_audio": true,
      "allow_tcp_tunneling": false,
      "allow_terminal": false,
      "allow_restart": false
    }
  },

  // Connection Access Rules evaluated by priority
  "acls": [
    {
      "name": "Deny contractor access to production databases",
      "action": "deny",
      "src": ["group:contractors"],
      "dst": ["device_group:production-db"],
      "priority": 10
    },
    {
      "name": "Helpdesk remote support for office workstations",
      "action": "allow",
      "src": ["group:it-support"],
      "dst": ["device_group:workstations"],
      "role": "support-tier1",
      "priority": 100
    },
    {
      "name": "Senior sysadmin emergency wildcard access",
      "action": "allow",
      "src": ["user:alex"],
      "dst": ["*"],
      "priority": 200
    }
  ],

  // Automated test assertions verified on save and in CI/CD
  "tests": [
    {
      "src": "user:contractor_john",
      "dst": "device:123456789", // RustDesk ID of prod-db-01
      "expect": "deny"
    },
    {
      "src": "user:alex",
      "dst": "device:123456789",
      "expect": "allow"
    },
    {
      "src": "user:support_maria",
      "dst": "device:987654321", // RustDesk ID of ws-finance-05
      "expect": "allow",
      "role": "support-tier1"
    }
  ]
}
```

---

## 2. Policy Components

### 2.1 `roles` (Control Roles)

A map of named roles defining what actions an operator can perform inside an established RustDesk session.
Roles only restrict: see [Enforcement](#3-enforcement) for how each capability reaches the device.

| Permission Field | Type | Description |
|---|---|---|
| `allow_keyboard_mouse` | `boolean` | Send keyboard keystrokes and mouse events |
| `allow_clipboard` | `boolean` | Synchronize system clipboard |
| `allow_file_transfer` | `boolean` | Transfer files between local and remote machines |
| `allow_audio` | `boolean` | Receive remote audio stream |
| `allow_tcp_tunneling` | `boolean` | Establish arbitrary TCP tunnels through RustDesk |
| `allow_terminal` | `boolean` | Open remote command shell / terminal |
| `allow_restart` | `boolean` | Request remote machine reboot or reboot into safe mode |
| `note` | `string` | Optional descriptive note for administrators |

If an `allow` rule does not specify a `role`, the system default control role is used.

> [!NOTE]
> Roles are enforced by the server: file transfer, TCP tunnel and terminal connections a
> role forbids are refused, and its other limits are applied by devices running RustDesk
> 1.4.5 or newer (Windows, macOS, Linux). A role never re-enables what the device owner
> turned off locally. Details: [Enforcement](#3-enforcement).

A rule may name a role that exists in the panel but is not listed in `roles`; applying
the policy keeps such a role. Roles missing from the document are deleted only when no
rule references them, and a role referenced by a rule cannot be deleted from the panel
either (`409 role_in_use`).

### 2.2 `acls` (Access Rules)

An array of access rules. Rules are evaluated in ascending order of `priority` (lower numbers evaluate first). The first rule that matches both the subject (`src`) and target device (`dst`) determines the decision (`allow` or `deny`).

| Field | Type | Description |
|---|---|---|
| `name` | `string` | Descriptive rule name |
| `action` | `string` | `"allow"` or `"deny"` |
| `src` | `string[]` | List of subject selectors (who is connecting) |
| `dst` | `string[]` | List of target selectors (which device is being accessed) |
| `role` | `string` | Name of the role defined in `roles` (only valid when `action: "allow"`) |
| `priority` | `number` | Positive integer (e.g. `10`, `100`, `200`). Lower numbers have higher precedence |
| `note` | `string` | Optional rule comment |

#### Selector Taxonomy

| Selector | Meaning | Example |
|---|---|---|
| `*` | Matches any user or device | `*` |
| `user:<username>` | Matches an individual user account | `user:alex` |
| `group:<group_name>` | Matches any member of a user group | `group:devops` |
| `device:<rustdesk_id>` | Matches a device by its RustDesk ID (hostnames and aliases are not resolved) | `device:123456789` |
| `device_group:<group_name>` | Matches any device in a device group | `device_group:servers` |

> [!NOTE]
> Device ownership always takes precedence: if an operator owns the target device (or shares the same "shared" user group), connection is allowed under the default control role unless a rule denies it.

### 2.3 `tests` (Policy Assertions)

A suite of built-in tests that simulate connection scenarios and verify expected decisions.

Every time a policy is tested or saved, the backend evaluates all test assertions against the current inventory:
- `src`: Subject selector (`user:username`).
- `dst`: Target selector (`device:<rustdesk_id>`).
- `expect`: `"allow"` or `"deny"`.
- `role`: (Optional) Expected effective role name if connection is allowed.

If **any** test assertion fails, the policy update is **rejected atomically** with HTTP 400 (`validation_failed`), protecting against lockouts and permission regressions.

---

## 3. Enforcement

Rules and roles apply to every connection that goes through this server's hbbs (the
rendezvous server in the image), however they were configured (UI, API or this file).

### Before a connection starts

For every punch-hole and relay request, hbbs asks the panel whether the connection may
start (`POST /internal/hbbs/authorize`: loopback callers with a shared secret only; on by
default, `RDPANEL_HBBS_AUTHZ`, see [configuration](configuration.md#hbbshbbr)). The
controller is identified by the login token its RustDesk client, or the panel's web client,
sends with the request:

| situation | result |
|---|---|
| target device not known to the panel | allowed, no restrictions |
| controller is an active panel admin | allowed, no restrictions |
| no enabled rule | allowed under the default control role |
| enabled rules, controller not signed in (no token; invalid, expired or revoked token; disabled user) | denied: *Sign in to connect: access rules apply* |
| enabled rules, signed-in user | the rules decide (first match by priority, then owner access, otherwise denied). Denied: *Denied by access rule &lt;name&gt;* or *No access rule allows this connection*. Allowed: under the matching rule's role, else the default role |

A denied connection never reaches the device; the controller sees the reason.

### Under the effective role

- File transfer, port forwarding / RDP and terminal connections that the role forbids are
  refused before they start (*File transfer is not allowed by control role &lt;name&gt;*).
- The role's other limits travel with the connection to the device as control
  permissions. The device applies them from **RustDesk 1.4.5** on (Windows, macOS, Linux;
  [rustdesk/rustdesk#13974](https://github.com/rustdesk/rustdesk/pull/13974)). Older
  versions and Android devices ignore them and only get the allow/deny decision.
- Roles only restrict. For every capability the role does not allow the panel sends
  "disabled"; everything else is left to the device. What the device owner turned off in
  RustDesk's settings stays off, and no role turns it back on.

| role capability | permission sent to the device when not allowed |
|---|---|
| `allow_keyboard_mouse` | keyboard (keyboard and mouse input) |
| `allow_clipboard` | clipboard |
| `allow_file_transfer` | file transfer (file-transfer connections are also refused) |
| `allow_audio` | audio |
| `allow_tcp_tunneling` | tunnel (port-forward / RDP connections are also refused) |
| `allow_terminal` | terminal (terminal connections are also refused) |
| `allow_restart` | remote restart |

A role that allows everything (such as the seeded *Full Control*) sends no permissions at
all: the device's own settings apply unchanged.

### After the fact

When the controlled device reports an authorized connection (`/api/audit/conn`), the panel
makes the same decision again (the controller's user is the owner of the controller's
device, or the panel user of a web client session) and disconnects a connection it would
have denied, at the device's next heartbeat. This catches connections that skipped the
check above: older RustDesk versions and Android for role-forbidden connection types, and
hbbs without or failing authorization.

### Limits

- Direct IP connections do not go through hbbs; only the after-the-fact disconnect applies
  to them. Turn off direct IP access on the devices (for example with a client strategy)
  if that matters.
- If hbbs cannot get an answer (panel down, wrong secret), it lets the connection proceed
  without the panel's decision, unless `RDPANEL_HBBS_AUTHZ_FAIL_CLOSED=true` (the image passes
  `AUTHZ_FAIL_CLOSED=Y` to hbbs), which refuses such connections instead. Watch
  `rdpanel_hbbs_authz_total{result="error"}` and the `RustDeskHBBSAuthzErrors` alert
  ([monitoring](monitoring.md)).
- Decisions are made when a connection starts: changing a rule or role does not affect
  sessions that are already running.

### AI agents

An agent such as RdMCP connects to devices as a panel user of its own, so its limits are
that user's rules and roles:

- Create a user for the agent and rules for it (device groups, control roles: for example a
  role with terminal and file transfer but no keyboard and mouse).
- Give it a personal API token with access *Connect (agents)* (`connect`). With it the agent
  reads `GET /api/v1/admin/auth/me/access` (the devices it may connect to, the role and
  capabilities of each, decided as above) and mints short-lived client tokens with
  `POST /api/v1/admin/auth/client-token`, so it needs neither the password nor a second
  factor. Revoking the API token, or disabling the user, stops it: new connections are
  denied, and running sessions can be kicked from the device list.
- Set `RDPANEL_HBBS_AUTHZ_FAIL_CLOSED=true`. Otherwise, while the panel does not answer,
  hbbs lets the agent's connections through without the rules.

### Access windows

Rules say *where* an agent may connect. Access windows also say *when*: a service account in
window mode connects to a device only while an approval a person gave covers it.

- Turn it on per service account (Users → the account → **Access windows**,
  `PATCH /users/{id}` with `access_windows`) and for the panel (Settings → General →
  **Agent access windows**, `agents.access_windows_enforce`). Both are off by default; the
  panel setting applies at once, without a restart, and turning it off is the quick way back.
- **In window mode every connection of the agent needs an approval, reading included**:
  hbbs sees a connection, not what the agent will do with it.
- A window opens when the agent consumes an approval (`POST /approvals/{id}/consume`) and
  covers that approval's `targets`, any of them, for `window_seconds` (set in
  `POST /approvals`). Without it the window lasts **15 minutes by default**, and the agent
  may ask for up to 60 minutes; both are panel settings (Settings → General → **Default
  access window** and **Longest access window**, `agents.access_window_default_minutes` and
  `agents.access_window_max_minutes`, 1-1440 minutes). For reading without an action to approve,
  the agent asks for an approval with level `read` for the devices it wants to read.
- Windows only narrow: the rules and the control role decide first, and a window never
  allows what they deny.
- Without an open window, hbbs refuses the connection with exactly
  `No approved access window for this device` (agents match this text; it does not change).
  The same check runs after the fact (`/api/audit/conn`), so a connection that skipped hbbs
  is disconnected at the device's next heartbeat.
- The agent sees its state in `GET /auth/me` (`user.access_windows`,
  `access_windows_enforced`) and per device in `GET /auth/me/access` (`window_required`,
  `window_until`), and should ask for a new window before `window_until`.
- An admin ends a window early with **Close window** on the approval
  (`POST /approvals/{id}/close-window`).
- A window is checked when a connection starts: a session started inside the window keeps
  running after it ends.
- People are never affected: only active service accounts with `access_windows` on are
  checked (a service account is never an admin and never signs in interactively).

---

## 4. REST API Reference

All policy endpoints live under `/api/v1/admin/acls/policy` and require an authenticated admin session or personal API token with full access.

### 4.1 Get Current Policy

```http
GET /api/v1/admin/acls/policy
```

**Response (200 OK):**
```json
{
  "policy": "{\n  \"version\": 1,\n  \"roles\": { ... },\n  \"acls\": [ ... ],\n  \"tests\": [ ... ]\n}"
}
```

The export names every target the way the policy is read back (devices by RustDesk ID),
so applying an exported policy reproduces the same rules.

### 4.2 Dry-Run Validation & Test Simulation

Validates HuJSON syntax, ensures all referenced entities exist in the database, and executes all test assertions without saving changes.

```http
POST /api/v1/admin/acls/policy/test
Content-Type: application/json

{
  "policy": "{ ... hujson content ... }"
}
```

**Response (200 OK - Success):**
```json
{
  "valid": true,
  "tests_count": 3
}
```

**Response (200 OK - Test Failure):**
```json
{
  "valid": false,
  "tests_count": 3,
  "errors": [
    "test #1 failed: expected deny for user:contractor_john -> device:prod-db-01, but got allow"
  ]
}
```

### 4.3 Apply Policy (Atomic Update)

Parses, validates, executes all tests, and atomically replaces active connection ACLs and custom control roles in SQLite.

```http
PUT /api/v1/admin/acls/policy
Content-Type: application/json

{
  "policy": "{ ... hujson content ... }"
}
```

**Response (200 OK):**
```json
{
  "valid": true,
  "tests_count": 3
}
```

---

## 5. GitOps Workflow

You can store `policy.hujson` in a private Git repository and automate deployments using CI/CD.

### Example GitHub Actions Workflow

```yaml
name: Sync Access Policy
on:
  push:
    branches: [main]
    paths:
      - 'policies/policy.hujson'

jobs:
  deploy-policy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - name: Validate and Apply Policy
        env:
          RDPANEL_URL: ${{ secrets.RDPANEL_URL }}
          RDPANEL_TOKEN: ${{ secrets.RDPANEL_API_TOKEN }}
        run: |
          # Read policy file into JSON payload
          PAYLOAD=$(jq -Rs '{policy: .}' policies/policy.hujson)

          echo "Running pre-flight policy validation..."
          TEST_RES=$(curl -fsS -X POST "$RDPANEL_URL/api/v1/admin/acls/policy/test" \
            -H "Authorization: Bearer $RDPANEL_TOKEN" \
            -H "Content-Type: application/json" \
            -d "$PAYLOAD")

          echo "$TEST_RES" | jq .
          if [ "$(echo "$TEST_RES" | jq .valid)" != "true" ]; then
            echo "Policy validation failed!"
            exit 1
          fi

          echo "Applying policy..."
          curl -fsS -X PUT "$RDPANEL_URL/api/v1/admin/acls/policy" \
            -H "Authorization: Bearer $RDPANEL_TOKEN" \
            -H "Content-Type: application/json" \
            -d "$PAYLOAD"
```
