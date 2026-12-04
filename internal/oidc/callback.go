package oidc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bropines/rdpanel/internal/auth"
	"github.com/bropines/rdpanel/internal/crypto"
	"github.com/bropines/rdpanel/internal/db"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/loginlog"
	"github.com/bropines/rdpanel/internal/metrics"
	"github.com/bropines/rdpanel/internal/store"
)

// flowError is a login failure with a stable code (used in panel redirects)
// and a message safe to show to the end user (client error / HTML page).
type flowError struct {
	Code string
	Msg  string
}

func (e *flowError) Error() string { return e.Msg }

var (
	errExpired       = &flowError{"expired", "This login link has expired or was already used. Please start again."}
	errDenied        = &flowError{"denied", "Login was cancelled or denied by the identity provider."}
	errFailed        = &flowError{"failed", "Login with the identity provider failed."}
	errNoAccount     = &flowError{"no_account", "No account is linked to this identity. Sign in to the panel and link it under My security, or ask an administrator."}
	errDisabled      = &flowError{"disabled", "This account is disabled."}
	errAmbiguous     = &flowError{"ambiguous", "Several accounts use this email address; ask an administrator to link your identity."}
	errAlreadyLinked = &flowError{"already_linked", "This identity is already linked to another account, or your account already has an identity of this provider."}
	errMismatch      = &flowError{"session_mismatch", "This login was started in a different browser. Please start again."}
	errUnverified    = &flowError{"email_unverified", "An account uses this e-mail address, but the address is not verified in the panel. Sign in to the panel and link the identity under My security, or ask an administrator to verify the address."}
)

func asFlowError(err error) *flowError {
	var fe *flowError
	if errors.As(err, &fe) {
		return fe
	}
	return errFailed
}

// HandleCallback serves GET /api/oidc/callback (the IdP redirect target).
func (s *Service) HandleCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	state := q.Get("state")
	if state == "" || len(state) > 256 {
		s.page(w, r, http.StatusBadRequest, errExpired.Msg)
		return
	}
	st, err := s.st.OAuthStates.GetActive(ctx, crypto.HashToken(state))
	if errors.Is(err, store.ErrNotFound) {
		s.page(w, r, http.StatusBadRequest, errExpired.Msg)
		return
	}
	if err != nil {
		s.log.ErrorContext(ctx, "oidc callback: load state", slog.Any("err", err))
		s.page(w, r, http.StatusInternalServerError, errFailed.Msg)
		return
	}

	if err := s.st.OAuthStates.Claim(ctx, st.ID); err != nil {
		if st.Flow == store.OAuthFlowWeb {
			s.webFail(w, r, s.adminURL, st, errExpired)
			return
		}
		s.page(w, r, http.StatusBadRequest, errExpired.Msg)
		return
	}

	prov, profile, err := s.complete(ctx, st, q)
	if st.Flow == store.OAuthFlowWeb {
		s.handoff(w, r, st, prov, profile, err)
		return
	}
	if err == nil {
		switch st.Action {
		case store.OAuthLogin:
			var user *store.User
			if user, err = s.resolveLogin(ctx, prov, profile); err == nil {
				s.finishLogin(w, r, st, prov, user)
				return
			}
		default:
			err = errFailed
		}
	}
	fe := s.failed(ctx, r, st, prov, profile, err)
	if cerr := s.st.OAuthStates.Complete(ctx, st.ID, nil, fe.Msg); cerr != nil {
		s.log.WarnContext(ctx, "oidc callback: complete state", slog.Any("err", cerr))
	}
	s.page(w, r, http.StatusOK, fe.Msg)
}

// failed logs and records a failed flow and returns its flowError.
func (s *Service) failed(ctx context.Context, r *http.Request, st *store.OAuthState, prov *store.IdentityProvider,
	profile *Profile, err error) *flowError {
	fe := asFlowError(err)
	if fe == errFailed {
		s.log.WarnContext(ctx, "oidc login failed", slog.String("provider", provSlug(prov)), slog.Any("err", err))
	}
	if st.Action == store.OAuthLogin {
		var uname string
		if profile != nil {
			uname = profile.Username
		}
		s.recordEvent(ctx, st, nil, nil, uname, false, "oidc_"+fe.Code, r)
	}
	return fe
}

// HandoffTTL bounds the hand-off ticket of a panel flow (callback on the
// public host → GET /api/v1/admin/auth/oidc/complete on the admin host).
const HandoffTTL = 2 * time.Minute

// HandoffPath is the admin-host endpoint completing panel flows.
const HandoffPath = "/api/v1/admin/auth/oidc/complete"

