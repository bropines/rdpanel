// Package mcp is the Model Context Protocol server of RD Panel: it lets AI
// agents (Claude Code, Claude Desktop and other MCP clients) administer the
// panel through its admin API.
//
// The server never holds rights of its own. Every tool is one or a few admin
// API calls made with the caller's personal API token, so the panel's role
// checks (admin/user), token scope (read/write), rate limits and audit log
// apply unchanged. On top of that the operator picks a tier: read-only tools
// by default, write tools and dangerous tools (deletions, 2FA resets, hbbs
// console, policy changes) only when enabled explicitly. Tools that the
// tier, the token scope or the role cannot use are not registered at all.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tier selects which tools are exposed.
type Tier int

// Tiers, each including the previous one.
const (
	TierOff Tier = iota
	// TierRead exposes tools that only read (plus dry-run tests).
	TierRead
	// TierWrite adds tools that create or change data without destroying it.
	TierWrite
	// TierDangerous adds deletions, credential/2FA/session resets, kicks,
	// hbbs console commands and policy/settings changes.
	TierDangerous
)

func (t Tier) String() string {
	switch t {
	case TierRead:
		return "read"
	case TierWrite:
		return "write"
	case TierDangerous:
		return "dangerous"
	default:
		return "off"
	}
}

// ParseTier parses off|read|write|dangerous (case-insensitive).
func ParseTier(s string) (Tier, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "":
		return TierOff, nil
	case "read":
		return TierRead, nil
	case "write":
		return TierWrite, nil
	case "dangerous":
		return TierDangerous, nil
	}
	return TierOff, fmt.Errorf("MCP tier %q: must be off, read, write or dangerous", s)
}

// Principal is who the API token belongs to, from GET /auth/me.
type Principal struct {
	Username string
	Role     string // admin | user
	// Scope is the API token's access (read | write); empty when unknown
	// (then write tools are offered and the panel decides).
	Scope string
}

// IsAdmin reports the admin role.
func (p Principal) IsAdmin() bool { return p.Role == "admin" }

// Whoami asks the panel who the caller is. It fails with an *APIError on a
// bad, expired or revoked token.
func Whoami(ctx context.Context, c Caller) (Principal, error) {
	resp, err := c.Call(ctx, Request{Method: http.MethodGet, Path: "/auth/me"})
	if err != nil {
		return Principal{}, err
	}
	if err := asAPIError(resp); err != nil {
		return Principal{}, err
	}
	var me struct {
		User struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
		APITokenScope string `json:"api_token_scope"`
	}
	if err := json.Unmarshal(resp.Body, &me); err != nil {
		return Principal{}, fmt.Errorf("decoding /auth/me: %w", err)
	}
	if me.User.Username == "" {
		return Principal{}, errors.New("decoding /auth/me: no user")
	}
	return Principal{Username: me.User.Username, Role: me.User.Role, Scope: me.APITokenScope}, nil
}

// Options configure NewServer.
type Options struct {
	Tier    Tier
	Version string
}

const instructions = `RD Panel administration (self-hosted RustDesk server: hbbs/hbbr plus this panel).
Every tool calls the panel's admin API with the configured API token and acts with that user's role;
the panel enforces permissions and records changes in its admin audit log.
- Devices have an internal numeric device_id and a RustDesk ID (rustdesk_id, the number users type);
  find device_id with list_devices (q matches rustdesk_id, hostname, alias).
- Users, groups, address books, ACLs etc. are referenced by numeric ids from the list_* tools;
  lookup_users / lookup_user_groups resolve names to ids.
- Lists are paginated (page from 1, page_size up to 500) and return {items,total,...}.
- Times are RFC 3339 (e.g. 2026-11-01T00:00:00Z).
- Tools marked [WRITE] change data; tools marked [DANGEROUS] delete data, reset credentials or change
  server-wide behaviour and require confirm to repeat the target id. Ask the user before calling them.
- Secrets (passwords, tokens, keys) are never returned; such fields read "[redacted]".`

// NewServer builds an MCP server for one principal. Tools beyond opts.Tier,
// beyond the token scope or needing a role the principal lacks are left out.
func NewServer(c Caller, p Principal, opts Options) *sdk.Server {
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	s := sdk.NewServer(&sdk.Implementation{Name: "rdpanel", Title: "RD Panel", Version: version},
		&sdk.ServerOptions{Instructions: instructions})
	r := &registry{srv: s, c: c, p: p, tier: opts.Tier}
	for _, t := range catalog() {
		if r.allowed(t.spec) {
			t.register(r)
			r.names = append(r.names, t.spec.name)
		}
	}
	return s
}

