package adminapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/bropines/rdpanel/internal/clientdl"
	"github.com/bropines/rdpanel/internal/store"
)

func TestShareInstallScripts(t *testing.T) {
	e := newShareEnv(t, true)
	e.files.res.Release.Assets = append(e.files.res.Release.Assets,
		clientdl.Asset{ID: "linux-deb-x64", Name: "rustdesk-1.5.0-x86_64.deb", URL: "https://github.com/x.deb", SHA256: "ab12"},
		clientdl.Asset{ID: "linux-rpm-arm64", Name: "rustdesk-1.5.0.aarch64.rpm", URL: "https://github.com/x.rpm"})
	admin, _ := e.as("root", store.RoleAdmin)
	code, link, _ := admin.do(http.MethodPost, "/share-links", map[string]any{"label": "x"})
	want(t, "create", code, 201, link)
	tok := tokenOf(t, link)
	base := "http://panel.test/s/" + tok

	code, ps, resp := e.get("/s/"+tok+"/install.ps1", nil)
	if code != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("ps1: %d %v", code, resp.Header)
	}
	for _, s := range []string{"$self = '" + base + "/install.ps1'", "$dl = '" + base + "/windows'", "$cfg = '", `"$dl/$arch"`, "& $exe --config $cfg | Out-Null", "-Verb RunAs"} {
		if !strings.Contains(ps, s) {
			t.Fatalf("ps1 lacks %q:\n%s", s, ps)
		}
	}
	if strings.Contains(ps, "ice-servers") {
		t.Fatalf("ps1 without ICE servers configured: %s", ps)
	}

	code, sh, _ := e.get("/s/"+tok+"/install.sh", nil)
	if code != 200 || !strings.HasPrefix(sh, "#!/bin/sh\n") || !strings.HasSuffix(sh, "main \"$@\"\n") {
		t.Fatalf("sh: %d\n%s", code, sh)
	}
	for _, s := range []string{
		"linux-deb-x64) echo 'https://github.com/x.deb ab12' ;;",
		"linux-rpm-arm64) echo 'https://github.com/x.rpm ' ;;",
		"macos-arm64) echo 'https://github.com/x.dmg ' ;;",
		`$SUDO "$BIN" --config "$CFG"`,
	} {
		if !strings.Contains(sh, s) {
			t.Fatalf("sh lacks %q:\n%s", s, sh)
		}
	}
	if strings.Contains(sh, "windows-x64") {
		t.Fatalf("sh lists Windows assets:\n%s", sh)
	}

	// Revoked and unknown links fail loudly in the shell that runs them.
	if code, body, _ := e.get("/s/AAAAAAAAAAAAAAAAAAAAAA/install.sh", nil); code != 404 || !strings.Contains(body, "exit 1") {
		t.Fatalf("unknown sh: %d %s", code, body)
	}
	id := int64(link["id"].(float64))
	if code, m, _ := admin.do(http.MethodDelete, "/share-links/"+itoa(id), nil); code != 204 {
		t.Fatalf("revoke: %d %v", code, m)
	}
	if code, body, _ := e.get("/s/"+tok+"/install.ps1", nil); code != http.StatusGone || !strings.HasPrefix(body, "throw ") {
		t.Fatalf("revoked ps1: %d %s", code, body)
	}
	if code, _, _ := e.get("/s/"+tok+"/install.bat", nil); code != 404 {
		t.Fatalf("other extension: %d", code)
	}
}

func TestInstallScriptQuoting(t *testing.T) {
	ps := installPS1("https://p.test/s/T", "https://p.test/s/T/windows", "cfg", "turn:a.test?x='1'", false)
	if !strings.Contains(ps, `$ice = 'turn:a.test?x=''1'''`) || !strings.Contains(ps, "--option ice-servers $ice") {
		t.Fatalf("ps1 ice:\n%s", ps)
	}
	sh := installSH("https://p.test/s/T", "cfg", "turn:a'b", false, nil)
	if !strings.Contains(sh, `ICE='turn:a'\''b'`) {
		t.Fatalf("sh ice:\n%s", sh)
	}
}