// handoff ends the public-host half of a panel flow: on IdP success it stores
// the profile with a single-use ticket and redirects the browser to the admin
// host, which verifies the binding cookie (CompleteWeb). Nothing is linked and
// no session is created here.
func (s *Service) handoff(w http.ResponseWriter, r *http.Request, st *store.OAuthState, prov *store.IdentityProvider,
	profile *Profile, err error) {
	ctx := r.Context()
	if err != nil {
		fe := s.failed(ctx, r, st, prov, profile, err)
		if cerr := s.st.OAuthStates.Complete(ctx, st.ID, nil, fe.Code); cerr != nil {
			s.log.WarnContext(ctx, "oidc callback: complete state", slog.Any("err", cerr))
		}
		s.webFail(w, r, s.adminURL, st, fe)
		return
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		s.webFail(w, r, s.adminURL, st, errFailed)
		return
	}
	ticket, err := auth.NewOpaqueToken()
	if err != nil {
		s.webFail(w, r, s.adminURL, st, errFailed)
		return
	}
	if err := s.st.OAuthStates.SetHandoff(ctx, st.ID, string(raw), "", ticket.Hash, s.now().Add(HandoffTTL)); err != nil {
		s.webFail(w, r, s.adminURL, st, errExpired)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, s.adminURL+HandoffPath+"?ticket="+url.QueryEscape(ticket.Plain), http.StatusFound)
}

// CompleteWeb serves GET /api/v1/admin/auth/oidc/complete?ticket=… on the
// admin host: it consumes the single-use ticket, verifies the browser-binding
// cookie against the flow (constant time) and then signs the user in or links
// the identity, redirecting into the SPA.
func (s *Service) CompleteWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ticket := r.URL.Query().Get("ticket")
	cookie, cerr := r.Cookie(BindingCookie)
	s.clearBinding(w)
	if ticket == "" || len(ticket) > 256 {
		http.Redirect(w, r, withQuery(LoginErrorPath, "error", "oidc_"+errExpired.Code), http.StatusFound)
		return
	}
	st, err := s.st.OAuthStates.TakeHandoff(ctx, crypto.HashToken(ticket))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.ErrorContext(ctx, "oidc complete: load state", slog.Any("err", err))
		}
		http.Redirect(w, r, withQuery(LoginErrorPath, "error", "oidc_"+errExpired.Code), http.StatusFound)
		return
	}
	if st.Flow != store.OAuthFlowWeb || len(st.BindingSHA256) != 32 || cerr != nil || cookie.Value == "" ||
		subtle.ConstantTimeCompare(crypto.HashToken(cookie.Value), st.BindingSHA256) != 1 {
		s.webFail(w, r, "", st, errMismatch)
		return
	}
	var profile Profile
	var prov *store.IdentityProvider
	if st.ProviderID != nil {
		prov, err = s.st.IdentityProviders.Get(ctx, *st.ProviderID)
	}
	if st.ProviderID == nil || err != nil || !prov.Enabled || json.Unmarshal([]byte(st.ProfileJSON), &profile) != nil ||
		profile.Subject == "" {
		s.webFail(w, r, "", st, errFailed)
		return
	}
	switch st.Action {
	case store.OAuthLogin:
		user, err := s.resolveLogin(ctx, prov, &profile)
		if err == nil {
			s.finishLogin(w, r, st, prov, user)
			return
		}
		s.webFail(w, r, "", st, s.failed(ctx, r, st, prov, &profile, err))
	case store.OAuthBind:
		if err := s.bind(ctx, st, prov, &profile); err != nil {
			s.webFail(w, r, "", st, s.failed(ctx, r, st, prov, &profile, err))
			return
		}
		http.Redirect(w, r, withQuery(SafeRedirectPath(st.RedirectPath, DefaultBindReturn), "linked", prov.Slug), http.StatusFound)
	default:
		s.webFail(w, r, "", st, errFailed)
	}
}

func provSlug(p *store.IdentityProvider) string {
	if p == nil {
		return ""
	}
	return p.Slug
}

