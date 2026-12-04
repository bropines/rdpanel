package adminapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
)

// stepUpRequest confirms a sensitive grant in the request itself: the
// password, a TOTP or recovery code, or a passkey assertion for a ceremony
// started with POST /auth/me/security/step-up/passkey.
type stepUpRequest struct {
	Password string                `json:"password"`
	Code     string                `json:"code"`
	Passkey  *passkeyFinishRequest `json:"passkey"`
}

// stepUpFunc confirms the signed-in user (see authCore.stepUp); it writes the
// error response and returns false on failure.
type stepUpFunc func(w http.ResponseWriter, r *http.Request, req stepUpRequest) bool

// handleStepUpPasskeyBegin starts a passkey assertion that a later request
// passes as stepUpRequest.passkey. Step-up ceremonies reuse the "mfa" kind,
// bound to this full session: the second-factor login refuses them (it needs
// a pending session) and step-up refuses pending ones.
func (c *authCore) handleStepUpPasskeyBegin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	if !c.pk.available() {
		passkeysUnavailable(w)
		return
	}
	pu, err := c.passkeyUserOf(ctx, s.User, false)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internalError(w)
		return
	}
	if pu == nil || len(pu.stored) == 0 {
		httpx.WriteError(w, http.StatusConflict, "no_passkeys", "no passkey is registered for this account")
		return
	}
	opts, sd, err := c.pk.wa.BeginLogin(pu, webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		c.d.Log.ErrorContext(ctx, "passkey step-up begin", slog.Any("err", err))
		internalError(w)
		return
	}
	id, err := c.saveCeremony(ctx, store.WebAuthnMFA, &s.User.ID, &s.Token.ID, sd)
	if err != nil {
		internalError(w)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, ceremonyDTO{CeremonyID: id, Options: opts})
}

// stepUp confirms the signed-in user before a sensitive grant: a passkey
// assertion, the password or a TOTP/recovery code. An account with none of
// them (OIDC only) is confirmed by a session signed in within
// passkeyFreshSession. Failures answer 401 reauth_failed (passkey_failed for
// a passkey), or reauth_required when the account must sign in again.
func (c *authCore) stepUp(w http.ResponseWriter, r *http.Request, req stepUpRequest) bool {
	ctx := r.Context()
	s := CurrentSession(ctx)
	// An API token is not a person at the keyboard: grants need the browser session.
	if s == nil || s.MFAPending || s.Token == nil || s.APIToken != nil {
		httpx.WriteError(w, http.StatusUnauthorized, "reauth_required", "sign in with a browser session to confirm (an admin may allow API tokens: agents.personal_share_api_tokens)")
		return false
	}
	if req.Passkey != nil {
		return c.stepUpPasskey(w, r, s, *req.Passkey)
	}
	if req.Password != "" || req.Code != "" {
		return c.reauth(w, r, s.User, reauthRequest{Password: req.Password, Code: req.Code})
	}
	hasPasskey := false
	if c.pk.available() {
		pu, err := c.passkeyUserOf(ctx, s.User, false)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			internalError(w)
			return false
		}
		hasPasskey = pu != nil && len(pu.stored) > 0
	}
	if s.User.HasPassword() || s.TOTPEnabled || hasPasskey {
		httpx.WriteError(w, http.StatusUnauthorized, "reauth_required", "confirm with your password, a verification code or a passkey")
		return false
	}
	if c.d.Store.Now().Sub(s.Token.CreatedAt) > passkeyFreshSession {
		httpx.WriteError(w, http.StatusUnauthorized, "reauth_required", "sign in again to confirm")
		return false
	}
	return true
}

func (c *authCore) stepUpPasskey(w http.ResponseWriter, r *http.Request, s *SessionInfo, req passkeyFinishRequest) bool {
	ctx := r.Context()
	if !c.pk.available() {
		passkeysUnavailable(w)
		return false
	}
	uKey := userKey(s.User.Username)
	if ok, wait := c.allow(uKey); !ok {
		rateLimited(w, wait)
		return false
	}
	fail := func() bool {
		c.fail(uKey)
		passkeyFailed(w)
		return false
	}
	ch, sd, err := c.takeCeremony(ctx, req.CeremonyID, store.WebAuthnMFA)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !boundTo(ch, s)) {
		return fail()
	}
	if err != nil {
		internalError(w)
		return false
	}
	pu, err := c.passkeyUserOf(ctx, s.User, false)
	if err != nil {
		return fail()
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		return fail()
	}
	cred, err := c.pk.wa.ValidateLogin(pu, *sd, parsed)
	if err != nil {
		c.d.Log.DebugContext(ctx, "passkey step-up rejected", slog.Any("err", err))
		return fail()
	}
	sc := pu.find(cred.ID)
	if sc == nil {
		return fail()
	}
	if err := c.acceptAssertion(ctx, r, s.User, sc, cred); err != nil {
		if errors.Is(err, errPasskeyClone) || errors.Is(err, store.ErrNotFound) {
			return fail()
		}
		internalError(w)
		return false
	}
	return true
}

// method names how the request was confirmed, for the audit log.
func (s stepUpRequest) method() string {
	switch {
	case s.Passkey != nil:
		return "passkey"
	case s.Password != "":
		return "password"
	case s.Code != "":
		return "code"
	}
	return "fresh_session"
}
