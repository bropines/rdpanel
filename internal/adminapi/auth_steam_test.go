package adminapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bropines/rdpanel/internal/store"
)

func TestSteamOpenIDLoginFlow(t *testing.T) {
	const steamID = "76561198012345678"
	valid := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST check_authentication, got %s", r.Method)
		}
		_ = r.ParseForm()
		if r.FormValue("openid.mode") != "check_authentication" {
			t.Errorf("expected check_authentication, got %q", r.FormValue("openid.mode"))
		}
		if valid {
			_, _ = w.Write([]byte("ns:http://specs.openid.net/auth/2.0\nis_valid:true\n"))
		} else {
			_, _ = w.Write([]byte("ns:http://specs.openid.net/auth/2.0\nis_valid:false\n"))
		}
	}))
	defer srv.Close()

	oldEP := steamLoginEndpoint
	steamLoginEndpoint = srv.URL
	t.Cleanup(func() { steamLoginEndpoint = oldEP })

	e := newREnv(t, false)
	aliceC, alice := e.login("alice", store.RoleUser)
	anon := e.client()

	// Disabled by default.
	if code, m, _ := anon.do("POST", "/auth/steam/start", nil); code != 409 || errCode(m) != "steam_disabled" {
		t.Fatalf("expected 409 steam_disabled, got %d %v", code, m)
	}

	// Enable Steam sign-in.
	if code, m, _ := e.admin.do("PATCH", "/settings", map[string]any{"auth": map[string]any{"steam_login_enabled": true}}); code != 200 {
		t.Fatalf("enable steam: %d %v", code, m)
	}
	if code, prov, _ := anon.do("GET", "/auth/providers", nil); code != 200 || prov["steam"] != true {
		t.Fatalf("providers steam: %d %v", code, prov)
	}

	// Link Steam to alice.
	code, startLink, _ := aliceC.do("POST", "/me/steam/start", nil)
	if code != 200 {
		t.Fatalf("link start: %d %v", code, startLink)
	}
	lu, _ := url.Parse(startLink["auth_url"].(string))
	retTo, _ := url.Parse(lu.Query().Get("openid.return_to"))
	cbURL := retTo.Path + "?" + retTo.RawQuery + "&openid.mode=id_res&openid.claimed_id=" + url.QueryEscape("https://steamcommunity.com/openid/id/"+steamID)
	req := httptest.NewRequest(http.MethodGet, cbURL, nil)
	rec := httptest.NewRecorder()
	e.srv.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/my/profile?tab=connections&linked=Steam" {
		t.Fatalf("link callback: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	got, err := e.st.Users.GetBySteamID(t.Context(), steamID)
	if err != nil || got.ID != alice.ID {
		t.Fatalf("expected steam linked to alice, got %v %v", got, err)
	}

	// Login with invalid assertion is rejected.
	valid = false
	code, startBad, _ := anon.do("POST", "/auth/steam/start", nil)
	if code != 200 {
		t.Fatalf("bad login start: %d", code)
	}
	bu, _ := url.Parse(startBad["auth_url"].(string))
	bret, _ := url.Parse(bu.Query().Get("openid.return_to"))
	breq := httptest.NewRequest(http.MethodGet, bret.Path+"?"+bret.RawQuery+"&openid.mode=id_res&openid.claimed_id="+url.QueryEscape("https://steamcommunity.com/openid/id/"+steamID), nil)
	brec := httptest.NewRecorder()
	e.srv.Config.Handler.ServeHTTP(brec, breq)
	if brec.Header().Get("Location") != "/login?error=oidc_failed" {
		t.Fatalf("expected oidc_failed for invalid assertion, got %q", brec.Header().Get("Location"))
	}

	// Login with valid assertion succeeds and sets session cookie.
	valid = true
	code, startOK, _ := anon.do("POST", "/auth/steam/start", nil)
	if code != 200 {
		t.Fatalf("login start: %d", code)
	}
	ou, _ := url.Parse(startOK["auth_url"].(string))
	oret, _ := url.Parse(ou.Query().Get("openid.return_to"))
	oreq := httptest.NewRequest(http.MethodGet, oret.Path+"?"+oret.RawQuery+"&openid.mode=id_res&openid.claimed_id="+url.QueryEscape("https://steamcommunity.com/openid/id/"+steamID), nil)
	orec := httptest.NewRecorder()
	e.srv.Config.Handler.ServeHTTP(orec, oreq)
	if orec.Code != http.StatusFound || orec.Header().Get("Location") != "/" {
		t.Fatalf("login callback: %d %q", orec.Code, orec.Header().Get("Location"))
	}
	if !strings.Contains(strings.Join(orec.Header().Values("Set-Cookie"), ";"), "rdpanel_session=") {
		t.Fatalf("expected session cookie, got %v", orec.Header().Values("Set-Cookie"))
	}

	// Unlink Steam.
	if code, _, _ := aliceC.do("DELETE", "/me/steam", nil); code != 204 {
		t.Fatalf("unlink steam: %d", code)
	}
	if _, err := e.st.Users.GetBySteamID(t.Context(), steamID); err != store.ErrNotFound {
		t.Fatalf("expected ErrNotFound after unlink, got %v", err)
	}
}