// TestInstallScriptsUseWebSocket: the option is off by default, follows the
// configured default until the panel setting is saved, and runs after --config.
func TestInstallScriptsUseWebSocket(t *testing.T) {
	e := newShareEnv(t, true)
	admin, _ := e.as("root", store.RoleAdmin)
	code, link, _ := admin.do(http.MethodPost, "/share-links", map[string]any{"label": "x"})
	want(t, "create", code, 201, link)
	tok := tokenOf(t, link)
	check := func(step string, on bool) {
		t.Helper()
		for file, config := range map[string]string{
			"install.ps1": "& $exe --config $cfg",
			"install.sh":  `"$BIN" --config "$CFG"`,
		} {
			code, body, _ := e.get("/s/"+tok+"/"+file, nil)
			i := strings.Index(body, "--option allow-websocket Y")
			if code != 200 || (i >= 0) != on || (on && i < strings.Index(body, config)) {
				t.Fatalf("%s: %s: %d, want the option: %v\n%s", step, file, code, on, body)
			}
		}
		code, m, _ := admin.do(http.MethodGet, "/clients", nil)
		if got := m["use_websocket"] == true; code != 200 || got != on {
			t.Fatalf("%s: clients: %d %v", step, code, m)
		}
		code, m, _ = admin.do(http.MethodGet, "/settings", nil)
		if in, _ := m["install"].(map[string]any); code != 200 || in["use_websocket"] != on {
			t.Fatalf("%s: settings: %d %v", step, code, m["install"])
		}
	}
	patch := func(install map[string]any) {
		t.Helper()
		code, m, _ := admin.do(http.MethodPatch, "/settings", map[string]any{"install": install})
		want(t, "patch", code, 200, m)
	}

	check("default", false)
	e.deps.Config.Install.UseWebSocket = true
	check("configured", true)
	patch(map[string]any{"use_websocket": false})
	check("turned off in the panel", false)
	patch(map[string]any{"public_script": true})
	check("after a change of the other switch", false)
	e.deps.Config.Install.UseWebSocket = false
	patch(map[string]any{"use_websocket": true})
	check("turned on in the panel", true)
}

// TestInstallScriptSyntax parses both scripts with the real shells when they
// are installed.
func TestInstallScriptSyntax(t *testing.T) {
	assets := []clientdl.Asset{{ID: "linux-deb-x64", URL: "https://github.com/x.deb", SHA256: "ab"}, {ID: "macos-x64", URL: "https://github.com/x.dmg"}}
	dir := t.TempDir()
	if sh, err := exec.LookPath("sh"); err == nil {
		f := filepath.Join(dir, "install.sh")
		if err := os.WriteFile(f, []byte(installSH("https://p.test/s/T", "cfg=", "turn:x", true, assets)), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(sh, "-n", f).CombinedOutput(); err != nil {
			t.Fatalf("sh -n: %v\n%s", err, out)
		}
	}
	for _, ps := range []string{"pwsh", "powershell"} {
		bin, err := exec.LookPath(ps)
		if err != nil {
			continue
		}
		f := filepath.Join(dir, "install.ps1")
		if err := os.WriteFile(f, []byte(installPS1("https://p.test/s/T", "https://p.test/s/T/windows", "cfg=", "turn:x", true)), 0o600); err != nil {
			t.Fatal(err)
		}
		check := "$e=$null; [void][System.Management.Automation.Language.Parser]::ParseFile('" + f + "',[ref]$null,[ref]$e); if ($e) { $e | ForEach-Object { $_.ToString() }; exit 1 }"
		if out, err := exec.Command(bin, "-NoProfile", "-NonInteractive", "-Command", check).CombinedOutput(); err != nil {
			t.Fatalf("%s parse: %v\n%s", ps, err, out)
		}
		break
	}
}

func TestInstallPublicScripts(t *testing.T) {
	e := newShareEnv(t, false)
	r := chi.NewRouter()
	RegisterInstallPublic(r, e.deps)
	pub := httptest.NewServer(r)
	t.Cleanup(pub.Close)
	get := func(p string) (int, string) {
		resp, err := http.Get(pub.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	admin, _ := e.as("root", store.RoleAdmin)

	// Off by default: nothing public, and /clients offers no command.
	if code, _ := get("/install.ps1"); code != 404 {
		t.Fatalf("off: %d", code)
	}
	if code, m, _ := admin.do(http.MethodGet, "/clients", nil); code != 200 || m["install_script_base"] != nil {
		t.Fatalf("clients while off: %d %v", code, m)
	}
	code, m, _ := admin.do(http.MethodGet, "/settings", nil)
	if in, _ := m["install"].(map[string]any); code != 200 || in["public_script"] != false {
		t.Fatalf("settings default: %v", m["install"])
	}

	code, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{"install": map[string]any{"public_script": true}})
	if in, _ := m["install"].(map[string]any); code != 200 || in["public_script"] != true {
		t.Fatalf("turn on: %d %v", code, m)
	}
	if code, m, _ := admin.do(http.MethodGet, "/clients", nil); code != 200 || m["install_script_base"] != "http://panel.test" {
		t.Fatalf("clients: %d %v", code, m)
	}
	code, ps := get("/install.ps1")
	if code != 200 || !strings.Contains(ps, "$self = 'http://panel.test/install.ps1'") || !strings.Contains(ps, "$dl = 'http://panel.test/install/windows'") {
		t.Fatalf("ps1: %d\n%s", code, ps)
	}
	if code, sh := get("/install.sh"); code != 200 || !strings.Contains(sh, "macos-arm64) echo") {
		t.Fatalf("sh: %d\n%s", code, sh)
	}
	if code, body := get("/install/windows/x64"); code != 200 || !strings.HasPrefix(body, "MZ") {
		t.Fatalf("installer: %d %q", code, body)
	}
	if code, _ := get("/install/windows/mips"); code != 404 {
		t.Fatalf("unknown arch: %d", code)
	}
}
