package adminapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/loginlog"
	"github.com/bropines/rdpanel/internal/metrics"
	"github.com/bropines/rdpanel/internal/store"
	"github.com/bropines/rdpanel/internal/telegram"
)

const (
	mfaMethodTelegram       = "telegram"
	tgBotChallengeTTL       = 3 * time.Minute
	tgMFACodeTTL            = 5 * time.Minute
	tgMFAResendCooldown     = 30 * time.Second
	tgMFAMaxAttempts        = 5
	tgBotPollTimeoutSeconds = 15
)

var tgRuntimes sync.Map // *store.Store -> *tgAuthRuntime

func getTGRuntime(d Deps) *tgAuthRuntime {
	if d.Store == nil {
		return newTGRuntime(d)
	}
	if v, ok := tgRuntimes.Load(d.Store); ok {
		return v.(*tgAuthRuntime)
	}
	rt := newTGRuntime(d)
	actual, _ := tgRuntimes.LoadOrStore(d.Store, rt)
	return actual.(*tgAuthRuntime)
}

type tgAuthRuntime struct {
	d Deps

	mu            sync.Mutex
	challenges    map[string]*tgBotChallenge // keyed by challengeID
	byStartToken  map[string]string          // startToken -> challengeID
	pollerRunning bool
	updateOffset  int64

	mfaMu    sync.Mutex
	mfaCodes map[int64]*tgMFACodeEntry
}

type tgBotChallenge struct {
	id         string
	startToken string
	purpose    string // "login" or "link"
	userID     int64  // set for "link"
	expiresAt  time.Time
	confirmed  bool
	tgUser     telegram.TGUser
}

type tgMFACodeEntry struct {
	hash      [32]byte
	expiresAt time.Time
	sentAt    time.Time
	attempts  int
}

func newTGRuntime(d Deps) *tgAuthRuntime {
	return &tgAuthRuntime{
		d:            d,
		challenges:   make(map[string]*tgBotChallenge),
		byStartToken: make(map[string]string),
		mfaCodes:     make(map[int64]*tgMFACodeEntry),
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomStartToken() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomSixDigits() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	n := (uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])) % 1000000
	return fmt.Sprintf("%06d", n), nil
}

type tgBotStartDTO struct {
	ChallengeID string `json:"challenge_id"`
	BotUsername string `json:"bot_username"`
	BotURL      string `json:"bot_url"`
	TGURL       string `json:"tg_url"`
	ExpiresIn   int    `json:"expires_in"`
}

// TelegramBotClient is an optional extension of TelegramSender for bot login.
type TelegramBotClient interface {
	TelegramSender
	GetMe(ctx context.Context, token string) (telegram.BotInfo, error)
	GetUpdates(ctx context.Context, token string, offset int64, timeoutSec int) ([]telegram.Update, error)
}

func (rt *tgAuthRuntime) botClient() (TelegramBotClient, bool) {
	if rt.d.Telegram == nil {
		return nil, false
	}
	bc, ok := rt.d.Telegram.(TelegramBotClient)
	return bc, ok
}

func (rt *tgAuthRuntime) startChallenge(ctx context.Context, token, purpose string, userID int64) (tgBotStartDTO, error) {
	bc, ok := rt.botClient()
	if !ok {
		return tgBotStartDTO{}, errors.New("telegram bot client unavailable")
	}
	me, err := bc.GetMe(ctx, token)
	if err != nil {
		return tgBotStartDTO{}, err
	}
	if me.Username == "" {
		return tgBotStartDTO{}, errors.New("telegram bot has no username")
	}
	cid, err := randomHex(16)
	if err != nil {
		return tgBotStartDTO{}, err
	}
	st, err := randomStartToken()
	if err != nil {
		return tgBotStartDTO{}, err
	}
	now := time.Now()

	rt.mu.Lock()
	rt.pruneLocked(now)
	rt.challenges[cid] = &tgBotChallenge{
		id:         cid,
		startToken: st,
		purpose:    purpose,
		userID:     userID,
		expiresAt:  now.Add(tgBotChallengeTTL),
	}
	rt.byStartToken[st] = cid
	startPoller := !rt.pollerRunning
	if startPoller {
		rt.pollerRunning = true
	}
	rt.mu.Unlock()

	if startPoller {
		go rt.runPoller()
	}

	return tgBotStartDTO{
		ChallengeID: cid,
		BotUsername: me.Username,
		BotURL:      "https://t.me/" + me.Username + "?start=" + st,
		TGURL:       "tg://resolve?domain=" + me.Username + "&start=" + st,
		ExpiresIn:   int(tgBotChallengeTTL.Seconds()),
	}, nil
}