// complete exchanges the authorization code and returns the IdP profile.
func (s *Service) complete(ctx context.Context, st *store.OAuthState, q url.Values) (*store.IdentityProvider, *Profile, error) {
	if st.ProviderID == nil {
		return nil, nil, errFailed
	}
	prov, err := s.st.IdentityProviders.Get(ctx, *st.ProviderID)
	if err != nil || !prov.Enabled {
		return nil, nil, errFailed
	}
	if q.Get("error") != "" {
		return prov, nil, errDenied
	}
	code := q.Get("code")
	if code == "" || len(code) > 4096 {
		return prov, nil, errFailed
	}
	cfg, err := s.resolve(ctx, prov)
	if err != nil {
		return prov, nil, err
	}
	var verifier string
	if len(st.PKCEVerifierEnc) > 0 {
		if verifier, err = s.aead.OpenString(st.PKCEVerifierEnc, crypto.OAuthStatePKCEVerifierAD(st.ID)); err != nil {
			return prov, nil, errors.New("cannot decrypt PKCE verifier")
		}
	}
	p, err := s.fetchProfile(ctx, cfg, code, verifier, st.Nonce)
	if err != nil {
		return prov, nil, err
	}
	return prov, p, nil
}

// resolveLogin maps an IdP profile to a local user:
//  1. an existing link (provider, subject) wins;
//  2. else, if the provider enables link_by_verified_email AND the IdP asserts
//     email_verified, link to the single user with that email;
//  3. else, if auto_register is on, create a user;
//  4. else fail. Unverified emails never link to existing accounts.
func (s *Service) resolveLogin(ctx context.Context, prov *store.IdentityProvider, p *Profile) (*store.User, error) {
	var user *store.User
	err := s.st.Tx(ctx, func(tx *store.Store) error {
		ident, err := tx.UserIdentities.GetByProviderSubject(ctx, prov.ID, p.Subject)
		if err == nil {
			if user, err = tx.Users.GetByID(ctx, ident.UserID); err != nil {
				return err
			}
			applyProfile(ident, p)
			return tx.UserIdentities.RecordLogin(ctx, ident)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if prov.LinkByVerifiedEmail && p.EmailVerified && p.Email != "" {
			users, err := tx.Users.ListByEmail(ctx, p.Email)
			if err != nil {
				return err
			}
			if len(users) > 1 {
				return errAmbiguous
			}
			if len(users) == 1 {
				// Both sides must vouch for the address: the IdP (email_verified)
				// and the panel. An address typed into the panel and never
				// verified may belong to someone else at the IdP.
				if !users[0].EmailVerified() {
					return errUnverified
				}
				// A service account never signs in, so it never gets an identity.
				if users[0].IsService {
					return errDisabled
				}
				user = users[0]
				return s.link(ctx, tx, user.ID, prov.ID, p)
			}
		}
		if !prov.AutoRegister {
			return errNoAccount
		}
		if user, err = s.register(ctx, tx, p); err != nil {
			return err
		}
		return s.link(ctx, tx, user.ID, prov.ID, p)
	})
	if err != nil {
		return nil, err
	}
	if !user.CanSignIn() {
		return nil, errDisabled
	}
	return user, nil
}

func applyProfile(ident *store.UserIdentity, p *Profile) {
	ident.Email, ident.EmailVerified = p.Email, p.EmailVerified
	ident.DisplayName, ident.Username, ident.AvatarURL = p.DisplayName, p.Username, p.AvatarURL
}

func (s *Service) link(ctx context.Context, tx *store.Store, userID, providerID int64, p *Profile) error {
	now := s.now()
	ident := &store.UserIdentity{UserID: userID, ProviderID: providerID, Subject: p.Subject, LastLoginAt: &now}
	applyProfile(ident, p)
	err := tx.UserIdentities.Create(ctx, ident)
	if errors.Is(err, store.ErrConflict) {
		return errAlreadyLinked
	}
	return err
}

var usernameJunk = regexp.MustCompile(`[^a-z0-9._-]+`)

// usernameBase derives a username candidate from the profile.
func usernameBase(p *Profile) string {
	cand := p.Username
	if cand == "" && p.Email != "" {
		cand = p.Email[:max(strings.IndexByte(p.Email, '@'), 0)]
	}
	cand = usernameJunk.ReplaceAllString(strings.ToLower(cand), "")
	cand = strings.Trim(cand, ".-_")
	if len(cand) > 64 {
		cand = cand[:64]
	}
	if cand == "" {
		cand = "user"
	}
	return cand
}

// register creates a password-less user for an auto-registered identity.
// Only a verified email is copied to users.email (it drives later linking).
func (s *Service) register(ctx context.Context, tx *store.Store, p *Profile) (*store.User, error) {
	base := usernameBase(p)
	u := &store.User{DisplayName: p.DisplayName, AvatarURL: p.AvatarURL, Role: store.RoleUser, Status: store.UserActive}
	if p.EmailVerified {
		u.Email = p.Email
	}
	for i := 0; i < 20; i++ {
		u.Username = base
		if i > 0 {
			sfx, err := crypto.RandomBytes(3)
			if err != nil {
				return nil, err
			}
			u.Username = fmt.Sprintf("%s-%d", base, int(sfx[0])<<16|int(sfx[1])<<8|int(sfx[2]))
		}
		// A taken username is retried in the same transaction.
		err := db.Savepoint(ctx, tx.Querier(), func() error { return tx.Users.Create(ctx, u) })
		if err == nil {
			_ = tx.AdminAudit.Record(ctx, &store.AuditEntry{ActorName: "oidc", Action: "user.auto_register",
				TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10), Details: map[string]any{"username": u.Username}})
			return u, nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
	}
	return nil, errors.New("could not allocate a username")
}

// bind links the IdP identity to the initiating panel user.
func (s *Service) bind(ctx context.Context, st *store.OAuthState, prov *store.IdentityProvider, p *Profile) error {
	if st.InitiatorUserID == nil {
		return errFailed
	}
	uid := *st.InitiatorUserID
	return s.st.Tx(ctx, func(tx *store.Store) error {
		ident, err := tx.UserIdentities.GetByProviderSubject(ctx, prov.ID, p.Subject)
		if err == nil {
			if ident.UserID != uid {
				return errAlreadyLinked
			}
			applyProfile(ident, p)
			return tx.UserIdentities.RecordLogin(ctx, ident)
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		existing, err := tx.UserIdentities.ListForUser(ctx, uid)
		if err != nil {
			return err
		}
		for _, e := range existing {
			if e.ProviderID == prov.ID {
				return errAlreadyLinked
			}
		}
		if err := s.link(ctx, tx, uid, prov.ID, p); err != nil {
			return err
		}
		return tx.AdminAudit.Record(ctx, &store.AuditEntry{ActorUserID: &uid, ActorName: "self",
			Action: "identity.link", TargetType: "user", TargetID: strconv.FormatInt(uid, 10),
			Details: map[string]any{"provider": prov.Slug}})
	})
}

// finishLogin completes a successful login for either flow.
func (s *Service) finishLogin(w http.ResponseWriter, r *http.Request, st *store.OAuthState, prov *store.IdentityProvider, user *store.User) {
	ctx := r.Context()
	if st.Flow == store.OAuthFlowWeb {
		s.recordEvent(ctx, st, &user.ID, nil, user.Username, true, "", r)
		if s.webLogin == nil {
			s.webFail(w, r, "", st, errFailed)
			return
		}
		s.webLogin(w, r, user, SafeRedirectPath(st.RedirectPath, "/"))
		return
	}
	s.askClientConfirmation(w, r, st, prov, user)
}

// LoginErrorPath is the SPA route panel OIDC failures redirect to.
const LoginErrorPath = "/login"

// webFail redirects a failed panel flow back into the SPA; base is the admin
// URL when answering on the public host ("" = relative, same host).
func (s *Service) webFail(w http.ResponseWriter, r *http.Request, base string, st *store.OAuthState, fe *flowError) {
	if st.Action == store.OAuthBind {
		http.Redirect(w, r, base+withQuery(SafeRedirectPath(st.RedirectPath, DefaultBindReturn), "link_error", fe.Code), http.StatusFound)
		return
	}
	http.Redirect(w, r, base+withQuery(LoginErrorPath, "error", "oidc_"+fe.Code), http.StatusFound)
}

func (s *Service) recordEvent(ctx context.Context, st *store.OAuthState, userID, tokenID *int64, username string,
	ok bool, reason string, r *http.Request) {
	ev := loginlog.Event{UserID: userID, TokenID: tokenID, Method: loginlog.MethodOIDC, Success: ok,
		FailureReason: reason, ClientKind: st.DeviceType, DeviceRustdeskID: st.DeviceRustdeskID,
		DeviceUUID: st.DeviceUUID, Platform: st.DeviceOS}
	if !ok {
		ev.UsernameAttempted = username
	}
	if r != nil {
		ev.IP, ev.UserAgent = httpx.ClientIPString(r), r.UserAgent()
	}
	if st.Flow == store.OAuthFlowClient && ev.ClientKind == "" {
		ev.ClientKind = loginlog.ClientClient
	}
	if err := s.events.Record(ctx, ev); err != nil {
		s.log.WarnContext(ctx, "oidc: record login event", slog.Any("err", err))
	}
	surface, result := metrics.SurfacePanel, metrics.ResultFailure
	if st.Flow == store.OAuthFlowClient {
		surface = metrics.SurfaceClient
	}
	if ok {
		result = metrics.ResultSuccess
	}
	s.telemetry.Login(surface, metrics.MethodOIDC, result)
}
