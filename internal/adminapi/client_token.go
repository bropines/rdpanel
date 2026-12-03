package adminapi

// POST /auth/client-token: a short-lived client token (the JWT a signed-in
// RustDesk client holds, which hbbs checks for MUST_LOGIN and connection
// rules) minted with a personal API token of scope connect or write, so an
// agent such as RdMCP connects as its panel user without the password or a
// second factor. The auth_tokens row remembers the API token: revoking it
// revokes the client tokens (see store.APITokens.Revoke).

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/bropines/rdpanel/internal/crypto"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
)

const (
	clientTokenMaxLife = time.Hour
	clientTokenMinLife = time.Minute
	// clientTokenPlatform marks these tokens in the user's session list.
	clientTokenPlatform = "api-token"
)

type createClientTokenRequest struct {
	ExpiresIn *int `json:"expires_in"`
}

// clientTokenDTO is components.schemas.ClientToken.
type clientTokenDTO struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
	Username    string    `json:"username"`
}

// isClientTokenRequest reports whether r is POST /auth/client-token, the one
// write a connect-scope API token may make.
func isClientTokenRequest(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth/client-token")
}

func (a *resources) handleCreateClientToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	if s == nil || s.APIToken == nil ||
		(s.APIToken.Scope != store.APITokenConnect && s.APIToken.Scope != store.APITokenWrite) {
		httpx.WriteError(w, http.StatusForbidden, "insufficient_scope",
			"client tokens need a personal API token with scope connect or write")
		return
	}
	if a.d.JWT == nil || s.User.ID <= 0 || s.User.ID > int64(^uint32(0)) {
		a.fail500(w, r, "client token", errors.New("client JWT unavailable"))
		return
	}
	var req createClientTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	life := clientTokenMaxLife
	if req.ExpiresIn != nil {
		life = time.Duration(*req.ExpiresIn) * time.Second
		if life < clientTokenMinLife || life > clientTokenMaxLife {
			validationFailed(w, "invalid client token request", map[string]string{"expires_in": "must be 60-3600 seconds"})
			return
		}
	}
	now := a.d.Store.Now()
	exp := now.Add(life).Truncate(time.Second)
	if t := s.APIToken.ExpiresAt; t != nil && t.Before(exp) {
		exp = t.Truncate(time.Second)
	}
	if !exp.After(now) {
		httpx.WriteError(w, http.StatusForbidden, "insufficient_scope", "the API token expires too soon")
		return
	}
	tokID := s.APIToken.ID
	// The JWT is {user_id, exp} only, so two tokens of one user minted in the
	// same second are identical: on a token_sha256 conflict move exp earlier.
	var raw string
	for attempt := 0; ; attempt++ {
		var err error
		if raw, err = a.d.JWT.Mint(uint32(s.User.ID), exp); err != nil {
			a.fail500(w, r, "client token", err)
			return
		}
		err = a.d.Store.AuthTokens.Create(ctx, &store.AuthToken{UserID: s.User.ID, Kind: store.TokenClient,
			TokenSHA256: crypto.HashToken(raw), JWTExpiresAt: &exp, ExpiresAt: exp, ClientPlatform: clientTokenPlatform,
			UserAgent: clipStr(r.UserAgent(), 512), IP: httpx.ClientIPString(r), LastUsedAt: &now, APITokenID: &tokID})
		if errors.Is(err, store.ErrConflict) && attempt < 30 && exp.Add(-time.Second).After(now) {
			exp = exp.Add(-time.Second)
			continue
		}
		if err != nil {
			a.fail500(w, r, "client token", err)
			return
		}
		break
	}
	a.audit(ctx, r, "api_token.client_token", "api_token", idStr(tokID), map[string]any{"name": s.APIToken.Name,
		"prefix": s.APIToken.Prefix, "expires_at": exp.UTC().Format(time.RFC3339)})
	httpx.WriteJSON(w, http.StatusCreated, clientTokenDTO{AccessToken: raw, TokenType: "Bearer", ExpiresAt: exp,
		Username: s.User.Username})
}