func (rt *tgAuthRuntime) pruneLocked(now time.Time) {
	for cid, ch := range rt.challenges {
		if now.After(ch.expiresAt) {
			delete(rt.byStartToken, ch.startToken)
			delete(rt.challenges, cid)
		}
	}
}

func (rt *tgAuthRuntime) runPoller() {
	defer func() {
		rt.mu.Lock()
		rt.pollerRunning = false
		rt.mu.Unlock()
	}()

	for {
		rt.mu.Lock()
		rt.pruneLocked(time.Now())
		if len(rt.challenges) == 0 {
			rt.mu.Unlock()
			return
		}
		offset := rt.updateOffset
		rt.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), (tgBotPollTimeoutSeconds+15)*time.Second)
		token, _, _ := rt.d.rt().Telegram(ctx)
		bc, ok := rt.botClient()
		if token == "" || !ok {
			cancel()
			return
		}
		updates, err := bc.GetUpdates(ctx, token, offset, tgBotPollTimeoutSeconds)
		cancel()
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}

		var maxID int64
		for _, u := range updates {
			if u.UpdateID >= maxID {
				maxID = u.UpdateID + 1
			}
			rt.handleUpdate(token, u)
		}
		if maxID > 0 {
			rt.mu.Lock()
			if maxID > rt.updateOffset {
				rt.updateOffset = maxID
			}
			rt.mu.Unlock()
		}
	}
}

func (rt *tgAuthRuntime) handleUpdate(token string, u telegram.Update) {
	msg := u.Message
	if msg == nil || msg.From == nil || msg.Chat.Type != "private" {
		return
	}
	text := strings.TrimSpace(msg.Text)
	if !strings.HasPrefix(text, "/start") {
		return
	}
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return
	}
	arg := strings.TrimSpace(fields[1])
	if arg == "" {
		return
	}

	now := time.Now()
	rt.mu.Lock()
	rt.pruneLocked(now)
	cid, ok := rt.byStartToken[arg]
	var matched *tgBotChallenge
	if ok {
		if ch := rt.challenges[cid]; ch != nil && !ch.confirmed && !now.After(ch.expiresAt) {
			ch.confirmed = true
			ch.tgUser = *msg.From
			delete(rt.byStartToken, arg)
			matched = ch
		}
	}
	rt.mu.Unlock()

	if matched != nil && rt.d.Telegram != nil {
		reply := "RD Panel: sign-in confirmed. You can return to your browser."
		if matched.purpose == "link" {
			reply = "RD Panel: Telegram account linked. You can return to your browser."
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = rt.d.Telegram.Send(ctx, token, strconv.FormatInt(msg.Chat.ID, 10), "", reply)
		cancel()
	}
}

func (rt *tgAuthRuntime) pollChallenge(cid, purpose string, userID int64) (status string, tgUser telegram.TGUser) {
	now := time.Now()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.pruneLocked(now)
	ch, ok := rt.challenges[cid]
	if !ok || ch.purpose != purpose || (purpose == "link" && ch.userID != userID) {
		return "expired", telegram.TGUser{}
	}
	if !ch.confirmed {
		return "pending", telegram.TGUser{}
	}
	u := ch.tgUser
	delete(rt.byStartToken, ch.startToken)
	delete(rt.challenges, cid)
	return "confirmed", u
}

var errTGMFACooldown = errors.New("telegram 2fa cooldown")

func (rt *tgAuthRuntime) sendMFACode(ctx context.Context, token string, user *store.User) error {
	if rt.d.Telegram == nil || token == "" || user.TelegramID == "" {
		return errors.New("telegram 2fa not available")
	}
	now := time.Now()
	rt.mfaMu.Lock()
	if cur := rt.mfaCodes[user.ID]; cur != nil && now.Sub(cur.sentAt) < tgMFAResendCooldown && now.Before(cur.expiresAt) {
		rt.mfaMu.Unlock()
		return errTGMFACooldown
	}
	rt.mfaMu.Unlock()

	code, err := randomSixDigits()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(code))
	msg := fmt.Sprintf("RD Panel verification code: %s\nValid for 5 minutes. Do not share this code.", code)
	if err := rt.d.Telegram.Send(ctx, token, user.TelegramID, "", msg); err != nil {
		return err
	}

	rt.mfaMu.Lock()
	rt.mfaCodes[user.ID] = &tgMFACodeEntry{
		hash:      sum,
		expiresAt: now.Add(tgMFACodeTTL),
		sentAt:    now,
	}
	rt.mfaMu.Unlock()
	return nil
}

