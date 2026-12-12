package oidc

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResultPage(t *testing.T) {
	s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	cases := []struct {
		name, lang    string
		failure       *flowError
		status        int
		want, notWant []string
	}{
		{"success en", "en-US,en;q=0.9", nil, 200,
			[]string{`lang="en"`, "Signed in", `href="rustdesk://"`, "Return to RustDesk"}, []string{"<script"}},
		{"success ru", "ru-RU,ru;q=0.9,en;q=0.8", nil, 200,
			[]string{`lang="ru"`, "Вход выполнен", "Вернуться в RustDesk"}, nil},
		{"success de", "de-DE,de;q=0.9,en;q=0.8", nil, 200,
			[]string{`lang="de"`, "Angemeldet", "Zurück zu RustDesk"}, nil},
		{"success zh", "zh-CN,zh;q=0.9,en;q=0.8", nil, 200,
			[]string{`lang="zh-Hans"`, "登录成功", "返回 RustDesk"}, nil},
		{"failure zh", "zh-CN", errExpired, 400,
			[]string{"登录失败", "登录链接已过期"}, []string{errExpired.Msg}},
		{"failure de", "de", &flowError{"example", "nope"}, 400,
			[]string{`lang="de"`, "Anmeldung fehlgeschlagen", "nope"}, nil},
		{"unsupported language falls back to en", "fr-FR,fr;q=0.9", nil, 200,
			[]string{`lang="en"`, "Signed in"}, nil},
		{"failure escapes message", "en", &flowError{"example", `<img src=x onerror=alert(1)>`}, 400,
			[]string{"Sign-in failed", "&lt;img src=x onerror=alert(1)&gt;"}, []string{"<img"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/oidc/callback", nil)
			r.Header.Set("Accept-Language", c.lang)
			w := httptest.NewRecorder()
			s.page(w, r, c.status, c.failure)
			body := w.Body.String()
			if w.Code != c.status || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d cache %q", w.Code, w.Header().Get("Cache-Control"))
			}
			for _, x := range c.want {
				if !strings.Contains(body, x) {
					t.Errorf("missing %q", x)
				}
			}
			for _, x := range c.notWant {
				if strings.Contains(body, x) {
					t.Errorf("unexpected %q", x)
				}
			}
		})
	}
}

// TestPageLangsComplete: every language of the client sign-in pages has all
// strings, and Accept-Language picks it.
func TestPageLangsComplete(t *testing.T) {
	for code, l := range pageLangs {
		for name, v := range map[string]string{
			"result.Lang": l.result.Lang, "result.Title": l.result.Title, "result.Body": l.result.Body,
			"result.Button": l.result.Button, "result.Hint": l.result.Hint, "failTitle": l.failTitle, "failHint": l.failHint,
			"confirm.Lang": l.confirm.Lang, "confirm.Title": l.confirm.Title, "confirm.Intro": l.confirm.Intro,
			"confirm.AccountLabel": l.confirm.AccountLabel, "confirm.DeviceLabel": l.confirm.DeviceLabel,
			"confirm.IDLabel": l.confirm.IDLabel, "confirm.CodeLabel": l.confirm.CodeLabel,
			"confirm.Approve": l.confirm.Approve, "confirm.Cancel": l.confirm.Cancel,
		} {
			if v == "" {
				t.Errorf("%s: %s is empty", code, name)
			}
		}
		if !(l.result.Lang == code || strings.HasPrefix(l.result.Lang, code+"-")) || l.confirm.Lang != l.result.Lang {
			t.Errorf("%s: Lang = %q/%q", code, l.result.Lang, l.confirm.Lang)
		}
		if strings.Count(l.confirmHint, "%d") != 1 {
			t.Errorf("%s: confirmHint needs one %%d: %q", code, l.confirmHint)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Language", "xx-YY, "+code+"-ZZ;q=0.8")
		if got := preferredLang(r); got != code {
			t.Errorf("Accept-Language %s-ZZ picked %q", code, got)
		}
	}
}
