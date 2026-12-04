package app

import (
	"context"
	"net/http"

	"github.com/bropines/rdpanel/internal/adminapi"
	"github.com/bropines/rdpanel/internal/buildinfo"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/mcp"
)

// mcpPath is the panel-hosted MCP endpoint, next to the admin API: a reverse
// proxy that keeps /api/v1/* internal keeps it internal too.
const mcpPath = "/v1/mcp"

type mcpTierKey struct{}

// mcpHandler returns the /api/v1/mcp handler. It is always mounted; its mode
// (off, read, write, dangerous) is read per request from the panel setting,
// RDPANEL_MCP when the setting was never saved (adminapi.MCPMode), and off
// answers 404 before any authentication. Only personal API tokens are
// accepted: cookie sessions would need CSRF protection and would let any page
// the admin visits drive the panel.
func (a *App) mcpHandler(d adminapi.Deps, panel func() http.Handler) http.Handler {
	h := mcp.NewHTTPHandler(mcp.HTTPOptions{
		Tier: func(r *http.Request) mcp.Tier {
			t, _ := r.Context().Value(mcpTierKey{}).(mcp.Tier)
			return t
		},
		Version: buildinfo.Get().Version,
		Panel:   panel,
		Principal: func(r *http.Request) (mcp.Principal, bool) {
			s := adminapi.CurrentSession(r.Context())
			if s == nil || s.User == nil || s.APIToken == nil || s.MFAPending {
				return mcp.Principal{}, false
			}
			return mcp.Principal{Username: s.User.Username, Role: string(s.User.Role), Scope: string(s.APIToken.Scope)}, true
		},
	})
	// MCP messages are all POSTs: the read-only scope is enforced on each
	// admin API call the tools make (fresh requests, see mcp.HandlerCaller),
	// and the tool list already omits what a read-only token cannot do.
	inner := adminapi.DeferTokenScope(adminapi.SessionMiddleware(d)(requireAPIToken(h)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tier, err := mcp.ParseTier(adminapi.MCPMode(r.Context(), d))
		if err != nil || tier == mcp.TierOff {
			httpx.NotFound(w, r)
			return
		}
		inner.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpTierKey{}, tier)))
	})
}

// requireAPIToken admits requests authenticated with a personal API token.
func requireAPIToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := adminapi.CurrentSession(r.Context())
		switch {
		case s == nil || s.User == nil || s.MFAPending:
			w.Header().Set("WWW-Authenticate", `Bearer realm="rdpanel"`)
			httpx.WriteError(w, http.StatusUnauthorized, "unauthorized",
				"a personal API token is required (Authorization: Bearer rdp_...)")
		case s.APIToken == nil:
			httpx.WriteError(w, http.StatusForbidden, "api_token_required",
				"the MCP endpoint accepts personal API tokens only, not panel sessions")
		case s.MustEnrollTOTP:
			httpx.WriteError(w, http.StatusForbidden, "totp_enrollment_required",
				"two-factor authentication must be set up first")
		default:
			next.ServeHTTP(w, r)
		}
	})
}
