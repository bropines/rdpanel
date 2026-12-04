package adminapi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/bropines/rdpanel/internal/store"
)

// createService creates a service account through the admin API.
func createService(t *testing.T, c *client, name string) int64 {
	t.Helper()
	code, m, _ := c.do(http.MethodPost, "/users", map[string]any{"username": name, "role": "user", "is_service": true})
	if code != http.StatusCreated || m["is_service"] != true || m["has_password"] != false {
		t.Fatalf("create service account: %d %v", code, m)
	}
	return int64(m["id"].(float64))
}

// A service account never becomes an admin and never gets a password.
func TestServiceAccountInvariants(t *testing.T) {
	e := newTEnv(t)
	admin, _ := e.loggedIn("root", store.RoleAdmin)
	ctx := context.Background()

	for _, bad := range []map[string]any{
		{"username": "agent-a", "role": "admin", "is_service": true},
		{"username": "agent-b", "role": "user", "is_service": true, "password": "correct horse battery"},
		{"username": "agent-c", "role": "user", "is_service": true, "totp_required": true},
	} {
		if code, m, _ := admin.do(http.MethodPost, "/users", bad); code != http.StatusBadRequest {
			t.Errorf("create %v: %d %v", bad, code, m)
		}
	}
	id := createService(t, admin, "agent")

	if code, m, _ := admin.do(http.MethodPatch, "/users/"+idStr(id), map[string]any{"role": "admin"}); code != http.StatusConflict || errCode(m) != "service_account" {
		t.Fatalf("promote to admin: %d %v", code, m)
	}
	if code, m, _ := admin.do(http.MethodPatch, "/users/"+idStr(id), map[string]any{"is_service": false}); code != http.StatusBadRequest {
		t.Fatalf("is_service is create-only: %d %v", code, m)
	}
	if code, m, _ := admin.do(http.MethodPost, "/users/"+idStr(id)+"/password", map[string]any{"password": "correct horse battery"}); code != http.StatusConflict || errCode(m) != "service_account" {
		t.Fatalf("set password: %d %v", code, m)
	}

	// The store refuses on its own too.
	u, err := e.st.Users.GetByID(ctx, id)
	if err != nil || !u.IsService || u.IsAdmin() || u.HasPassword() || u.CanSignIn() {
		t.Fatalf("stored service account: %+v %v", u, err)
	}
	if err := e.st.Users.SetPassword(ctx, id, "x", "argon2id"); !errors.Is(err, store.ErrServiceAccount) {
		t.Fatalf("store SetPassword: %v", err)
	}
	u.Role = store.RoleAdmin
	if err := e.st.Users.Update(ctx, u); !errors.Is(err, store.ErrServiceAccount) {
		t.Fatalf("store Update to admin: %v", err)
	}
	if err := e.st.Users.Create(ctx, &store.User{Username: "agent-x", Role: store.RoleAdmin, IsService: true}); !errors.Is(err, store.ErrServiceAccount) {
		t.Fatalf("store Create admin service account: %v", err)
	}
	if u, _ := e.st.Users.GetByID(ctx, id); u.IsAdmin() || u.HasPassword() {
		t.Fatalf("service account changed: %+v", u)
	}
}

// Even with a password hash written behind the panel's back, a service
// account cannot sign in.
func TestServiceAccountCannotSignIn(t *testing.T) {
	e := newTEnv(t)
	admin, _ := e.loggedIn("root", store.RoleAdmin)
	id := createService(t, admin, "agent")
	human := e.user("human", "correct horse", store.RoleUser)
	if _, err := e.st.Querier().ExecContext(context.Background(), `UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE id = ?),
		password_algo = (SELECT password_algo FROM users WHERE id = ?) WHERE id = ?`, human.ID, human.ID, id); err != nil {
		t.Fatal(err)
	}
	if code, m := e.client().login("agent", "correct horse"); code == http.StatusOK {
		t.Fatalf("service account signed in: %d %v", code, m)
	}
	if code, _ := e.client().login("human", "correct horse"); code != http.StatusOK {
		t.Fatalf("the same password works for a person: %d", code)
	}
}

// Admins issue tokens for service accounts; the tokens work, an admin's API
// token issues only read or connect tokens, and people are not impersonated.
func TestServiceAccountTokens(t *testing.T) {
	e := newTEnv(t)
	admin, _ := e.loggedIn("root", store.RoleAdmin)
	id := createService(t, admin, "agent")
	_, bob := e.loggedIn("bob", store.RoleUser)
	path := "/users/" + idStr(id) + "/api-tokens"

	code, m, _ := admin.do(http.MethodPost, path, map[string]any{"name": "rdmcp", "scope": "connect", "expires_in_days": 30})
	if code != http.StatusCreated {
		t.Fatalf("issue: %d %v", code, m)
	}
	tok, _ := m["token"].(string)
	if code, me := e.bearer(http.MethodGet, "/auth/me", tok, nil); code != 200 || me["user"].(map[string]any)["username"] != "agent" {
		t.Fatalf("service token: %d %v", code, me)
	}
	if code, ct := e.bearer(http.MethodPost, "/auth/client-token", tok, nil); code != http.StatusCreated || ct["access_token"] == nil {
		t.Fatalf("client token for the agent: %d %v", code, ct)
	}
	if code, _ := e.bearer(http.MethodPost, "/user-groups", tok, map[string]any{"name": "x"}); code != http.StatusForbidden {
		t.Fatalf("connect token wrote: %d", code)
	}

	// Never for a person.
	if code, m, _ := admin.do(http.MethodPost, "/users/"+idStr(bob.ID)+"/api-tokens", map[string]any{"name": "x", "scope": "read"}); code != http.StatusConflict || errCode(m) != "not_service_account" {
		t.Fatalf("token for a person: %d %v", code, m)
	}
	// Not by a non-admin.
	bobC := e.client()
	bobC.login("bob", "correct horse")
	if code, _, _ := bobC.do(http.MethodPost, path, map[string]any{"name": "x", "scope": "read"}); code != http.StatusForbidden {
		t.Fatalf("non-admin issued a token: %d", code)
	}

	// From an admin's write token: read or connect only.
	wtok, _ := admin.mint("provisioning", "write", nil)
	if code, m := e.bearer(http.MethodPost, path, wtok, map[string]any{"name": "x", "scope": "write"}); code != http.StatusBadRequest {
		t.Fatalf("API token issued a write token: %d %v", code, m)
	}
	if code, m := e.bearer(http.MethodPost, path, wtok, map[string]any{"name": "agent-2", "scope": "connect"}); code != http.StatusCreated {
		t.Fatalf("API token issued a connect token: %d %v", code, m)
	}
	// A read token cannot issue at all.
	rtok, _ := admin.mint("ro", "read", nil)
	if code, _ := e.bearer(http.MethodPost, path, rtok, map[string]any{"name": "x", "scope": "read"}); code != http.StatusForbidden {
		t.Fatalf("read token issued: %d", code)
	}

	// Disabling the account stops its tokens.
	if code, m, _ := admin.do(http.MethodPatch, "/users/"+idStr(id), map[string]any{"status": "disabled"}); code != 200 {
		t.Fatalf("disable: %d %v", code, m)
	}
	if code, _ := e.bearer(http.MethodGet, "/auth/me", tok, nil); code != http.StatusUnauthorized {
		t.Fatalf("disabled service token: %d", code)
	}
}