func (rt *tgAuthRuntime) verifyMFACode(userID int64, code string) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	sum := sha256.Sum256([]byte(code))
	now := time.Now()

	rt.mfaMu.Lock()
	defer rt.mfaMu.Unlock()
	cur := rt.mfaCodes[userID]
	if cur == nil || now.After(cur.expiresAt) {
		delete(rt.mfaCodes, userID)
		return false
	}
	if subtle.ConstantTimeCompare(cur.hash[:], sum[:]) == 1 {
		delete(rt.mfaCodes, userID)
		return true
	}
	cur.attempts++
	if cur.attempts >= tgMFAMaxAttempts {
		delete(rt.mfaCodes, userID)
	}
	return false
}

func loginTelegramHint(u *store.User) string {
	if u.TelegramUsername != "" {
		return "@" + u.TelegramUsername
	}
	return "Telegram"
}

func (c *authCore) telegramFactorRequired(ctx context.Context, u *store.User) bool {
	if !u.TelegramMFAEnabled || u.TelegramID == "" || c.d.Telegram == nil {
		return false
	}
	token, _, _ := c.d.rt().Telegram(ctx)
	return telegramBotID(token) != ""
}

func (c *authCore) handleTelegramBotLoginStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	enabled, err := store.GetOr(ctx, c.d.Store.Settings, SettingTelegramLoginEnabled, false)
	if err != nil {
		internalError(w)
		return
	}
	token, _, _ := c.d.rt().Telegram(ctx)
	if !enabled || telegramBotID(token) == "" || c.d.Telegram == nil {
		httpx.WriteError(w, http.StatusConflict, "telegram_login_disabled", "Telegram login is not enabled")
		return
	}
	ipKey := limitIP + httpx.ClientIPKey(r)
	if ok, wait := c.allow(ipKey); !ok {
		rateLimited(w, wait)
		return
	}
	res, err := getTGRuntime(c.d).startChallenge(ctx, token, "login", 0)
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "telegram_failed", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

type tgBotPollRequest struct {
	ChallengeID string `json:"challenge_id"`
}

func (c *authCore) handleTelegramBotLoginPoll(w http.ResponseWriter, r *http.Request) {
	var req tgBotPollRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ChallengeID) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "validation_failed", "challenge_id is required")
		return
	}
	status, tgUser := getTGRuntime(c.d).pollChallenge(req.ChallengeID, "login", 0)
	if status != "confirmed" {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": status})
		return
	}
	ipKey := limitIP + httpx.ClientIPKey(r)
	c.finishTelegramLogin(w, r, strconv.FormatInt(tgUser.ID, 10), tgUser.Username, ipKey)
}

func (c *authCore) handleTelegramBotLinkStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	token, _, _ := c.d.rt().Telegram(ctx)
	if telegramBotID(token) == "" || c.d.Telegram == nil {
		httpx.WriteError(w, http.StatusConflict, "telegram_not_configured", "Telegram bot token is not configured")
		return
	}
	res, err := getTGRuntime(c.d).startChallenge(ctx, token, "link", s.User.ID)
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "telegram_failed", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (c *authCore) handleTelegramBotLinkPoll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	var req tgBotPollRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ChallengeID) == "" {
		httpx.WriteError(w, http.StatusBadRequest, "validation_failed", "challenge_id is required")
		return
	}
	status, tgUser := getTGRuntime(c.d).pollChallenge(req.ChallengeID, "link", s.User.ID)
	if status != "confirmed" {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": status})
		return
	}
	tgID := strconv.FormatInt(tgUser.ID, 10)
	tgUsername := strings.TrimSpace(tgUser.Username)
	err := c.d.Store.Users.SetTelegram(ctx, s.User.ID, tgID, tgUsername)
	if errors.Is(err, store.ErrConflict) {
		conflict(w, "telegram_already_linked", "this Telegram account is already linked to another user")
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	c.audit(ctx, r, "user.telegram_link", "user", strconv.FormatInt(s.User.ID, 10),
		map[string]any{"telegram_username": tgUsername, "via": "bot"})
	fresh, err := c.d.Store.Users.GetByID(ctx, s.User.ID)
	if err != nil {
		internalError(w)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "linked", "user": NewUserDTO(fresh, s.TOTPEnabled)})
}

