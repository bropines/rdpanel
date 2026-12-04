package runtimecfg

import (
	"context"
	"testing"

	"github.com/bropines/rdpanel/internal/config"
	"github.com/bropines/rdpanel/internal/crypto"
	"github.com/bropines/rdpanel/internal/db/dbtest"
	"github.com/bropines/rdpanel/internal/store"
)

func newRuntime(t *testing.T, cfg *config.Config) (*Runtime, *store.Settings) {
	t.Helper()
	key, _ := crypto.RandomBytes(32)
	aead, err := crypto.NewAEAD(key)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(dbtest.Open(t)).Settings
	return New(st, cfg, aead), st
}

func TestDefaultsComeFromConfig(t *testing.T) {
	cfg := config.Defaults()
	cfg.APIDocs = config.APIDocsPublic
	cfg.UpdateCheck = false
	cfg.WebClient.AdminOnly = true
	cfg.ClientDownloads.Version = "1.4.6"
	cfg.HTTP.MetricsPerDevice = true
	cfg.Log.Level = "warn"
	cfg.Webhook.URL = "https://hooks.example.com/env"
	cfg.Webhook.Secret = config.Secret("env-secret")
	r, _ := newRuntime(t, cfg)
	ctx := context.Background()

	if r.APIDocs(ctx) != config.APIDocsPublic || r.UpdateCheck(ctx) || !r.MetricsPerDevice(ctx) || r.LogLevel(ctx) != "warn" {
		t.Fatal("defaults not taken from the config")
	}
	if on, adminOnly := r.WebClient(ctx); !on || !adminOnly || r.WebClientAllowed(ctx, false) || !r.WebClientAllowed(ctx, true) {
		t.Fatal("web client defaults")
	}
	if on, v := r.ClientDownloads(ctx); !on || v != "1.4.6" {
		t.Fatalf("client downloads: %v %q", on, v)
	}
	if !r.WebhookFromConfig(ctx) {
		t.Fatal("webhook should come from the config before it is saved")
	}
	if url, secret := r.Webhook(ctx); url != "https://hooks.example.com/env" || secret != "env-secret" {
		t.Fatalf("webhook: %q %q", url, secret)
	}
}

func TestStoredValuesWin(t *testing.T) {
	r, st := newRuntime(t, config.Defaults())
	ctx := context.Background()
	for k, v := range map[string]any{
		KeyAPIDocs:               config.APIDocsOff,
		KeyUpdateCheck:           false,
		KeyWebClientEnabled:      false,
		KeyClientDownloads:       false,
		KeyClientDownloadVersion: "1.3.9",
		KeyMetricsPerDevice:      true,
		KeySysinfoPresets:        false,
		KeyLogLevel:              "debug",
	} {
		if err := st.Set(ctx, k, v, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.APIDocs(ctx) != config.APIDocsOff || r.UpdateCheck(ctx) || r.WebClientAllowed(ctx, true) ||
		!r.MetricsPerDevice(ctx) || r.SysinfoPresets(ctx) || r.LogLevel(ctx) != "debug" {
		t.Fatal("stored values ignored")
	}
	if on, v := r.ClientDownloads(ctx); on || v != "1.3.9" {
		t.Fatalf("client downloads: %v %q", on, v)
	}

	enc, err := r.SealWebhookSecret("panel-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Set(ctx, KeyWebhook, Webhook{URL: "https://hooks.example.com/panel", SecretEnc: enc}, nil); err != nil {
		t.Fatal(err)
	}
	if url, secret := r.Webhook(ctx); r.WebhookFromConfig(ctx) || url != "https://hooks.example.com/panel" || secret != "panel-secret" {
		t.Fatalf("stored webhook: %q %q", url, secret)
	}
}

// A stored value that is no longer valid leaves the configured one in charge.
func TestInvalidStoredValuesFallBack(t *testing.T) {
	cfg := config.Defaults()
	cfg.Log.Level = "warn"
	r, st := newRuntime(t, cfg)
	ctx := context.Background()
	for k, v := range map[string]any{KeyAPIDocs: "everyone", KeyLogLevel: "trace", KeyClientDownloadVersion: "latest"} {
		if err := st.Set(ctx, k, v, nil); err != nil {
			t.Fatal(err)
		}
	}
	if r.APIDocs(ctx) != config.APIDocsAuth || r.LogLevel(ctx) != "warn" {
		t.Fatalf("fallback: %q %q", r.APIDocs(ctx), r.LogLevel(ctx))
	}
	if _, v := r.ClientDownloads(ctx); v != "" {
		t.Fatalf("version fallback: %q", v)
	}
}

func TestNilRuntime(t *testing.T) {
	var r *Runtime
	ctx := context.Background()
	if r.APIDocs(ctx) != config.APIDocsAuth || r.LogLevel(ctx) != "info" || !r.WebhookFromConfig(ctx) {
		t.Fatal("nil runtime defaults")
	}
	if _, err := r.SealWebhookSecret("x"); err == nil {
		t.Fatal("sealing without a key must fail")
	}
}
