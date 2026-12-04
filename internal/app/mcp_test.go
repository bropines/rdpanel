package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bropines/rdpanel/internal/adminapi"
	"github.com/bropines/rdpanel/internal/auth"
	"github.com/bropines/rdpanel/internal/mcp"
	"github.com/bropines/rdpanel/internal/store"
)

// mcpFixture is a running panel (SQLite, no hbbs) with an admin, a plain
// user and API tokens for them.
type mcpFixture struct {
	a                        *App
	srv                      *httptest.Server
	adminRW, adminRO, userRW string
	device                   *store.Device
}

func newMCPFixture(t *testing.T, extra map[string]string) *mcpFixture {
	t.Helper()
	env := map[string]string{"RDPANEL_HBBS_ENABLED": "false"}
	for k, v := range extra {
		env[k] = v
	}
	a := newTestApp(t, env)
	ctx := context.Background()
	mkUser := func(name string, role store.Role) *store.User {
		u := &store.User{Username: name, Role: role, Status: store.UserActive}
		if err := a.Store.Users.Create(ctx, u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	mkToken := func(u *store.User, scope store.APITokenScope) string {
		tok, err := auth.NewAPIToken()
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Store.APITokens.Create(ctx, &store.APIToken{UserID: u.ID, Name: "mcp", Prefix: tok.Plain[:10],
			TokenSHA256: tok.Hash, Scope: scope}); err != nil {
			t.Fatal(err)
		}
		return tok.Plain
	}
	root, alice := mkUser("root", store.RoleAdmin), mkUser("alice", store.RoleUser)
	f := &mcpFixture{a: a, adminRW: mkToken(root, store.APITokenWrite), adminRO: mkToken(root, store.APITokenRead),
		userRW: mkToken(alice, store.APITokenWrite)}
	f.device = &store.Device{RustdeskID: "123456789", UUID: "dXVpZA==", Hostname: "kiosk-1"}
	if err := a.Store.Devices.Create(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewServer(a.Handler())
	t.Cleanup(f.srv.Close)
	return f
}

// api performs a direct admin API call (setup and cross-checks).
func (f *mcpFixture) api(t *testing.T, token, method, path string, body any) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, f.srv.URL+"/api/v1/admin"+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// stdioSession wires the stdio-mode server (HTTPCaller against the running
// panel, as `rdpanel mcp` does) to a client over in-memory transports.
// p overrides the principal from /auth/me when non-nil.
func (f *mcpFixture) stdioSession(t *testing.T, token string, tier mcp.Tier, p *mcp.Principal) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	c, err := mcp.NewHTTPCaller(f.srv.URL, token, "test")
	if err != nil {
		t.Fatal(err)
	}
	who, err := mcp.Whoami(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if p != nil {
		who = *p
	}
	st, ct := sdk.NewInMemoryTransports()
	ss, err := mcp.NewServer(c, who, mcp.Options{Tier: tier, Version: "test"}).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolNames(t *testing.T, cs *sdk.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range res.Tools {
		out = append(out, tl.Name)
	}
	return out
}

func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func TestMCPWhoamiScope(t *testing.T) {
	f := newMCPFixture(t, nil)
	ctx := context.Background()
	for tok, want := range map[string]mcp.Principal{
		f.adminRW: {Username: "root", Role: "admin", Scope: "write"},
		f.adminRO: {Username: "root", Role: "admin", Scope: "read"},
		f.userRW:  {Username: "alice", Role: "user", Scope: "write"},
	} {
		c, _ := mcp.NewHTTPCaller(f.srv.URL, tok, "test")
		if got, err := mcp.Whoami(ctx, c); err != nil || got != want {
			t.Errorf("whoami: %+v %v, want %+v", got, err, want)
		}
	}
	bad, _ := auth.NewAPIToken()
	c, _ := mcp.NewHTTPCaller(f.srv.URL, bad.Plain, "test")
	var apiErr *mcp.APIError
	if _, err := mcp.Whoami(ctx, c); !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("unknown token: %v", err)
	}
}

func TestMCPStdioReadTools(t *testing.T) {
	f := newMCPFixture(t, nil)
	cs := f.stdioSession(t, f.adminRO, mcp.TierDangerous, nil)

	// Handshake result.
	init := cs.InitializeResult()
	if init.ServerInfo.Name != "rdpanel" || !strings.Contains(init.Instructions, "RD Panel") {
		t.Fatalf("initialize: %+v", init.ServerInfo)
	}
	// A read-only token gets no tool that needs a write call, even at the
	// dangerous tier.
	names := toolNames(t, cs)
	if !slices.Contains(names, "list_devices") || slices.Contains(names, "update_device") || slices.Contains(names, "delete_device") {
		t.Fatalf("tools for a read-only token: %v", names)
	}

	text, isErr := call(t, cs, "list_devices", map[string]any{"q": "kiosk"})
	if isErr || !strings.Contains(text, `"rustdesk_id":"123456789"`) {
		t.Fatalf("list_devices: %s", text)
	}
	if text, isErr = call(t, cs, "get_device", map[string]any{"device_id": f.device.ID}); isErr || !strings.Contains(text, "kiosk-1") {
		t.Fatalf("get_device: %s", text)
	}
	if text, isErr = call(t, cs, "whoami", nil); isErr || !strings.Contains(text, `"api_token_scope":"read"`) {
		t.Fatalf("whoami: %s", text)
	}
	for _, name := range []string{"dashboard", "list_users", "audit_admin", "audit_connections", "list_acls", "get_panel_settings"} {
		if text, isErr = call(t, cs, name, nil); isErr {
			t.Errorf("%s: %s", name, text)
		}
	}
	if text, isErr = call(t, cs, "api_get", map[string]any{"path": "/devices/facets"}); isErr {
		t.Errorf("api_get: %s", text)
	}
	if text, isErr = call(t, cs, "api_get", map[string]any{"path": "/webclient/credentials/123456789"}); !isErr {
		t.Errorf("api_get secrets endpoint allowed: %s", text)
	}
}

func TestMCPStdioWriteAndDangerous(t *testing.T) {
	f := newMCPFixture(t, nil)

	// Write tier: no dangerous tools.
	cs := f.stdioSession(t, f.adminRW, mcp.TierWrite, nil)
	if names := toolNames(t, cs); !slices.Contains(names, "create_user_group") || slices.Contains(names, "delete_user_group") {
		t.Fatalf("write tier tools: %v", names)
	}
	text, isErr := call(t, cs, "create_user_group", map[string]any{"name": "ops", "note": "from MCP"})
	if isErr || !strings.Contains(text, `"name":"ops"`) {
		t.Fatalf("create_user_group: %s", text)
	}
	if text, isErr = call(t, cs, "update_device", map[string]any{"device_id": f.device.ID, "alias": "Front desk"}); isErr {
		t.Fatalf("update_device: %s", text)
	}
	if code, body := f.api(t, f.adminRW, http.MethodGet, "/devices/"+itoa(f.device.ID), nil); code != 200 || !strings.Contains(body, "Front desk") {
		t.Fatalf("device after update: %d %s", code, body)
	}
	if text, isErr = call(t, cs, "create_user", map[string]any{"username": "bob"}); isErr || !strings.Contains(text, `"role":"user"`) {
		t.Fatalf("create_user: %s", text)
	}
	// The change is audited as an API-token action.
	if code, body := f.api(t, f.adminRW, http.MethodGet, "/audit/admin?page_size=50", nil); code != 200 || !strings.Contains(body, "via_api_token") {
		t.Fatalf("audit: %d %s", code, body)
	}

	// Dangerous tier: confirm guard, then the deletion goes through.
	cs = f.stdioSession(t, f.adminRW, mcp.TierDangerous, nil)
	if text, isErr = call(t, cs, "delete_device", map[string]any{"device_id": f.device.ID, "confirm": "nope"}); !isErr {
		t.Fatalf("delete without confirm: %s", text)
	}
	if code, _ := f.api(t, f.adminRW, http.MethodGet, "/devices/"+itoa(f.device.ID), nil); code != 200 {
		t.Fatalf("device gone after a refused delete: %d", code)
	}
	if text, isErr = call(t, cs, "delete_device", map[string]any{"device_id": f.device.ID, "confirm": itoa(f.device.ID)}); isErr {
		t.Fatalf("delete_device: %s", text)
	}
	if code, _ := f.api(t, f.adminRW, http.MethodGet, "/devices/"+itoa(f.device.ID), nil); code != http.StatusNotFound {
		t.Fatalf("device after delete: %d", code)
	}
}

// TestMCPPanelEnforcesRights: even if the MCP layer offered a tool it should
// not (forged principal), the panel refuses the call with the token's real
// rights.
func TestMCPPanelEnforcesRights(t *testing.T) {
	f := newMCPFixture(t, nil)

	// Read-only token pretending to have write scope.
	cs := f.stdioSession(t, f.adminRO, mcp.TierWrite, &mcp.Principal{Username: "root", Role: "admin", Scope: "write"})
	text, isErr := call(t, cs, "create_user_group", map[string]any{"name": "nope"})
	if !isErr || !strings.Contains(text, "403 insufficient_scope") {
		t.Fatalf("read-only token write: %v %s", isErr, text)
	}

	// User-role token pretending to be an admin.
	cs = f.stdioSession(t, f.userRW, mcp.TierDangerous, &mcp.Principal{Username: "alice", Role: "admin", Scope: "write"})
	for name, args := range map[string]map[string]any{
		"list_users":      nil,
		"server_health":   nil,
		"delete_device":   {"device_id": f.device.ID, "confirm": itoa(f.device.ID)},
		"set_user_access": {"user_id": 2, "role": "admin", "confirm": "2"},
	} {
		if text, isErr = call(t, cs, name, args); !isErr || !strings.Contains(text, "403") {
			t.Errorf("user role %s: %v %s", name, isErr, text)
		}
	}
	if code, _ := f.api(t, f.adminRW, http.MethodGet, "/devices/"+itoa(f.device.ID), nil); code != 200 {
		t.Fatalf("device deleted by a user token: %d", code)
	}
	// With its real principal the user token sees no admin tools at all.
	cs = f.stdioSession(t, f.userRW, mcp.TierDangerous, nil)
	if names := toolNames(t, cs); slices.Contains(names, "list_users") || slices.Contains(names, "delete_device") || !slices.Contains(names, "list_devices") {
		t.Fatalf("user tools: %v", names)
	}
}

func TestMCPNoSecretsInOutput(t *testing.T) {
	f := newMCPFixture(t, nil)
	const secret = "Sup3r-Secret-SMTP-pass"
	if code, body := f.api(t, f.adminRW, http.MethodPut, "/settings/email", map[string]any{
		"host": "smtp.example.test", "port": 587, "username": "mailer", "password": secret, "from": "panel@example.test",
	}); code != 200 {
		t.Fatalf("email settings: %d %s", code, body)
	}
	cs := f.stdioSession(t, f.adminRW, mcp.TierDangerous, nil)
	for name, args := range map[string]map[string]any{
		"get_email_settings":   nil,
		"api_get":              {"path": "/settings/email"},
		"list_user_api_tokens": {"user_id": 1},
		"whoami":               nil,
	} {
		text, isErr := call(t, cs, name, args)
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		for _, leak := range []string{secret, f.adminRW, f.adminRO, f.userRW} {
			if strings.Contains(text, leak) {
				t.Errorf("%s leaked a secret: %s", name, text)
			}
		}
	}
}

// bearer adds an Authorization header to every request.
type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.base.RoundTrip(r)
}

func httpSession(t *testing.T, f *mcpFixture, token string) (*sdk.ClientSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tr := &sdk.StreamableClientTransport{Endpoint: f.srv.URL + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: bearer{token: token, base: http.DefaultTransport}}, MaxRetries: -1}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, tr, nil)
	if err == nil {
		t.Cleanup(func() { _ = cs.Close() })
	}
	return cs, err
}

