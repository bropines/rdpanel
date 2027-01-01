package config

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) LookupFunc {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":21114" {
		t.Errorf("listen = %q", cfg.Listen)
	}
	if cfg.DBPath != filepath.Join("/data", "panel.db") {
		t.Errorf("db path = %q", cfg.DBPath)
	}
	if cfg.Auth.TokenLifetime != 4380*time.Hour || cfg.Auth.JWTLifetime != 4380*time.Hour {
		t.Errorf("lifetimes = %v / %v", cfg.Auth.TokenLifetime, cfg.Auth.JWTLifetime)
	}
	if got := cfg.HBBS.AdminAddr(); got != "127.0.0.1:21115" {
		t.Errorf("hbbs admin = %q", got)
	}
	if got := cfg.HBBS.RelayAdminAddr(); got != "127.0.0.1:21117" {
		t.Errorf("hbbr admin = %q", got)
	}
	if n := len(cfg.HTTP.TrustedProxyPrefixes()); n != 2 {
		t.Errorf("trusted proxies = %d", n)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rdpanel.yaml")
	yaml := "listen: 127.0.0.1:9000\npublic_url: https://example.test/\ndata_dir: " + dir + "\n" +
		"auth:\n  token_lifetime: 24h\nlog:\n  level: debug\n"
	if err := os.WriteFile(file, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(env(map[string]string{
		"RDPANEL_CONFIG":          file,
		"RDPANEL_LISTEN":          "127.0.0.1:31114",
		"RDPANEL_TRUSTED_PROXIES": "10.0.0.0/8, 192.168.1.1",
		"RDPANEL_REAL_IP_HEADER":  "cf-connecting-ip",
		"RUSTDESK_API_JWT_KEY":    "  not-trimmed-inside  ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:31114" {
		t.Errorf("env must override file: %q", cfg.Listen)
	}
	if cfg.PublicURL != "https://example.test" || !cfg.HTTPS() {
		t.Errorf("public url = %q", cfg.PublicURL)
	}
	if cfg.Auth.TokenLifetime != 24*time.Hour || cfg.Auth.JWTLifetime != 24*time.Hour {
		t.Errorf("token lifetime = %v", cfg.Auth.TokenLifetime)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("level = %q", cfg.Log.Level)
	}
	if cfg.HTTP.RealIPHeader != "Cf-Connecting-Ip" {
		t.Errorf("header = %q", cfg.HTTP.RealIPHeader)
	}
	p := cfg.HTTP.TrustedProxyPrefixes()
	if len(p) != 2 || p[1].String() != "192.168.1.1/32" {
		t.Errorf("trusted = %v", p)
	}
	if cfg.Auth.JWTKey.Reveal() != "  not-trimmed-inside  " {
		t.Errorf("jwt key = %q", cfg.Auth.JWTKey.Reveal())
	}
}

func TestAdminURL(t *testing.T) {
	cfg, err := Load(env(map[string]string{"RDPANEL_PUBLIC_URL": "https://pub.example/"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminURL != "https://pub.example" || !cfg.AdminHTTPS() {
		t.Errorf("admin url defaults to public url: %q", cfg.AdminURL)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_PUBLIC_URL": "https://pub.example",
		"RDPANEL_ADMIN_URL": "http://admin.internal:8080/"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminURL != "http://admin.internal:8080" || cfg.AdminHTTPS() || !cfg.HTTPS() {
		t.Errorf("admin url = %q", cfg.AdminURL)
	}
}

func TestUnknownYAMLFieldRejected(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	_ = os.WriteFile(file, []byte("lisen: :1\n"), 0o600)
	if _, err := Load(env(map[string]string{"RDPANEL_CONFIG": file})); err == nil {
		t.Fatal("expected error for unknown field")
	}
}

func TestEmptyYAMLFileOK(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	_ = os.WriteFile(file, nil, 0o600)
	if _, err := Load(env(map[string]string{"RDPANEL_CONFIG": file})); err != nil {
		t.Fatal(err)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"bad listen":     {"RDPANEL_LISTEN": "21114"},
		"bad url scheme": {"RDPANEL_PUBLIC_URL": "ftp://x"},
		"url query":      {"RDPANEL_PUBLIC_URL": "https://x/?a=1"},
		"bad duration":   {"RDPANEL_TOKEN_LIFETIME": "forever"},
		"zero lifetime":  {"RDPANEL_TOKEN_LIFETIME": "0s"},
		"idle > abs":     {"RDPANEL_SESSION_IDLE": "200h"},
		"bad proxy":      {"RDPANEL_TRUSTED_PROXIES": "not-an-ip"},
		"bad header":     {"RDPANEL_REAL_IP_HEADER": "X-Client-IP"},
		"bad hbbs":       {"RDPANEL_HBBS_ID_SERVER": "localhost"},
		"bad level":      {"RDPANEL_LOG_LEVEL": "trace"},
		"bad secret":     {"RDPANEL_SECRET_KEY": base64.StdEncoding.EncodeToString(make([]byte, 16))},
		"bad admin url":  {"RDPANEL_PUBLIC_URL": "https://x", "RDPANEL_ADMIN_URL": "https://y/#f"},
		"admin w/o pub":  {"RDPANEL_ADMIN_URL": "https://y"},
		"bad api docs":   {"RDPANEL_API_DOCS": "yes"},
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(env(e)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestSecretsRedacted(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	cfg, err := Load(env(map[string]string{
		"RUSTDESK_API_JWT_KEY": "super-secret-jwt",
		"RDPANEL_SECRET_KEY":   key,
	}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := cfg.Redacted()
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(cfg)
	for _, s := range []string{string(out), string(js), fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg)} {
		if strings.Contains(s, "super-secret-jwt") || strings.Contains(s, key) {
			t.Fatalf("secret leaked: %s", s)
		}
	}
	if !strings.Contains(string(out), "[redacted]") {
		t.Errorf("expected redaction marker in:\n%s", out)
	}
	if !strings.Contains(string(out), "token_lifetime: 4380h0m0s") {
		t.Errorf("durations should print human-readable:\n%s", out)
	}
}

func TestEnvNames(t *testing.T) {
	names := strings.Join(EnvNames(), ",")
	for _, want := range []string{"RDPANEL_CONFIG", "RUSTDESK_API_JWT_KEY", "RDPANEL_LISTEN"} {
		if !strings.Contains(names, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestFederationConfig(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || cfg.Federation.Enabled {
		t.Fatalf("federation must default to off: %+v %v", cfg.Federation, err)
	}
	for _, bad := range []map[string]string{
		{"RDPANEL_FEDERATION_ENABLED": "true"},
		{"RDPANEL_FEDERATION_ENABLED": "true", "RDPANEL_FEDERATION_TOKEN": "short"},
		{"RDPANEL_FEDERATION_ENABLED": "true", "RDPANEL_FEDERATION_TOKEN": " padded-token-0123456789 "},
	} {
		if _, err := Load(env(bad)); err == nil || !strings.Contains(err.Error(), "federation.token") {
			t.Errorf("%v: want a federation.token error, got %v", bad, err)
		}
	}
	const tok = "fed-token-0123456789abcdef"
	cfg, err = Load(env(map[string]string{"RDPANEL_FEDERATION_ENABLED": "true", "RDPANEL_FEDERATION_TOKEN": tok}))
	if err != nil || !cfg.Federation.Enabled || cfg.Federation.Token.Reveal() != tok {
		t.Fatalf("enabled: %+v %v", cfg.Federation, err)
	}
	if out, _ := cfg.Redacted(); strings.Contains(string(out), tok) {
		t.Fatalf("federation token printed:\n%s", out)
	}
}

func TestUpdateCheck(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.UpdateCheck {
		t.Fatal("update check must default to on")
	}
	if cfg, err = Load(env(map[string]string{"RDPANEL_UPDATE_CHECK": "false"})); err != nil || cfg.UpdateCheck {
		t.Fatalf("RDPANEL_UPDATE_CHECK=false: %v %v", cfg, err)
	}
	if _, err := Load(env(map[string]string{"RDPANEL_UPDATE_CHECK": "sometimes"})); err == nil {
		t.Fatal("invalid boolean accepted")
	}
}

func TestAPIDocs(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || cfg.APIDocs != APIDocsAuth {
		t.Fatalf("default: %q %v", cfg.APIDocs, err)
	}
	if cfg, err = Load(env(map[string]string{"RDPANEL_API_DOCS": " Public "})); err != nil || cfg.APIDocs != APIDocsPublic {
		t.Fatalf("public: %q %v", cfg.APIDocs, err)
	}
}

func TestMCPMode(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || cfg.MCP != MCPOff {
		t.Fatalf("default: %q %v", cfg.MCP, err)
	}
	if cfg, err = Load(env(map[string]string{"RDPANEL_MCP": " Write "})); err != nil || cfg.MCP != MCPWrite {
		t.Fatalf("write: %q %v", cfg.MCP, err)
	}
	if _, err = Load(env(map[string]string{"RDPANEL_MCP": "yes"})); err == nil {
		t.Fatal("invalid mcp mode accepted")
	}
}

func TestHBBSAuthzSettings(t *testing.T) {
	cfg, err := Load(env(map[string]string{"RDPANEL_DATA_DIR": "/srv/panel"}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HBBS.Authz || cfg.HBBS.AuthzSecretFile != filepath.Join("/srv/panel", "hbbs-authz.key") {
		t.Fatalf("defaults: authz=%v file=%q", cfg.HBBS.Authz, cfg.HBBS.AuthzSecretFile)
	}
	cfg, err = Load(env(map[string]string{
		"RDPANEL_HBBS_AUTHZ":             "false",
		"RDPANEL_HBBS_AUTHZ_SECRET_FILE": " /run/secrets/hbbs-authz ",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HBBS.Authz || cfg.HBBS.AuthzSecretFile != "/run/secrets/hbbs-authz" {
		t.Fatalf("env: authz=%v file=%q", cfg.HBBS.Authz, cfg.HBBS.AuthzSecretFile)
	}
	if _, err := Load(env(map[string]string{"RDPANEL_HBBS_AUTHZ": "sometimes"})); err == nil {
		t.Fatal("invalid boolean accepted")
	}

	path := filepath.Join(t.TempDir(), "rdpanel.yaml")
	if err := os.WriteFile(path, []byte("hbbs:\n  authz: false\n  authz_secret_file: /etc/rdpanel/authz.key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_CONFIG": path}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HBBS.Authz || cfg.HBBS.AuthzSecretFile != "/etc/rdpanel/authz.key" {
		t.Fatalf("yaml: authz=%v file=%q", cfg.HBBS.Authz, cfg.HBBS.AuthzSecretFile)
	}
}

func TestHBBSWorkerSettings(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HBBS.Enabled || cfg.HBBS.PollInterval != 5*time.Second || cfg.HBBS.ReconcileInterval != 15*time.Second || cfg.HBBS.ListDir != "" {
		t.Fatalf("defaults %+v", cfg.HBBS)
	}
	cfg, err = Load(env(map[string]string{
		"RDPANEL_HBBS_ENABLED":            "false",
		"RDPANEL_HBBS_POLL_INTERVAL":      "2s",
		"RDPANEL_HBBS_RECONCILE_INTERVAL": "1m",
		"RDPANEL_HBBS_LIST_DIR":           "/data",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HBBS.Enabled || cfg.HBBS.PollInterval != 2*time.Second || cfg.HBBS.ReconcileInterval != time.Minute || cfg.HBBS.ListDir != "/data" {
		t.Fatalf("env %+v", cfg.HBBS)
	}
	for k, v := range map[string]string{
		"RDPANEL_HBBS_ENABLED":            "maybe",
		"RDPANEL_HBBS_POLL_INTERVAL":      "100ms",
		"RDPANEL_HBBS_RECONCILE_INTERVAL": "0s",
	} {
		if _, err := Load(env(map[string]string{k: v})); err == nil {
			t.Errorf("%s=%s accepted", k, v)
		}
	}
}

func TestWebAuthnRP(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		rpID    string
		origins string
		err     string
	}{
		{name: "unconfigured", env: nil, err: "passkeys are disabled"},
		{name: "public only", env: map[string]string{"RDPANEL_PUBLIC_URL": "https://rd.example.com/"},
			rpID: "rd.example.com", origins: "https://rd.example.com"},
		{name: "internal admin host", env: map[string]string{"RDPANEL_PUBLIC_URL": "https://rd.example.com",
			"RDPANEL_ADMIN_URL": "https://panel.internal.lan:8443"},
			rpID: "panel.internal.lan", origins: "https://panel.internal.lan:8443"},
		{name: "shared parent domain", env: map[string]string{"RDPANEL_PUBLIC_URL": "https://rd.example.com",
			"RDPANEL_ADMIN_URL": "https://admin.example.com", "RDPANEL_WEBAUTHN_RP_ID": "Example.com"},
			rpID: "example.com", origins: "https://admin.example.com,https://rd.example.com"},
		{name: "explicit origins", env: map[string]string{"RDPANEL_PUBLIC_URL": "https://rd.example.com",
			"RDPANEL_WEBAUTHN_ORIGINS": "https://a.example.com, https://b.example.com:444",
			"RDPANEL_WEBAUTHN_RP_ID":   "example.com"},
			rpID: "example.com", origins: "https://a.example.com,https://b.example.com:444"},
		{name: "ip host", env: map[string]string{"RDPANEL_PUBLIC_URL": "http://192.0.2.1:21114"}, err: "IP address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(env(tc.env))
			if err != nil {
				t.Fatal(err)
			}
			rpID, origins, err := cfg.WebAuthnRP()
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || rpID != tc.rpID || strings.Join(origins, ",") != tc.origins {
				t.Fatalf("got %q %v %v", rpID, origins, err)
			}
		})
	}
	// Explicit settings are validated at load time.
	for _, bad := range []map[string]string{
		{"RDPANEL_WEBAUTHN_ORIGINS": "https://a.example.com", "RDPANEL_WEBAUTHN_RP_ID": "other.com"},
		{"RDPANEL_WEBAUTHN_ORIGINS": "ftp://a.example.com"},
		{"RDPANEL_WEBAUTHN_ORIGINS": "https://a.example.com", "RDPANEL_WEBAUTHN_RP_ID": "https://example.com"},
	} {
		if _, err := Load(env(bad)); err == nil || !strings.Contains(err.Error(), "webauthn") {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestDBConfig(t *testing.T) {
	t.Run("default sqlite", func(t *testing.T) {
		cfg, err := Load(env(nil))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DBType != "sqlite" {
			t.Errorf("DBType = %q, want sqlite", cfg.DBType)
		}
	})

	t.Run("postgres inferred from database url", func(t *testing.T) {
		cfg, err := Load(env(map[string]string{
			"RDPANEL_DATABASE_URL": "postgres://user:pass@localhost:5432/rdpanel?sslmode=disable",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DBType != "postgres" {
			t.Errorf("DBType = %q, want postgres", cfg.DBType)
		}
		if cfg.DatabaseURL.Reveal() != "postgres://user:pass@localhost:5432/rdpanel?sslmode=disable" {
			t.Errorf("DatabaseURL = %q", cfg.DatabaseURL.Reveal())
		}
		// The DSN carries the password: never printed.
		out, err := cfg.Redacted()
		if err != nil {
			t.Fatal(err)
		}
		if s := string(out) + fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg); strings.Contains(s, "pass@") {
			t.Fatalf("database url leaked: %s", s)
		}
	})

	t.Run("postgres explicit with database url", func(t *testing.T) {
		cfg, err := Load(env(map[string]string{
			"RDPANEL_DB_TYPE":      "postgres",
			"RDPANEL_DATABASE_URL": "postgresql://user:pass@localhost:5432/rdpanel",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DBType != "postgres" {
			t.Errorf("DBType = %q, want postgres", cfg.DBType)
		}
	})

	t.Run("postgres database url from file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "dsn")
		if err := os.WriteFile(path, []byte("postgres://u:p@db:5432/rdpanel\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(env(map[string]string{"RDPANEL_DATABASE_URL_FILE": path}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DBType != "postgres" || cfg.DatabaseURL.Reveal() != "postgres://u:p@db:5432/rdpanel" {
			t.Fatalf("DBType %q, DatabaseURL %q", cfg.DBType, cfg.DatabaseURL.Reveal())
		}
		// The variable wins over the file.
		cfg, err = Load(env(map[string]string{"RDPANEL_DATABASE_URL": "postgres://x@y/z", "RDPANEL_DATABASE_URL_FILE": path}))
		if err != nil || cfg.DatabaseURL.Reveal() != "postgres://x@y/z" {
			t.Fatalf("precedence: %v %q", err, cfg.DatabaseURL.Reveal())
		}
		if _, err := Load(env(map[string]string{"RDPANEL_DATABASE_URL_FILE": path + ".missing"})); err == nil {
			t.Fatal("missing file accepted")
		}
	})

	t.Run("postgres missing database url", func(t *testing.T) {
		_, err := Load(env(map[string]string{
			"RDPANEL_DB_TYPE": "postgres",
		}))
		if err == nil || !strings.Contains(err.Error(), "database_url") {
			t.Fatalf("expected error about database_url, got: %v", err)
		}
	})

	t.Run("invalid db type", func(t *testing.T) {
		_, err := Load(env(map[string]string{
			"RDPANEL_DB_TYPE": "mysql",
		}))
		if err == nil || !strings.Contains(err.Error(), "must be sqlite or postgres") {
			t.Fatalf("expected error about db_type, got: %v", err)
		}
	})
}

func TestWebClientServersEnv(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"RDPANEL_WEBCLIENT_SERVERS":        `[{"name":"Other","id_url":"wss://o.example/ws/id","key":"MEbIUN8NZFq0Vu80BjNNIGDbQKdXxcg8QTbo69qrH+A="}]`,
		"RDPANEL_WEBCLIENT_CUSTOM_SERVERS": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.WebClient.Servers) != 1 || cfg.WebClient.Servers[0].IDURL != "wss://o.example/ws/id" || !cfg.WebClient.CustomServers {
		t.Fatalf("%+v", cfg.WebClient)
	}
	if _, err := Load(env(map[string]string{
		"RDPANEL_WEBCLIENT_SERVERS": `[{"name":"Bad","id_url":"ws://o.example/ws/id","key":"short"}]`,
	})); err == nil {
		t.Fatal("insecure URL and bad key must be rejected")
	}
	if _, err := Load(env(map[string]string{"RDPANEL_WEBCLIENT_SERVERS": "not json"})); err == nil {
		t.Fatal("bad JSON must be rejected")
	}
}

func TestClientDownloadsEnv(t *testing.T) {
	cfg, err := Load(env(map[string]string{}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ClientDownloads.Enabled || cfg.ClientDownloads.Version != "" {
		t.Fatalf("defaults %+v", cfg.ClientDownloads)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_CLIENT_DOWNLOADS_ENABLED": "false", "RDPANEL_CLIENT_DOWNLOADS_VERSION": "1.4.2"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientDownloads.Enabled || cfg.ClientDownloads.Version != "1.4.2" {
		t.Fatalf("%+v", cfg.ClientDownloads)
	}
	if _, err := Load(env(map[string]string{"RDPANEL_CLIENT_DOWNLOADS_VERSION": "latest/../x"})); err == nil {
		t.Fatal("a version that is not a release tag must be rejected")
	}
}

func TestShareLinksConfig(t *testing.T) {
	cfg, err := Load(env(map[string]string{}))
	if err != nil || cfg.ShareLinks.Enabled {
		t.Fatalf("share links must default to off: %+v %v", cfg.ShareLinks, err)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_SHARE_LINKS_ENABLED": "true"}))
	if err != nil || !cfg.ShareLinks.Enabled {
		t.Fatalf("env: %+v %v", cfg.ShareLinks, err)
	}
	f := filepath.Join(t.TempDir(), "rdpanel.yaml")
	if err := os.WriteFile(f, []byte("share_links:\n  enabled: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_CONFIG": f}))
	if err != nil || !cfg.ShareLinks.Enabled {
		t.Fatalf("yaml: %+v %v", cfg.ShareLinks, err)
	}
}

func TestInstallConfig(t *testing.T) {
	cfg, err := Load(env(map[string]string{}))
	if err != nil || cfg.Install.UseWebSocket {
		t.Fatalf("WebSocket in the install commands must default to off: %+v %v", cfg.Install, err)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_INSTALL_USE_WEBSOCKET": "true"}))
	if err != nil || !cfg.Install.UseWebSocket {
		t.Fatalf("env: %+v %v", cfg.Install, err)
	}
	f := filepath.Join(t.TempDir(), "rdpanel.yaml")
	if err := os.WriteFile(f, []byte("install:\n  use_websocket: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(env(map[string]string{"RDPANEL_CONFIG": f}))
	if err != nil || !cfg.Install.UseWebSocket {
		t.Fatalf("yaml: %+v %v", cfg.Install, err)
	}
}

func TestValidHostPort(t *testing.T) {
	for _, ok := range []string{"rustdesk.example.com", "rustdesk.example.com:21116", "10.0.0.5", "10.0.0.5:21116", "[2001:db8::1]:21116", "2001:db8::1", "hbbs_1.lan"} {
		if !ValidHostPort(ok) {
			t.Errorf("ValidHostPort(%q) = false", ok)
		}
	}
	for _, bad := range []string{"", "https://x.example.com", "x.example.com/", "x.example.com:0", "x.example.com:70000", "x..example.com", "-x.example.com", "x.example.com:", "a b", "u@x", "a,b", ":21116"} {
		if ValidHostPort(bad) {
			t.Errorf("ValidHostPort(%q) = true", bad)
		}
	}
}

func TestClientServersEnv(t *testing.T) {
	env := map[string]string{"RDPANEL_CLIENT_ID_SERVER": "rustdesk.example.com", "RDPANEL_CLIENT_RELAY_SERVER": "rustdesk.example.com:21117"}
	cfg, err := Load(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HBBS.ClientIDServer != "rustdesk.example.com" || cfg.HBBS.ClientRelayServer != "rustdesk.example.com:21117" {
		t.Fatalf("got %q, %q", cfg.HBBS.ClientIDServer, cfg.HBBS.ClientRelayServer)
	}
	env["RDPANEL_CLIENT_ID_SERVER"] = "https://rustdesk.example.com"
	if _, err := Load(func(k string) (string, bool) { v, ok := env[k]; return v, ok }); err == nil {
		t.Fatal("a URL as the client ID server was accepted")
	}
}
