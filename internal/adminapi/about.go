package adminapi

import (
	"context"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/bropines/rdpanel/internal/buildinfo"
	"github.com/bropines/rdpanel/internal/config"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
	"github.com/bropines/rdpanel/internal/updatecheck"
)

// AppName is the product name shown on the About page.
const AppName = "RD Panel"

// aboutHBBDTO is components.schemas.AboutHbb.
type aboutHBBDTO struct {
	Repo *string `json:"repo"`
	Ref  *string `json:"ref"`
}

// aboutUpdateDTO is components.schemas.UpdateCheck.
type aboutUpdateDTO struct {
	Status      string     `json:"status"`
	Latest      *string    `json:"latest"`
	LatestURL   *string    `json:"latest_url"`
	PublishedAt *time.Time `json:"published_at"`
	CheckedAt   *time.Time `json:"checked_at"`
	Error       *string    `json:"error"`
}

// aboutServerDTO is components.schemas.AboutServer (admins only).
type aboutServerDTO struct {
	StartedAt     time.Time       `json:"started_at"`
	UptimeS       int64           `json:"uptime_s"`
	SchemaVersion *int64          `json:"schema_version"`
	SchemaLatest  *int64          `json:"schema_latest"`
	OS            string          `json:"os"`
	Arch          string          `json:"arch"`
	Health        serverHealthDTO `json:"health"`
}

// aboutDTO is components.schemas.About.
type aboutDTO struct {
	Name    string          `json:"name"`
	Version versionDTO      `json:"version"`
	HBB     aboutHBBDTO     `json:"hbb"`
	Update  aboutUpdateDTO  `json:"update"`
	Server  *aboutServerDTO `json:"server"`
	MCP     aboutMCPDTO     `json:"mcp"`
}

// aboutMCPDTO is components.schemas.AboutMcp: the panel-hosted MCP endpoint
// (RDPANEL_MCP) for the "Connect an AI agent" instructions.
type aboutMCPDTO struct {
	Mode string  `json:"mode"`
	URL  *string `json:"url"`
}

// MCPPath is where internal/app mounts the MCP endpoint.
const MCPPath = "/api/v1/mcp"

// SettingMCPMode is the panel setting of the MCP endpoint mode (off, read,
// write, dangerous). Unset, RDPANEL_MCP decides, so an existing deployment
// keeps what it had until an admin changes it in Settings.
const SettingMCPMode = "mcp.mode"

// validMCPMode reports whether m is one of the MCP endpoint modes.
func validMCPMode(m string) bool {
	switch m {
	case config.MCPOff, config.MCPRead, config.MCPWrite, config.MCPDangerous:
		return true
	}
	return false
}

// MCPMode is the effective MCP endpoint mode: the panel setting when saved,
// otherwise RDPANEL_MCP. A store that cannot be read leaves the configured
// value in charge rather than opening the endpoint on its own.
func MCPMode(ctx context.Context, d Deps) string {
	cfg := config.MCPOff
	if d.Config != nil && validMCPMode(d.Config.MCP) {
		cfg = d.Config.MCP
	}
	if d.Store == nil || d.Store.Settings == nil {
		return cfg
	}
	m, err := store.GetOr(ctx, d.Store.Settings, SettingMCPMode, cfg)
	if err != nil || !validMCPMode(m) {
		return cfg
	}
	return m
}

func (c *b2bCore) aboutMCP(ctx context.Context) aboutMCPDTO {
	out := aboutMCPDTO{Mode: MCPMode(ctx, c.d)}
	if out.Mode != config.MCPOff && c.d.Config != nil {
		base := c.d.Config.AdminURL
		if base == "" {
			base = c.d.Config.PublicURL
		}
		u := strings.TrimRight(base, "/") + MCPPath
		out.URL = &u
	}
	return out
}

func (c *b2bCore) registerAbout(r chi.Router) {
	started := c.d.StartedAt
	if started.IsZero() {
		started = c.d.Store.Now()
	}
	r.With(RequireUser).Get("/about", func(w http.ResponseWriter, r *http.Request) { c.handleAbout(w, r, started) })
}

// updateStatus runs the (cached) release check and compares it with version.
// Errors are only spelled out for admins.
func (c *b2bCore) updateStatus(r *http.Request, version string, admin bool) aboutUpdateDTO {
	if c.d.Updates == nil || !c.d.rt().UpdateCheck(r.Context()) {
		return aboutUpdateDTO{Status: "disabled"}
	}
	res := c.d.Updates.Latest(r.Context())
	out := aboutUpdateDTO{Status: string(updatecheck.StatusUnknown), CheckedAt: timePtr(res.CheckedAt)}
	if res.Latest != nil {
		out.Status = string(updatecheck.Compare(version, res.Latest.Version))
		out.Latest, out.LatestURL = strPtr(res.Latest.Version), strPtr(res.Latest.URL)
		out.PublishedAt = timePtr(res.Latest.PublishedAt)
	}
	if res.Err != "" {
		if out.Latest == nil {
			out.Status = "error"
		}
		if admin {
			out.Error = strPtr(res.Err)
		}
	}
	return out
}

func (c *b2bCore) handleAbout(w http.ResponseWriter, r *http.Request, started time.Time) {
	ctx := r.Context()
	admin := CurrentUser(ctx).IsAdmin()
	bi := buildinfo.Get()
	out := aboutDTO{
		Name:    AppName,
		Version: versionDTO{Panel: bi.Version, Commit: bi.Commit, BuildDate: bi.Date, Go: bi.GoVersion},
		// AGPL-3.0 §13: every user can see where the hbbs/hbbr sources are.
		HBB:    aboutHBBDTO{Repo: strPtr(bi.HBBRepo), Ref: strPtr(bi.HBBRef)},
		Update: c.updateStatus(r, bi.Version, admin),
		MCP:    c.aboutMCP(r.Context()),
	}
	if admin {
		now := c.d.Store.Now()
		s := &aboutServerDTO{StartedAt: started.UTC(), UptimeS: int64(now.Sub(started) / time.Second),
			OS: runtime.GOOS, Arch: runtime.GOARCH, Health: c.serverHealth(ctx)}
		if sc := c.d.Schema; sc != nil {
			if v, err := sc.SchemaVersion(ctx); err == nil {
				s.SchemaVersion = &v
			} else {
				c.log.WarnContext(ctx, "about: schema version", slog.Any("err", err))
			}
			if v, err := sc.LatestSchemaVersion(); err == nil {
				s.SchemaLatest = &v
			}
		}
		out.Server = s
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