func TestMCPHTTPEndpoint(t *testing.T) {
	f := newMCPFixture(t, map[string]string{"RDPANEL_MCP": "write"})

	cs, err := httpSession(t, f, f.adminRW)
	if err != nil {
		t.Fatal(err)
	}
	names := toolNames(t, cs)
	if !slices.Contains(names, "create_user_group") || slices.Contains(names, "delete_user_group") {
		t.Fatalf("tools at RDPANEL_MCP=write: %v", names)
	}
	if text, isErr := call(t, cs, "list_devices", nil); isErr || !strings.Contains(text, "123456789") {
		t.Fatalf("list_devices: %s", text)
	}
	if text, isErr := call(t, cs, "create_user_group", map[string]any{"name": "http-ops"}); isErr {
		t.Fatalf("create_user_group: %s", text)
	}

	// The same endpoint gives a read-only token read tools only, and a
	// user-role token no admin tools.
	cs, err = httpSession(t, f, f.adminRO)
	if err != nil {
		t.Fatal(err)
	}
	if names = toolNames(t, cs); slices.Contains(names, "create_user_group") || !slices.Contains(names, "list_users") {
		t.Fatalf("read-only token tools: %v", names)
	}
	cs, err = httpSession(t, f, f.userRW)
	if err != nil {
		t.Fatal(err)
	}
	if names = toolNames(t, cs); slices.Contains(names, "list_users") || !slices.Contains(names, "update_device") {
		t.Fatalf("user token tools: %v", names)
	}

	// No token, an unknown token and a panel session cookie are refused
	// before the MCP handshake.
	if _, err = httpSession(t, f, ""); err == nil {
		t.Fatal("handshake without a token succeeded")
	}
	bad, _ := auth.NewAPIToken()
	if _, err = httpSession(t, f, bad.Plain); err == nil {
		t.Fatal("handshake with an unknown token succeeded")
	}
	rec := do(t, f.a.Handler(), http.MethodPost, "/api/v1/mcp", "127.0.0.1:1", nil)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("anonymous POST: %d %v", rec.Code, rec.Header())
	}
}