type setTelegramMFARequest struct {
	Enabled bool `json:"enabled"`
}

func (c *authCore) handleSetMyTelegramMFA(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	var req setTelegramMFARequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Enabled {
		if s.User.TelegramID == "" {
			conflict(w, "telegram_not_linked", "link a Telegram account first")
			return
		}
		token, _, _ := c.d.rt().Telegram(ctx)
		if telegramBotID(token) == "" || c.d.Telegram == nil {
			conflict(w, "telegram_not_configured", "Telegram bot token is not configured")
			return
		}
	}
	if err := c.d.Store.Users.SetTelegramMFA(ctx, s.User.ID, req.Enabled); err != nil {
		internalError(w)
		return
	}
	c.audit(ctx, r, "user.telegram_mfa", "user", strconv.FormatInt(s.User.ID, 10),
		map[string]any{"enabled": req.Enabled})
	fresh, err := c.d.Store.Users.GetByID(ctx, s.User.ID)
	if err != nil {
		internalError(w)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, NewUserDTO(fresh, s.TOTPEnabled))
}

func (c *authCore) handleMFATelegramSend(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	if s == nil || !s.MFAPending {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "no pending login")
		return
	}
	if s.User.TelegramID == "" || c.d.Telegram == nil {
		conflict(w, "telegram_not_linked", "no Telegram account is linked")
		return
	}
	token, _, _ := c.d.rt().Telegram(ctx)
	if telegramBotID(token) == "" {
		conflict(w, "telegram_not_configured", "Telegram bot token is not configured")
		return
	}
	err := getTGRuntime(c.d).sendMFACode(ctx, token, s.User)
	if errors.Is(err, errTGMFACooldown) {
		rateLimited(w, tgMFAResendCooldown)
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, "telegram_failed", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"telegram_hint": loginTelegramHint(s.User)})
}

func (c *authCore) finishTelegramLogin(w http.ResponseWriter, r *http.Request, tgID, tgUsername, ipKey string) {
	ctx := r.Context()
	user, err := c.d.Store.Users.GetByTelegramID(ctx, tgID)
	if errors.Is(err, store.ErrNotFound) {
		c.fail(ipKey)
		c.record(ctx, r, loginlog.Event{Method: "telegram", UsernameAttempted: tgUsername, FailureReason: "unknown_user"})
		httpx.WriteError(w, http.StatusUnauthorized, "telegram_not_linked", "no user is linked to this Telegram account")
		return
	}
	if err != nil {
		internalError(w)
		return
	}
	if !user.CanSignIn() {
		c.fail(ipKey, userKey(user.Username))
		c.record(ctx, r, loginlog.Event{UserID: &user.ID, Method: "telegram", UsernameAttempted: user.Username, FailureReason: "disabled"})
		httpx.WriteError(w, http.StatusForbidden, "user_disabled", "account is disabled")
		return
	}

	if !c.skip2FAForSocial(ctx) {
		enrolled, err := c.totp.enrolled(ctx, user.ID)
		if err != nil {
			internalError(w)
			return
		}
		if enrolled {
			if _, _, err := c.sess.create(ctx, w, r, user, true); err != nil {
				internalError(w)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, loginResponse{MFARequired: true, MFAMethods: c.mfaMethods(ctx, user.ID)})
			return
		}
		need, err := c.emailFactorRequired(r, user)
		if err != nil {
			internalError(w)
			return
		}
		if need {
			if err := c.mail.SendLoginCode(ctx, user, httpx.ClientIPString(r)); err != nil {
				c.writeMailError(w, r, err)
				return
			}
			if _, _, err := c.sess.create(ctx, w, r, user, true); err != nil {
				internalError(w)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, loginResponse{MFARequired: true, MFAMethods: []string{mfaMethodEmail},
				EmailHint: loginEmailHint(user)})
			return
		}
	}

	c.completeLogin(w, r, user, "telegram", metrics.MethodOther, ipKey, userKey(user.Username))
}
