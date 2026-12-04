package adminapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bropines/rdpanel/internal/store"
	"github.com/bropines/rdpanel/internal/updatecheck"
)

// Settings that used to be env-only are panel settings with the env value as
// the default; saving one takes effect at once.
func TestRuntimeSettings(t *testing.T) {
	var applied []string
	failing := fakeUpdates{updatecheck.Result{CheckedAt: time.Now(), Err: "update check: GitHub answered 403 Forbidden"}}
	e := newB2Env(t, b2opts{updates: failing, applyLogLevel: func(l string) { applied = append(applied, l) }})
	admin, _ := e.as("root", store.RoleAdmin)
	user, _ := e.as("bob", store.RoleUser)

	code, m, _ := admin.do(http.MethodGet, "/settings", nil)
	want(t, "settings", code, 200, m)
	defaults := map[string]map[string]any{
		"api_docs":         {"mode": "auth"},
		"update_check":     {"enabled": true},
		"web_client":       {"enabled": true, "admin_only": false},
		"client_downloads": {"enabled": true, "version": ""},
		"webhook":          {"url": "", "has_secret": false},
		"monitoring":       {"metrics_per_device": false},
		"clients":          {"sysinfo_presets": true},
		"logging":          {"level": "info"},
	}
	for k, fields := range defaults {
		got, _ := m[k].(map[string]any)
		for f, v := range fields {
			if got[f] != v {
				t.Errorf("default %s.%s = %v, want %v", k, f, got[f], v)
			}
		}
	}

	for _, bad := range []map[string]any{
		{"api_docs": map[string]any{"mode": "everyone"}},
		{"client_downloads": map[string]any{"version": "latest"}},
		{"logging": map[string]any{"level": "trace"}},
		{"webhook": map[string]any{"url": "ftp://hooks.example.com"}},
		{"webhook": map[string]any{"url": "https://hooks.example.com", "secret": strings.Repeat("s", 257)}},
	} {
		if code, m, _ := admin.do(http.MethodPatch, "/settings", bad); code != http.StatusBadRequest {
			t.Errorf("PATCH %v: %d %v", bad, code, m)
		}
	}
	if code, _, _ := user.do(http.MethodPatch, "/settings", map[string]any{"update_check": map[string]any{"enabled": false}}); code != http.StatusForbidden {
		t.Fatalf("user PATCH: %d", code)
	}

	// The update check follows the setting.
	_, m, _ = admin.do(http.MethodGet, "/about", nil)
	if upd, _ := m["update"].(map[string]any); upd["status"] != "error" {
		t.Fatalf("update check on: %v", upd)
	}
	code, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{
		"update_check": map[string]any{"enabled": false},
		"logging":      map[string]any{"level": "debug"},
		"web_client":   map[string]any{"admin_only": true},
		"api_docs":     map[string]any{"mode": "off"},
	})
	want(t, "patch", code, 200, m)
	if m["update_check"].(map[string]any)["enabled"] != false || m["logging"].(map[string]any)["level"] != "debug" ||
		m["api_docs"].(map[string]any)["mode"] != "off" {
		t.Fatalf("patched: %v", m)
	}
	_, m, _ = admin.do(http.MethodGet, "/about", nil)
	if upd, _ := m["update"].(map[string]any); upd["status"] != "disabled" {
		t.Fatalf("update check off: %v", upd)
	}
	if len(applied) != 1 || applied[0] != "debug" {
		t.Fatalf("log level applied: %v", applied)
	}
	if got := e.deps.rt().APIDocs(e.ctx); got != "off" {
		t.Fatalf("api docs mode: %q", got)
	}

	// The web client is limited to admins.
	_, m, _ = user.do(http.MethodGet, "/webclient/config", nil)
	if m["enabled"] != false {
		t.Fatalf("user web client while admin-only: %v", m)
	}
	_, m, _ = admin.do(http.MethodGet, "/webclient/config", nil)
	if m["enabled"] != true {
		t.Fatalf("admin web client: %v", m)
	}

	// Client presets and per-device metrics are plain switches.
	code, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{
		"clients":    map[string]any{"sysinfo_presets": false},
		"monitoring": map[string]any{"metrics_per_device": true},
	})
	want(t, "patch switches", code, 200, m)
	if e.deps.rt().SysinfoPresets(e.ctx) || !e.deps.rt().MetricsPerDevice(e.ctx) {
		t.Fatal("sysinfo presets / per-device metrics not saved")
	}
}

