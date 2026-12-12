package oidc

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/bropines/rdpanel/internal/store"
)

// resultPage is the page the browser shows at the end of a RustDesk client
// OIDC login (the client itself learns the result by polling auth-query).
// It is static: no scripts (the panel CSP forbids inline scripts), inline
// styles only, light/dark from prefers-color-scheme.
var resultPage = template.Must(template.New("result").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>{{.Title}}</title>
<style>
:root{--bg:#f6f7f9;--card:#fff;--fg:#0f172a;--muted:#64748b;--border:#e2e8f0;--ok:#16a34a;--err:#dc2626;--btn:#2563eb;--btnfg:#fff}
@media (prefers-color-scheme:dark){:root{--bg:#09090b;--card:#111113;--fg:#f4f4f5;--muted:#a1a1aa;--border:#27272a;--ok:#22c55e;--err:#ef4444;--btn:#3b82f6}}
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;display:flex;align-items:center;justify-content:center;padding:16px;background:var(--bg);color:var(--fg);
font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif}
.card{width:100%;max-width:420px;background:var(--card);border:1px solid var(--border);border-radius:16px;padding:32px 28px;text-align:center;box-shadow:0 10px 30px rgba(0,0,0,.08)}
.icon{width:56px;height:56px;margin:0 auto 16px;border-radius:50%;display:flex;align-items:center;justify-content:center;background:color-mix(in srgb,var(--c) 14%,transparent);color:var(--c)}
.ok{--c:var(--ok)}.err{--c:var(--err)}
h1{font-size:20px;margin:0 0 8px}
p{margin:0 0 20px;color:var(--muted)}
.btn{display:inline-block;padding:10px 18px;border-radius:10px;background:var(--btn);color:var(--btnfg);text-decoration:none;font-weight:600}
.btn:focus-visible{outline:2px solid var(--btn);outline-offset:3px}
.hint{margin:16px 0 0;font-size:13px}
.brand{margin-top:24px;font-size:12px;color:var(--muted)}
</style>
</head>
<body>
<main class="card">
  <div class="icon {{if .OK}}ok{{else}}err{{end}}" aria-hidden="true">
    {{if .OK}}<svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="M20 6 9 17l-5-5"/></svg>
    {{else}}<svg width="28" height="28" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="M18 6 6 18M6 6l12 12"/></svg>{{end}}
  </div>
  <h1>{{.Title}}</h1>
  <p>{{.Body}}</p>
  <a class="btn" href="rustdesk://">{{.Button}}</a>
  <p class="hint">{{.Hint}}</p>
  <div class="brand">RD Panel</div>
</main>
</body>
</html>
`))

type resultPageData struct {
	Lang, Title, Body, Button, Hint string
	OK                              bool
}

// preferredLang returns the first language in Accept-Language that has
// pageLangs strings ("en" when none has).
func preferredLang(r *http.Request) string {
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		if i := strings.IndexAny(tag, "-_"); i > 0 {
			tag = tag[:i]
		}
		if _, ok := pageLangs[tag]; ok {
			return tag
		}
	}
	return "en"
}

// pageLang holds the strings of the client sign-in pages in one language.
type pageLang struct {
	result              resultPageData
	failTitle, failHint string
	confirm             confirmPageData
	// confirmHint is a format string taking the minutes left.
	confirmHint string
	errors      map[string]string
}

// pageLangs: the result page (success, and the title and hint on failure)
// and the sign-in confirmation page per language. A new language is one
// more entry here.
var pageLangs = map[string]pageLang{
	"en": {
		result: resultPageData{Lang: "en", Title: "Signed in", Body: "You are signed in to RustDesk.",
			Button: "Return to RustDesk", Hint: "You can close this tab."},
		failTitle: "Sign-in failed", failHint: "Go back to RustDesk and try again.",
		confirm: confirmPageData{Lang: "en", Title: "Sign in to RustDesk?",
			Intro:        "A RustDesk client asked to sign in with your account. Continue only if you started this sign-in on this device yourself.",
			AccountLabel: "Account", DeviceLabel: "Device", IDLabel: "RustDesk ID",
			CodeLabel: "Code from your authenticator app", Approve: "Sign in", Cancel: "Cancel"},
		confirmHint: "If you did not start this, cancel. This request expires in %d min.",
	},
	"ru": {
		result: resultPageData{Lang: "ru", Title: "Вход выполнен", Body: "Вы вошли в RustDesk.",
			Button: "Вернуться в RustDesk", Hint: "Эту вкладку можно закрыть."},
		failTitle: "Не удалось войти", failHint: "Вернитесь в RustDesk и попробуйте ещё раз.",
		confirm: confirmPageData{Lang: "ru", Title: "Войти в RustDesk?",
			Intro:        "Клиент RustDesk просит войти под вашим аккаунтом. Продолжайте, только если вы сами начали вход на этом устройстве.",
			AccountLabel: "Аккаунт", DeviceLabel: "Устройство", IDLabel: "RustDesk ID",
			CodeLabel: "Код из приложения-аутентификатора", Approve: "Войти", Cancel: "Отмена"},
		confirmHint: "Если это были не вы, нажмите «Отмена». Запрос действует ещё %d мин.",
	},
	"de": {
		result: resultPageData{Lang: "de", Title: "Angemeldet", Body: "Sie sind bei RustDesk angemeldet.",
			Button: "Zurück zu RustDesk", Hint: "Sie können diesen Tab schließen."},
		failTitle: "Anmeldung fehlgeschlagen", failHint: "Kehren Sie zu RustDesk zurück und versuchen Sie es erneut.",
		confirm: confirmPageData{Lang: "de", Title: "Bei RustDesk anmelden?",
			Intro:        "Ein RustDesk-Client möchte sich mit Ihrem Konto anmelden. Fahren Sie nur fort, wenn Sie diese Anmeldung auf diesem Gerät selbst gestartet haben.",
			AccountLabel: "Konto", DeviceLabel: "Gerät", IDLabel: "RustDesk-ID",
			CodeLabel: "Code aus Ihrer Authenticator-App", Approve: "Anmelden", Cancel: "Abbrechen"},
		confirmHint: "Wenn Sie das nicht waren, brechen Sie ab. Diese Anfrage läuft in %d Min. ab.",
	},
	"zh": {
		result: resultPageData{Lang: "zh-Hans", Title: "登录成功", Body: "您已登录 RustDesk。",
			Button: "返回 RustDesk", Hint: "您可以关闭此标签页。"},
		failTitle: "登录失败", failHint: "请返回 RustDesk 后重试。",
		confirm: confirmPageData{Lang: "zh-Hans", Title: "登录 RustDesk？",
			Intro:        "有一个 RustDesk 客户端请求使用您的账户登录。请仅在您本人从该设备发起登录时继续。",
			AccountLabel: "账户", DeviceLabel: "设备", IDLabel: "RustDesk ID",
			CodeLabel: "身份验证应用中的验证码", Approve: "登录", Cancel: "取消"},
		confirmHint: "如果您没有发起此请求，请取消。请求将在 %d 分钟后失效。",
		errors: map[string]string{
			"expired":          "登录链接已过期或已被使用，请重新发起登录。",
			"denied":           "登录已在身份提供商处取消或被拒绝。",
			"failed":           "无法通过身份提供商登录。",
			"no_account":       "此身份尚未关联账户。请登录面板，在个人资料与安全中关联身份，或联系管理员。",
			"disabled":         "此账户已被禁用。",
			"ambiguous":        "多个账户使用同一邮箱地址，请联系管理员关联您的身份。",
			"already_linked":   "此身份已关联其他账户，或您的账户已关联此提供商的其他身份。",
			"session_mismatch": "登录从另一个浏览器发起，请重新开始。",
			"email_unverified": "面板中已有账户使用此邮箱，但尚未验证。请登录面板后在个人资料与安全中关联身份，或联系管理员验证邮箱。",
			"cancelled":        "登录已取消。",
			"email_factor":     "此账户需要邮箱验证码。RustDesk 无法在通过身份提供商登录后输入该验证码，请在 RustDesk 中改用密码登录。",
			"code_invalid":     "验证码无效。",
			"rate_limited":     "尝试次数过多，请等待几分钟后重试。",
		},
	},
}

func (l pageLang) errorMessage(failure *flowError) string {
	if failure == nil {
		return ""
	}
	if msg := l.errors[failure.Code]; msg != "" {
		return msg
	}
	return failure.Msg
}

// page renders the client-login result page. A nil failure means success.
func (s *Service) page(w http.ResponseWriter, r *http.Request, status int, failure *flowError) {
	l := pageLangs[preferredLang(r)]
	d := l.result
	d.OK = failure == nil
	if failure != nil {
		d.Body = l.errorMessage(failure)
		d.Title, d.Hint = l.failTitle, l.failHint
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Language", d.Lang)
	w.WriteHeader(status)
	if err := resultPage.Execute(w, d); err != nil {
		s.log.WarnContext(r.Context(), "oidc: render result page", "err", err)
	}
}

// confirmPageTmpl asks the person who just signed in at the IdP to confirm a
// RustDesk client sign-in, naming the device that asked for it, and takes the
// TOTP code when the account has one. Same look as resultPage; no scripts.
var confirmPageTmpl = template.Must(template.New("confirm").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>{{.Title}}</title>
<style>
:root{--bg:#f6f7f9;--card:#fff;--fg:#0f172a;--muted:#64748b;--border:#e2e8f0;--err:#dc2626;--btn:#2563eb;--btnfg:#fff;--field:#fff}
@media (prefers-color-scheme:dark){:root{--bg:#09090b;--card:#111113;--fg:#f4f4f5;--muted:#a1a1aa;--border:#27272a;--err:#ef4444;--btn:#3b82f6;--field:#18181b}}
*{box-sizing:border-box}
html,body{height:100%}
body{margin:0;display:flex;align-items:center;justify-content:center;padding:16px;background:var(--bg);color:var(--fg);
font:15px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif}
.card{width:100%;max-width:440px;background:var(--card);border:1px solid var(--border);border-radius:16px;padding:28px;box-shadow:0 10px 30px rgba(0,0,0,.08)}
h1{font-size:20px;margin:0 0 8px}
p{margin:0 0 16px;color:var(--muted)}
dl{display:grid;grid-template-columns:auto 1fr;gap:6px 14px;margin:0 0 18px;padding:14px;border:1px solid var(--border);border-radius:12px}
dt{color:var(--muted)}dd{margin:0;font-weight:600;overflow-wrap:anywhere}
label{display:block;font-weight:600;margin:0 0 6px}
input[type=text]{width:100%;padding:10px 12px;border:1px solid var(--border);border-radius:10px;background:var(--field);color:var(--fg);font:inherit;letter-spacing:.15em;margin:0 0 16px}
.err{color:var(--err);margin:0 0 14px}
.row{display:flex;gap:10px;flex-wrap:wrap}
button{flex:1;min-width:140px;padding:10px 18px;border-radius:10px;border:1px solid var(--border);background:transparent;color:var(--fg);font:inherit;font-weight:600;cursor:pointer}
button.primary{background:var(--btn);border-color:var(--btn);color:var(--btnfg)}
button:focus-visible,input:focus-visible{outline:2px solid var(--btn);outline-offset:2px}
.hint{margin:16px 0 0;font-size:13px}
.brand{margin-top:20px;font-size:12px;color:var(--muted);text-align:center}
</style>
</head>
<body>
<main class="card">
  <h1>{{.Title}}</h1>
  <p>{{.Intro}}</p>
  <dl>
    <dt>{{.AccountLabel}}</dt><dd>{{.Account}}</dd>
    <dt>{{.DeviceLabel}}</dt><dd>{{.Device}}</dd>
    <dt>{{.IDLabel}}</dt><dd>{{.DeviceID}}</dd>
  </dl>
  <form method="post" action="{{.Action}}">
    <input type="hidden" name="token" value="{{.Token}}">
    {{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
    {{if .NeedCode}}<label for="code">{{.CodeLabel}}</label>
    <input type="text" id="code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="64" required autofocus>{{end}}
    <div class="row">
      <button class="primary" type="submit" name="action" value="approve">{{.Approve}}</button>
      <button type="submit" name="action" value="cancel" formnovalidate>{{.Cancel}}</button>
    </div>
  </form>
  <p class="hint">{{.Hint}}</p>
  <div class="brand">RD Panel</div>
</main>
</body>
</html>
`))

type confirmPageData struct {
	Lang, Title, Intro, AccountLabel, Account, DeviceLabel, Device, IDLabel, DeviceID string
	CodeLabel, Approve, Cancel, Hint, Action, Token, Error                            string
	NeedCode                                                                          bool
}

// confirmPage renders the confirmation of a client sign-in for st.
func (s *Service) confirmPage(w http.ResponseWriter, r *http.Request, status int, st *store.OAuthState, user *store.User,
	token string, needCode bool, failure *flowError) {
	device := st.DeviceName
	if device == "" {
		device = "—"
	}
	if st.DeviceOS != "" {
		device += " (" + st.DeviceOS + ")"
	}
	account := user.Username
	if user.DisplayName != "" && user.DisplayName != user.Username {
		account = user.DisplayName + " (" + user.Username + ")"
	}
	mins := confirmExpiry(st, s.now())
	l := pageLangs[preferredLang(r)]
	d := l.confirm
	d.Hint = fmt.Sprintf(l.confirmHint, mins)
	d.Account, d.Device, d.DeviceID = account, device, st.DeviceRustdeskID
	d.Action, d.Token, d.NeedCode, d.Error = s.publicURL+ConfirmPath, token, needCode, l.errorMessage(failure)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Language", d.Lang)
	w.WriteHeader(status)
	if err := confirmPageTmpl.Execute(w, d); err != nil {
		s.log.WarnContext(r.Context(), "oidc: render confirmation page", "err", err)
	}
}
