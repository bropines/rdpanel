package adminapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/loginlog"
	"github.com/bropines/rdpanel/internal/metrics"
	"github.com/bropines/rdpanel/internal/store"
)

const (
	steamOpenIDEndpoint = "https://steamcommunity.com/openid/login"
	steamOpenIDNS       = "http://specs.openid.net/auth/2.0"
	steamIdentifierSpec = "http://specs.openid.net/auth/2.0/identifier_select"
	steamStateTTL       = 10 * time.Minute
)

var (
	steamLoginEndpoint = steamOpenIDEndpoint
	steamClaimedIDRe   = regexp.MustCompile(`^https?://steamcommunity\.com/openid/id/([0-9]{15,22})$`)
)

type steamState struct {
	purpose   string // "login" or "link"
	userID    int64  // set for "link"
	realm     string
	expiresAt time.Time
}

type steamStateManager struct {
	mu     sync.Mutex
	states map[string]*steamState
}

var steamManagers sync.Map // *store.Store -> *steamStateManager

func getSteamManager(d Deps) *steamStateManager {
	if d.Store == nil {
		return &steamStateManager{states: map[string]*steamState{}}
	}
	if v, ok := steamManagers.Load(d.Store); ok {
		return v.(*steamStateManager)
	}
	m := &steamStateManager{states: map[string]*steamState{}}
	actual, _ := steamManagers.LoadOrStore(d.Store, m)
	return actual.(*steamStateManager)
}

func (m *steamStateManager) put(now time.Time, st *steamState) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	key := base64.RawURLEncoding.EncodeToString(b)
	st.expiresAt = now.Add(steamStateTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.states {
		if now.After(v.expiresAt) {
			delete(m.states, k)
		}
	}
	m.states[key] = st
	return key, nil
}

func (m *steamStateManager) take(now time.Time, key string) *steamState {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.states[key]
	if !ok {
		return nil
	}
	delete(m.states, key)
	if now.After(st.expiresAt) {
		return nil
	}
	return st
}

func (c *authCore) steamBaseURL(r *http.Request) string {
	if c.d.Config.AdminURL != "" {
		return strings.TrimRight(c.d.Config.AdminURL, "/")
	}
	if c.d.Config.PublicURL != "" {
		return strings.TrimRight(c.d.Config.PublicURL, "/")
	}
	scheme := "https"
	if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

func (c *authCore) startSteamOpenID(w http.ResponseWriter, r *http.Request, purpose string, userID int64) {
	ctx := r.Context()
	enabled, err := store.GetOr(ctx, c.d.Store.Settings, SettingSteamLoginEnabled, false)
	if err != nil || !enabled {
		httpx.WriteError(w, http.StatusConflict, "steam_disabled", "Steam sign-in is disabled")
		return
	}
	base := c.steamBaseURL(r)
	mgr := getSteamManager(c.d)
	stateKey, err := mgr.put(c.d.Store.Now(), &steamState{
		purpose: purpose,
		userID:  userID,
		realm:   base,
	})
	if err != nil {
		internalError(w)
		return
	}
	returnTo := base + "/api/v1/admin/auth/steam/callback?state=" + url.QueryEscape(stateKey)
	q := url.Values{}
	q.Set("openid.ns", steamOpenIDNS)
	q.Set("openid.mode", "checkid_setup")
	q.Set("openid.return_to", returnTo)
	q.Set("openid.realm", base)
	q.Set("openid.identity", steamIdentifierSpec)
	q.Set("openid.claimed_id", steamIdentifierSpec)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"auth_url": steamLoginEndpoint + "?" + q.Encode()})
}

func (c *authCore) handleSteamLoginStart(w http.ResponseWriter, r *http.Request) {
	c.startSteamOpenID(w, r, "login", 0)
}

func (c *authCore) handleSteamLinkStart(w http.ResponseWriter, r *http.Request) {
	s := CurrentSession(r.Context())
	c.startSteamOpenID(w, r, "link", s.User.ID)
}