// Installer downloads follow the setting.
func TestRuntimeSettingsClientDownloads(t *testing.T) {
	e := newB2Env(t, b2opts{clients: &fakeClients{}})
	admin, _ := e.as("root", store.RoleAdmin)
	user, _ := e.as("bob", store.RoleUser)
	if _, m, _ := user.do(http.MethodGet, "/clients", nil); m["enabled"] != true {
		t.Fatalf("downloads on: %v", m)
	}
	code, m, _ := admin.do(http.MethodPatch, "/settings", map[string]any{"client_downloads": map[string]any{"enabled": false, "version": "1.4.6"}})
	want(t, "patch", code, 200, m)
	if cd := m["client_downloads"].(map[string]any); cd["enabled"] != false || cd["version"] != "1.4.6" {
		t.Fatalf("client downloads: %v", cd)
	}
	if _, m, _ := user.do(http.MethodGet, "/clients", nil); m["enabled"] != false {
		t.Fatalf("downloads off: %v", m)
	}
}

// The webhook secret is write-only and sealed.
func TestRuntimeSettingsWebhookSecret(t *testing.T) {
	e := newB2Env(t, b2opts{})
	admin, _ := e.as("root", store.RoleAdmin)
	const secret = "s3cret-signing-key"

	code, m, _ := admin.do(http.MethodPatch, "/settings", map[string]any{"webhook": map[string]any{"url": "https://hooks.example.com/rd?x=1", "secret": secret}})
	want(t, "set webhook", code, 200, m)
	if wh := m["webhook"].(map[string]any); wh["url"] != "https://hooks.example.com/rd?x=1" || wh["has_secret"] != true {
		t.Fatalf("webhook: %v", wh)
	}
	assertNoSecret := func(what string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), secret) {
			t.Fatalf("%s leaks the secret: %s", what, b)
		}
	}
	assertNoSecret("PATCH response", m)
	_, m, _ = admin.do(http.MethodGet, "/settings", nil)
	assertNoSecret("GET /settings", m)
	raw, err := e.st.Settings.GetRaw(e.ctx, "webhook")
	if err != nil || strings.Contains(string(raw), secret) {
		t.Fatalf("stored webhook must be sealed: %s %v", raw, err)
	}
	if url, s := e.deps.rt().Webhook(e.ctx); url != "https://hooks.example.com/rd?x=1" || s != secret {
		t.Fatalf("runtime webhook: %q %q", url, s)
	}
	_, a, _ := admin.do(http.MethodGet, "/audit?action=settings.update", nil)
	assertNoSecret("audit", a)

	// Changing only the URL keeps the secret.
	_, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{"webhook": map[string]any{"url": "https://hooks.example.com/other"}})
	if m["webhook"].(map[string]any)["has_secret"] != true {
		t.Fatalf("secret dropped on URL change: %v", m["webhook"])
	}
	if _, s := e.deps.rt().Webhook(e.ctx); s != secret {
		t.Fatalf("secret after URL change: %q", s)
	}

	// null clears it; an empty URL turns the webhook off.
	_, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{"webhook": map[string]any{"url": "", "secret": nil}})
	if wh := m["webhook"].(map[string]any); wh["url"] != "" || wh["has_secret"] != false {
		t.Fatalf("cleared webhook: %v", wh)
	}
	if url, s := e.deps.rt().Webhook(e.ctx); url != "" || s != "" {
		t.Fatalf("runtime after clear: %q %q", url, s)
	}
}