// ToolNames lists the tools NewServer would register for p and tier (tests,
// startup logging).
func ToolNames(p Principal, tier Tier) []string {
	r := &registry{p: p, tier: tier}
	var out []string
	for _, t := range catalog() {
		if r.allowed(t.spec) {
			out = append(out, t.spec.name)
		}
	}
	return out
}

// toolSpec describes one tool.
type toolSpec struct {
	name  string
	title string
	desc  string
	tier  Tier
	// method is the HTTP method of the admin API call: anything but GET
	// needs a write-scope token.
	method string
	// admin: the endpoint requires the admin role.
	admin bool
	// idempotent: repeating the call has no further effect (writes only).
	idempotent bool
	// confirm names the argument that confirm must repeat (dangerous only),
	// e.g. "device_id"; documented in the description.
	confirm string
}

// toolEntry pairs a spec with its typed registration.
type toolEntry struct {
	spec     toolSpec
	register func(r *registry)
}

type registry struct {
	srv   *sdk.Server
	c     Caller
	p     Principal
	tier  Tier
	names []string
}

func (r *registry) allowed(s toolSpec) bool {
	if s.tier > r.tier {
		return false
	}
	if s.method != http.MethodGet && (r.p.Scope == "read" || r.p.Scope == "connect") {
		return false
	}
	if s.admin && !r.p.IsAdmin() {
		return false
	}
	return true
}

// description decorates a tool description with its tier and role.
func (s toolSpec) description() string {
	var b strings.Builder
	switch s.tier {
	case TierDangerous:
		b.WriteString("[DANGEROUS] ")
	case TierWrite:
		b.WriteString("[WRITE] ")
	}
	b.WriteString(s.desc)
	if s.admin {
		b.WriteString(" Admin role.")
	}
	if s.confirm != "" {
		fmt.Fprintf(&b, " Requires confirm = the exact %s; ask the user first.", s.confirm)
	}
	return b.String()
}

func (s toolSpec) annotations() *sdk.ToolAnnotations {
	readOnly := s.tier == TierRead
	destructive := s.tier == TierDangerous
	idem := s.idempotent || readOnly
	openWorld := false
	return &sdk.ToolAnnotations{
		Title:           s.title,
		ReadOnlyHint:    readOnly,
		DestructiveHint: &destructive,
		IdempotentHint:  idem,
		OpenWorldHint:   &openWorld,
	}
}

// def declares a tool whose input is In and which makes the admin API call
// returned by build. The result is the redacted JSON body.
func def[In any](s toolSpec, build func(in In) (Request, error)) toolEntry {
	if s.method == "" {
		s.method = http.MethodGet
	}
	if s.tier == TierOff {
		s.tier = TierRead
	}
	return toolEntry{spec: s, register: func(r *registry) {
		tool := &sdk.Tool{Name: s.name, Title: s.title, Description: s.description(), Annotations: s.annotations()}
		sdk.AddTool(r.srv, tool, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
			req, err := build(in)
			if err != nil {
				return nil, nil, err
			}
			if req.Method == "" {
				req.Method = s.method
			}
			text, err := r.do(ctx, req)
			if err != nil {
				return nil, nil, err
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}, nil, nil
		})
	}}
}

// do runs one admin API call and returns the redacted body as text.
func (r *registry) do(ctx context.Context, req Request) (string, error) {
	resp, err := r.c.Call(ctx, req)
	if err != nil {
		return "", err
	}
	if err := asAPIError(resp); err != nil {
		return "", err
	}
	if len(resp.Body) == 0 || resp.Status == http.StatusNoContent {
		return fmt.Sprintf(`{"ok":true,"status":%d}`, resp.Status), nil
	}
	if !isJSON(resp.ContentType) {
		return "", fmt.Errorf("admin API answered %q, not JSON; this tool only returns JSON", resp.ContentType)
	}
	return string(RedactJSON(resp.Body)), nil
}

// confirmed checks a dangerous tool's confirm argument against the target.
func confirmed(got string, field string, want any) error {
	if strings.TrimSpace(got) == fmt.Sprint(want) {
		return nil
	}
	return fmt.Errorf("refused: confirm must repeat %s exactly (%q); confirm with the user before retrying", field, fmt.Sprint(want))
}