func (c *authCore) handleSteamCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	stateKey := strings.TrimSpace(q.Get("state"))
	st := getSteamManager(c.d).take(c.d.Store.Now(), stateKey)
	if st == nil {
		http.Redirect(w, r, "/login?error=oidc_state", http.StatusFound)
		return
	}
	redirectErr := func(code string) {
		if st.purpose == "link" {
			http.Redirect(w, r, "/my/profile?tab=connections&link_error="+url.QueryEscape(code), http.StatusFound)
			return
		}
		http.Redirect(w, r, "/login?error="+url.QueryEscape(code), http.StatusFound)
	}
	if q.Get("openid.mode") != "id_res" {
		redirectErr("oidc_denied")
		return
	}
	enabled, err := store.GetOr(ctx, c.d.Store.Settings, SettingSteamLoginEnabled, false)
	if err != nil || !enabled {
		redirectErr("steam_disabled")
		return
	}
	claimedID := strings.TrimSpace(q.Get("openid.claimed_id"))
	m := steamClaimedIDRe.FindStringSubmatch(claimedID)
	if len(m) != 2 {
		c.d.Log.WarnContext(ctx, "steam openid: invalid claimed_id", slog.String("claimed_id", claimedID))
		redirectErr("oidc_failed")
		return
	}
	steamID := m[1]

	// Verify assertion directly with Steam OpenID endpoint.
	verifyForm := url.Values{}
	for k, vals := range q {
		if strings.HasPrefix(k, "openid.") {
			for _, v := range vals {
				verifyForm.Add(k, v)
			}
		}
	}
	verifyForm.Set("openid.mode", "check_authentication")

	hc := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, steamLoginEndpoint, strings.NewReader(verifyForm.Encode()))
	if err != nil {
		redirectErr("oidc_failed")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		c.d.Log.WarnContext(ctx, "steam openid: verify request failed", slog.Any("err", err))
		redirectErr("oidc_failed")
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "is_valid:true") {
		c.d.Log.WarnContext(ctx, "steam openid: assertion rejected", slog.Int("status", resp.StatusCode))
		redirectErr("oidc_failed")
		return
	}

	if st.purpose == "link" {
		err := c.d.Store.Users.SetSteam(ctx, st.userID, steamID, "")
		if errors.Is(err, store.ErrConflict) {
			redirectErr("steam_already_linked")
			return
		}
		if err != nil {
			redirectErr("oidc_failed")
			return
		}
		c.audit(ctx, r, "user.steam_link", "user", strconv.FormatInt(st.userID, 10), map[string]any{"steam_id": steamID})
		http.Redirect(w, r, "/my/profile?tab=connections&linked=Steam", http.StatusFound)
		return
	}

	user, err := c.d.Store.Users.GetBySteamID(ctx, steamID)
	if errors.Is(err, store.ErrNotFound) {
		c.record(ctx, r, loginlog.Event{Method: "steam", UsernameAttempted: steamID, FailureReason: "unknown_user"})
		redirectErr("steam_not_linked")
		return
	}
	if err != nil {
		redirectErr("oidc_failed")
		return
	}
	if !user.CanSignIn() {
		c.record(ctx, r, loginlog.Event{UserID: &user.ID, Method: "steam", UsernameAttempted: user.Username, FailureReason: "disabled"})
		redirectErr("user_disabled")
		return
	}
	if !c.skip2FAForSocial(ctx) {
		enrolled, err := c.totp.enrolled(ctx, user.ID)
		if err != nil {
			redirectErr("oidc_failed")
			return
		}
		if enrolled {
			if _, _, err := c.sess.create(ctx, w, r, user, true); err != nil {
				redirectErr("oidc_failed")
				return
			}
			http.Redirect(w, r, "/login?mfa=1", http.StatusFound)
			return
		}
		need, err := c.emailFactorRequired(r, user)
		if err != nil {
			redirectErr("oidc_failed")
			return
		}
		if need {
			if err := c.mail.SendLoginCode(ctx, user, httpx.ClientIPString(r)); err != nil {
				redirectErr("oidc_failed")
				return
			}
			if _, _, err := c.sess.create(ctx, w, r, user, true); err != nil {
				redirectErr("oidc_failed")
				return
			}
			http.Redirect(w, r, "/login?mfa=email", http.StatusFound)
			return
		}
	}
	if _, _, err := c.sess.create(ctx, w, r, user, false); err != nil {
		redirectErr("oidc_failed")
		return
	}
	c.d.Telemetry.Login(metrics.SurfacePanel, metrics.MethodOther, metrics.ResultSuccess)
	c.record(ctx, r, loginlog.Event{UserID: &user.ID, Method: "steam", UsernameAttempted: user.Username})
	http.Redirect(w, r, "/", http.StatusFound)
}

func (c *authCore) handleUnlinkMySteam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	if err := c.d.Store.Users.SetSteam(ctx, s.User.ID, "", ""); err != nil {
		internalError(w)
		return
	}
	c.audit(ctx, r, "user.steam_unlink", "user", strconv.FormatInt(s.User.ID, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *resources) handleUnlinkUserSteam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := a.loadUser(w, r)
	if u == nil {
		return
	}
	if err := a.d.Store.Users.SetSteam(ctx, u.ID, "", ""); err != nil {
		a.writeStoreErr(w, r, "unlink steam", err)
		return
	}
	a.audit(ctx, r, "user.steam_unlink", "user", idStr(u.ID), map[string]any{"username": u.Username})
	w.WriteHeader(http.StatusNoContent)
}