func TestMCPHTTPEndpointOffByDefault(t *testing.T) {
	f := newMCPFixture(t, nil)
	rec := do(t, f.a.Handler(), http.MethodPost, "/api/v1/mcp", "127.0.0.1:1", map[string]string{"Authorization": "Bearer " + f.adminRW})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("RDPANEL_MCP unset: %d %s", rec.Code, rec.Body.String())
	}
}

// TestMCPCommandStdio drives `rdpanel mcp` itself over its stdin/stdout.
func TestMCPCommandStdio(t *testing.T) {
	f := newMCPFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr bytes.Buffer
	env := map[string]string{"RDPANEL_URL": f.srv.URL, "RDPANEL_TOKEN": f.adminRW}
	done := make(chan int, 1)
	go func() {
		done <- Main(ctx, []string{"mcp", "--allow-write"}, func(k string) (string, bool) { v, ok := env[k]; return v, ok },
			Stdio{In: inR, Out: outW, Err: &stderr})
		_ = outW.Close()
	}()

	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).
		Connect(ctx, &sdk.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatalf("connect: %v (stderr: %s)", err, stderr.String())
	}
	names := toolNames(t, cs)
	if !slices.Contains(names, "update_device") || slices.Contains(names, "delete_device") {
		t.Fatalf("tools: %v", names)
	}
	if text, isErr := call(t, cs, "about", nil); isErr {
		t.Fatalf("about: %s", text)
	}
	_ = cs.Close()
	_ = inW.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr.String())
		}
	case <-ctx.Done():
		t.Fatal("rdpanel mcp did not exit after stdin closed")
	}
	if s := stderr.String(); !strings.Contains(s, "as root (role admin, token write), tier write") || strings.Contains(s, f.adminRW) {
		t.Fatalf("stderr: %s", s)
	}

	// Missing token or URL: usage error, exit 2.
	if code := Main(ctx, []string{"mcp"}, func(k string) (string, bool) {
		if k == "RDPANEL_URL" {
			return f.srv.URL, true
		}
		return "", false
	}, Stdio{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}); code != 2 {
		t.Fatalf("no token: exit %d", code)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// TestMCPHTTPEndpointPanelSetting: the panel setting overrides RDPANEL_MCP
// and takes effect without a restart.
func TestMCPHTTPEndpointPanelSetting(t *testing.T) {
	f := newMCPFixture(t, map[string]string{"RDPANEL_MCP": "write"})
	ctx := context.Background()
	set := func(mode string) {
		t.Helper()
		if err := f.a.Store.Settings.Set(ctx, adminapi.SettingMCPMode, mode, nil); err != nil {
			t.Fatal(err)
		}
	}
	set("off")
	rec := do(t, f.a.Handler(), http.MethodPost, "/api/v1/mcp", "127.0.0.1:1", map[string]string{"Authorization": "Bearer " + f.adminRW})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("setting off over RDPANEL_MCP=write: %d %s", rec.Code, rec.Body.String())
	}
	set("read")
	cs, err := httpSession(t, f, f.adminRW)
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(t, cs); slices.Contains(names, "create_user_group") || !slices.Contains(names, "list_users") {
		t.Fatalf("tools at setting read: %v", names)
	}
}
