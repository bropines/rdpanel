package adminapi

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/bropines/rdpanel/internal/crypto"
	"github.com/bropines/rdpanel/internal/store"
)

func TestClientToken(t *testing.T) {
	e := newTEnv(t)
	ctx := context.Background()
	c, agent := e.loggedIn("rdmcp-agent", store.RoleUser)
	tok, id := c.mint("rdmcp", "connect", nil)

	// connect is read-only apart from client tokens.
	if code, _ := e.bearer(http.MethodGet, "/auth/me/access", tok, nil); code != http.StatusOK {
		t.Fatalf("connect GET: %d", code)
	}
	if code, m := e.bearer(http.MethodPatch, "/auth/me", tok, map[string]any{"display_name": "x"}); code != http.StatusForbidden ||
		errCode(m) != "insufficient_scope" {
		t.Fatalf("connect write: %d %v", code, m)
	}
	if code, m := e.bearer(http.MethodGet, "/auth/me", tok, nil); code != http.StatusOK || m["api_token_scope"] != "connect" {
		t.Fatalf("me: %d %v", code, m)
	}

	code, m := e.bearer(http.MethodPost, "/auth/client-token", tok, nil)
	if code != http.StatusCreated || m["token_type"] != "Bearer" || m["username"] != "rdmcp-agent" {
		t.Fatalf("client token: %d %v", code, m)
	}
	raw := m["access_token"].(string)
	exp, err := time.Parse(time.RFC3339, m["expires_at"].(string))
	if err != nil || !exp.Equal(e.clk.now().Add(time.Hour).Truncate(time.Second)) {
		t.Fatalf("expires_at %v %v", m["expires_at"], err)
	}
	claims, err := e.deps.JWT.Verify(raw)
	if err != nil || int64(claims.UserID) != agent.ID {
		t.Fatalf("jwt: %+v %v", claims, err)
	}
	row, err := e.st.AuthTokens.GetActive(ctx, store.TokenClient, crypto.HashToken(raw))
	if err != nil || row.APITokenID == nil || *row.APITokenID != id || row.ClientPlatform != "api-token" {
		t.Fatalf("auth token row: %+v %v", row, err)
	}

	// A shorter lifetime; out-of-range values are refused.
	code, m = e.bearer(http.MethodPost, "/auth/client-token", tok, map[string]any{"expires_in": 120})
	if code != http.StatusCreated || m["expires_at"] != e.clk.now().Add(2*time.Minute).UTC().Format(time.RFC3339) {
		t.Fatalf("expires_in: %d %v", code, m)
	}
	raw2 := m["access_token"].(string)
	for _, v := range []int{59, 3601} {
		if code, m := e.bearer(http.MethodPost, "/auth/client-token", tok, map[string]any{"expires_in": v}); code != http.StatusBadRequest {
			t.Fatalf("expires_in %d: %d %v", v, code, m)
		}
	}

	// read tokens and cookie sessions cannot mint; write tokens can.
	ro, _ := c.mint("ro", "read", nil)
	if code, m := e.bearer(http.MethodPost, "/auth/client-token", ro, nil); code != http.StatusForbidden || errCode(m) != "insufficient_scope" {
		t.Fatalf("read: %d %v", code, m)
	}
	if code, m, _ := c.do(http.MethodPost, "/auth/client-token", nil); code != http.StatusForbidden {
		t.Fatalf("cookie: %d %v", code, m)
	}
	rw, _ := c.mint("rw", "write", nil)
	if code, m := e.bearer(http.MethodPost, "/auth/client-token", rw, nil); code != http.StatusCreated {
		t.Fatalf("write: %d %v", code, m)
	}

	// Audited.
	entries, err := e.st.AdminAudit.List(ctx, store.AuditFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range entries {
		if a.Action == "api_token.client_token" && a.TargetID == fmt.Sprint(id) {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("audit entries %d", n)
	}

	// Revoking the API token revokes its client tokens (hbbs asks Inactive).
	if code, m, _ := c.do(http.MethodDelete, fmt.Sprintf("/me/api-tokens/%d", id), nil); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %v", code, m)
	}
	for _, r := range []string{raw, raw2} {
		if inactive, err := e.st.AuthTokens.Inactive(ctx, store.TokenClient, crypto.HashToken(r)); err != nil || !inactive {
			t.Fatalf("client token still active after revoke: %v %v", inactive, err)
		}
	}

	// Never past the API token's own expiry.
	one := 1
	short, _ := c.mint("short", "connect", &one)
	e.clk.advance(24*time.Hour - 10*time.Minute)
	code, m = e.bearer(http.MethodPost, "/auth/client-token", short, nil)
	if code != http.StatusCreated {
		t.Fatalf("short: %d %v", code, m)
	}
	if got, _ := time.Parse(time.RFC3339, m["expires_at"].(string)); got.After(e.clk.now().Add(10 * time.Minute)) {
		t.Fatalf("outlives the API token: %v", m["expires_at"])
	}
}
