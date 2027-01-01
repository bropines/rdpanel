package adminapi

// Public one-command install on the client API host, off until an admin turns
// it on (Settings → Branding → One-command install, install.public_script):
//
//	GET /install.ps1               irm https://desk.example.com/install.ps1 | iex
//	GET /install.sh                curl -fsSL https://desk.example.com/install.sh | sh
//	GET /install/windows/{arch}    the preconfigured Windows installer the script fetches
//
// Unlike share links nobody has to create anything, and nothing can be
// revoked per person: whoever knows the host can install a client set up for
// it. That is no more than RustDesk clients learn anyway (host, relay and the
// public key), but it is a choice, so the switch defaults to off. While off
// every path answers 404.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/bropines/rdpanel/internal/clientdl"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
)

// SettingInstallPublicScript turns the public /install.* routes on.
const SettingInstallPublicScript = "install.public_script"

// SettingInstallUseWebSocket makes the install commands and scripts turn on
// "Use WebSocket". Unset, RDPANEL_INSTALL_USE_WEBSOCKET decides.
const SettingInstallUseWebSocket = "install.use_websocket"

// InstallPath prefixes the public Windows installer route.
const InstallPath = "/install"

func installScriptEnabled(ctx context.Context, d Deps) bool {
	if d.Store == nil || d.Store.Settings == nil {
		return false
	}
	on, err := store.GetOr(ctx, d.Store.Settings, SettingInstallPublicScript, false)
	return err == nil && on
}

// installUseWebSocket reports whether the install commands turn on "Use
// WebSocket": the panel setting when it has been set, otherwise
// RDPANEL_INSTALL_USE_WEBSOCKET.
func installUseWebSocket(ctx context.Context, d Deps) bool {
	cfg := d.Config != nil && d.Config.Install.UseWebSocket
	if d.Store == nil || d.Store.Settings == nil {
		return cfg
	}
	on, err := store.GetOr(ctx, d.Store.Settings, SettingInstallUseWebSocket, cfg)
	if err != nil {
		return cfg
	}
	return on
}

type installPublic struct {
	d         Deps
	log       *slog.Logger
	scripts   *httpx.RateLimiter
	downloads *httpx.RateLimiter
}

// RegisterInstallPublic mounts /install.ps1, /install.sh and
// /install/windows/{arch} on the root router.
func RegisterInstallPublic(r chi.Router, d Deps) {
	h := &installPublic{d: d, log: d.Log,
		scripts:   httpx.NewRateLimiter(sharePageRate, sharePageBurst, nil),
		downloads: httpx.NewRateLimiter(shareDownloadRate, shareDownloadBurst, nil)}
	if h.log == nil {
		h.log = slog.New(slog.DiscardHandler)
	}
	r.Group(func(r chi.Router) {
		r.Use(h.gate)
		r.With(httpx.RateLimit(h.scripts, "5", tooManyShareRequests)).Get("/install.{kind:ps1|sh}", h.script)
		r.With(httpx.RateLimit(h.downloads, "30", tooManyShareRequests)).Get(InstallPath+"/windows/{arch}", h.windows)
	})
}

func (h *installPublic) gate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !installScriptEnabled(r.Context(), h.d) {
			httpx.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
		next.ServeHTTP(w, r)
	})
}

func (h *installPublic) script(w http.ResponseWriter, r *http.Request) {
	base := strings.TrimRight(ClientServerSettings(h.d, r).API, "/")
	writeInstallScript(w, r, h.d, chi.URLParam(r, "kind"), base, base+InstallPath+"/windows")
}

func (h *installPublic) windows(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := windowsInstallers[chi.URLParam(r, "arch")]
	svc := clientDownloads(ctx, h.d)
	if !ok || svc == nil {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no such client download")
		return
	}
	cs := ClientServerSettings(h.d, r)
	name, err := clientdl.WindowsFileName(cs)
	if cs.Key == "" || err != nil {
		httpx.WriteError(w, http.StatusConflict, "no_server_key", "the installer cannot be set up for this server yet")
		return
	}
	f, _, err := svc.Open(ctx, id)
	if err != nil {
		h.log.WarnContext(ctx, "public client download failed", "asset", id, "err", err)
		httpx.WriteError(w, http.StatusBadGateway, "client_unavailable", "the RustDesk installer could not be fetched; try again later")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		internalError(w)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	http.ServeContent(w, r, "", fi.ModTime(), f)
}
