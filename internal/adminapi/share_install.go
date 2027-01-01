package adminapi

// One-command installs, from a share link or (when an admin turns it on)
// from the public host itself:
//
//	GET /s/{token}/install.ps1, /install.ps1   Windows: irm <base>/install.ps1 | iex
//	GET /s/{token}/install.sh, /install.sh     Linux and macOS: curl -fsSL <base>/install.sh | sh
//	GET /install/windows/{arch}                the preconfigured Windows installer
//
// Each script installs the official client when it is missing and points it
// at this server (--config, plus the ICE servers when an admin added them to
// the install commands). Windows downloads the panel's preconfigured
// installer through the same link, so the link's download limit applies;
// Linux and macOS download from GitHub and check the SHA-256 the panel
// recorded. The scripts carry nothing but the connection settings the share
// page already shows.

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/bropines/rdpanel/internal/clientdl"
	"github.com/bropines/rdpanel/internal/store"
)

// psQuote is a PowerShell single-quoted string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// shQuote is a POSIX shell single-quoted string.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// installPS1 is the Windows script. base is where install.ps1 is served
// (no trailing slash), dl where the Windows installers are (<dl>/x64).
// trailing slash.
func installPS1(base, dl, cfg, ice string, ws bool) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s + "\n") }
	w("# RustDesk for this server: installs the client when it is missing and applies the settings.")
	w("# Run: irm " + base + "/install.ps1 | iex")
	w("& {")
	w("  $ErrorActionPreference = 'Stop'")
	w("  $ProgressPreference = 'SilentlyContinue'")
	w("  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor 'Tls12'")
	w("  $self = " + psQuote(base+"/install.ps1"))
	w("  $dl = " + psQuote(dl))
	w("  $cfg = " + psQuote(cfg))
	if ice != "" {
		w("  $ice = " + psQuote(ice))
	}
	w(`  # Any existing installation will do: the EXE installer, the MSI (also what`)
	w(`  # winget installs) or a per-user copy. --config only needs the exe.`)
	w("  function Find-RustDesk {")
	w(`    $try = @("$env:ProgramW6432\RustDesk\rustdesk.exe", "$env:ProgramFiles\RustDesk\rustdesk.exe", "${env:ProgramFiles(x86)}\RustDesk\rustdesk.exe", "$env:LOCALAPPDATA\Programs\RustDesk\rustdesk.exe")`)
	w(`    $roots = @('HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*','HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*')`)
	w(`    foreach ($e in (Get-ItemProperty $roots -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like 'RustDesk*' })) {`)
	w(`      if ($e.InstallLocation) { $try += (Join-Path $e.InstallLocation 'rustdesk.exe') }`)
	w(`      if ($e.DisplayIcon) { $try += ($e.DisplayIcon -replace '^"|"$|,\d+$', '') }`)
	w("    }")
	w("    $try | Where-Object { $_ -and (Test-Path -LiteralPath $_ -PathType Leaf) } | Select-Object -First 1")
	w("  }")
	w(`  # RustDesk applies --config only when the process is elevated; without`)
	w(`  # rights it prints one line and exits, which looks like success.`)
	w("  $me = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())")
	w("  if (-not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {")
	w(`    Write-Host 'Asking for administrator rights...'`)
	w(`    $run = "try { irm '$self' | iex } catch { Write-Host ` + "`$_" + ` -ForegroundColor Red; Read-Host 'Press Enter to close'; exit 1 }"`)
	w("    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($run))")
	w("    try {")
	w("      $p = Start-Process -FilePath (Get-Process -Id $PID).Path -Verb RunAs -Wait -PassThru -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-EncodedCommand',$enc)")
	w("    } catch { throw 'Administrator rights are required and were not granted' }")
	w(`    if ($p.ExitCode -ne 0) { throw "The elevated run failed (exit code $($p.ExitCode))" }`)
	w(`    Write-Host 'RustDesk is set up for this server.' -ForegroundColor Green`)
	w("    return")
	w("  }")
	w("  $exe = Find-RustDesk")
	w("  if (-not $exe) {")
	w("    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { 'arm64' } else { 'x64' }")
	w("    $f = Join-Path $env:TEMP 'rustdesk-setup.exe'")
	w(`    Write-Host "Downloading RustDesk ($arch)..."`)
	w(`    Invoke-WebRequest -UseBasicParsing -Uri "$dl/$arch" -OutFile $f`)
	w(`    Write-Host 'Installing...'`)
	w("    Start-Process $f -ArgumentList '--silent-install' -Wait")
	w("    Remove-Item -LiteralPath $f -ErrorAction SilentlyContinue")
	w("    for ($i = 0; $i -lt 30 -and -not ($exe = Find-RustDesk); $i++) { Start-Sleep -Seconds 1 }")
	w("    if (-not $exe) { throw 'RustDesk did not install' }")
	w("  }")
	w("  # PowerShell does not wait for a GUI program unless its output is piped. Each of these calls")
	w("  # writes all options back, so calls that overlap lose settings.")
	w("  & $exe --config $cfg | Out-Null")
	if ice != "" {
		w("  # WebRTC ICE servers: RustDesk 1.5.3+ takes them only from here, not from the panel's heartbeats.")
		w("  & $exe --option ice-servers $ice | Out-Null")
	}
	if ws {
		w("  # \"Use WebSocket\": the installer's file name cannot carry it.")
		w("  & $exe --option allow-websocket Y | Out-Null")
	}
	w(`  Write-Host 'RustDesk is set up for this server.' -ForegroundColor Green`)
	w("}")
	return b.String()
}

// installSH is the Linux/macOS script. Everything is inside main, so a shell
// reading it from a pipe has the whole script before anything runs (and no
// command can swallow the rest of it from stdin).
func installSH(base, cfg, ice string, ws bool, assets []clientdl.Asset) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s + "\n") }
	w("#!/bin/sh")
	w("# RustDesk for this server: installs the client when it is missing and applies the settings.")
	w("# Run: curl -fsSL " + base + "/install.sh | sh")
	w("set -eu")
	w("")
	w("CFG=" + shQuote(cfg))
	w("ICE=" + shQuote(ice))
	w("")
	w(`die() { echo "rustdesk-install: $*" >&2; exit 1; }`)
	w(`have() { command -v "$1" >/dev/null 2>&1; }`)
	w("")
	w("# asset <id> prints \"<url> <sha256>\" of an official package (empty when the panel has none).")
	w("asset() {")
	w(`  case "$1" in`)
	ids := map[string]clientdl.Asset{}
	for _, a := range assets {
		if strings.HasPrefix(a.ID, "linux-deb-") || strings.HasPrefix(a.ID, "linux-rpm-") || strings.HasPrefix(a.ID, "macos-") {
			ids[a.ID] = a
		}
	}
	keys := make([]string, 0, len(ids))
	for k := range ids {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := ids[k]
		w(fmt.Sprintf("    %s) echo %s ;;", k, shQuote(a.URL+" "+a.SHA256)))
	}
	w("    *) ;;")
	w("  esac")
	w("}")
	w("")
	w("fetch() {")
	w(`  if have curl; then curl -fL --retry 2 -o "$2" "$1"`)
	w(`  elif have wget; then wget -qO "$2" "$1"`)
	w(`  else die "curl or wget is required"; fi`)
	w("}")
	w("")
	w("verify() {")
	w(`  [ -n "$2" ] || return 0`)
	w(`  if have sha256sum; then sum=$(sha256sum "$1" | cut -d' ' -f1)`)
	w(`  elif have shasum; then sum=$(shasum -a 256 "$1" | cut -d' ' -f1)`)
	w(`  else echo "rustdesk-install: no sha256sum or shasum, not checking the download" >&2; return 0; fi`)
	w(`  [ "$sum" = "$2" ] || die "checksum mismatch for $1"`)
	w("}")
	w("")
	w("download() {")
	w(`  set -- $(asset "$1") "$2"`)
	w(`  [ $# -ge 3 ] || die "this server offers no package for this system; see $LINK"`)
	w(`  echo "Downloading $1"`)
	w(`  fetch "$1" "$3"`)
	w(`  verify "$3" "$2"`)
	w("}")
	w("")
	w("main() {")
	w(`  LINK=` + shQuote(base))
	w(`  SUDO=""`)
	w(`  if [ "$(id -u)" -ne 0 ]; then have sudo || die "run as root or install sudo"; SUDO=sudo; fi`)
	w(`  TMP=$(mktemp -d)`)
	w(`  trap 'rm -rf "$TMP"' EXIT INT TERM`)
	w(`  case "$(uname -m)" in`)
	w(`    x86_64|amd64) ARCH=x64 ;;`)
	w(`    aarch64|arm64) ARCH=arm64 ;;`)
	w(`    *) die "unsupported CPU: $(uname -m)" ;;`)
	w("  esac")
	w(`  case "$(uname -s)" in`)
	w("  Linux)")
	w("    BIN=rustdesk")
	w(`    if ! have rustdesk; then`)
	w(`      if have apt-get; then`)
	w(`        download "linux-deb-$ARCH" "$TMP/rustdesk.deb"`)
	w(`        $SUDO apt-get install -y "$TMP/rustdesk.deb" </dev/null`)
	w(`      elif have dnf; then`)
	w(`        download "linux-rpm-$ARCH" "$TMP/rustdesk.rpm"`)
	w(`        $SUDO dnf install -y "$TMP/rustdesk.rpm" </dev/null`)
	w(`      elif have yum; then`)
	w(`        download "linux-rpm-$ARCH" "$TMP/rustdesk.rpm"`)
	w(`        $SUDO yum install -y "$TMP/rustdesk.rpm" </dev/null`)
	w(`      elif have zypper; then`)
	w(`        download "linux-rpm-$ARCH" "$TMP/rustdesk.rpm"`)
	w(`        $SUDO zypper --non-interactive install --allow-unsigned-rpm "$TMP/rustdesk.rpm" </dev/null`)
	w(`      else`)
	w(`        die "no apt-get, dnf, yum or zypper; install RustDesk by hand from $LINK"`)
	w(`      fi`)
	w("    fi")
	w("    ;;")
	w("  Darwin)")
	w("    BIN=/Applications/RustDesk.app/Contents/MacOS/RustDesk")
	w(`    if [ ! -x "$BIN" ]; then`)
	w(`      download "macos-$ARCH" "$TMP/rustdesk.dmg"`)
	w(`      hdiutil attach -nobrowse -quiet -mountpoint "$TMP/mnt" "$TMP/rustdesk.dmg"`)
	w(`      $SUDO cp -R "$TMP/mnt/RustDesk.app" /Applications/`)
	w(`      hdiutil detach -quiet "$TMP/mnt"`)
	w(`      echo "Installed. Open RustDesk once and allow Screen Recording and Accessibility in System Settings."`)
	w("    fi")
	w("    ;;")
	w(`  *) die "unsupported system: $(uname -s)" ;;`)
	w("  esac")
	w(`  $SUDO "$BIN" --config "$CFG"`)
	w(`  if [ -n "$ICE" ]; then $SUDO "$BIN" --option ice-servers "$ICE"; fi`)
	if ws {
		w(`  $SUDO "$BIN" --option allow-websocket Y`)
	}
	w(`  if [ "$(uname -s)" = Linux ] && have systemctl; then $SUDO systemctl restart rustdesk 2>/dev/null || true; fi`)
	w(`  echo "RustDesk is set up for this server."`)
	w("}")
	w("")
	w(`main "$@"`)
	return b.String()
}

// installScript serves install.ps1 or install.sh for an active link.
func (h *sharePublic) installScript(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	if kind != "ps1" && kind != "sh" {
		http.NotFound(w, r)
		return
	}
	_, st, code, wait := h.lookup(r)
	switch {
	case code == http.StatusTooManyRequests:
		rateLimited(w, wait)
		return
	case code == http.StatusInternalServerError:
		internalError(w)
		return
	case code == http.StatusNotFound:
		scriptError(w, kind, http.StatusNotFound, "this link is not valid")
		return
	case st != store.ShareLinkActive:
		scriptError(w, kind, http.StatusGone, "this link is no longer valid")
		return
	}
	link := strings.TrimRight(ClientServerSettings(h.d, r).API, "/") + SharePath + "/" + chi.URLParam(r, "token")
	writeInstallScript(w, r, h.d, kind, link, link+"/windows")
}

// writeInstallScript renders the script of kind ("ps1" or "sh") for this
// server. base is where the script itself is served, dl the Windows installer
// prefix.
func writeInstallScript(w http.ResponseWriter, r *http.Request, d Deps, kind, base, dl string) {
	ctx := r.Context()
	cs := ClientServerSettings(d, r)
	if cs.Key == "" {
		scriptError(w, kind, http.StatusConflict, "the server key is not available yet; try again later")
		return
	}
	cfg, err := EncodeRustdeskConfig(cs.Host, cs.Relay, cs.API, cs.Key)
	if err != nil {
		internalError(w)
		return
	}
	ice := ""
	if d.ClientOptions != nil {
		if o, err := d.ClientOptions.Get(ctx); err == nil && o != nil && o.InInstall {
			ice = o.ICEServers
		}
	}
	ws := installUseWebSocket(ctx, d)
	var body string
	if kind == "ps1" {
		body = installPS1(base, dl, cfg, ice, ws)
	} else {
		var assets []clientdl.Asset
		if svc := clientDownloads(ctx, d); svc != nil {
			if rel := svc.Release(ctx).Release; rel != nil {
				assets = rel.Assets
			}
		}
		body = installSH(base, cfg, ice, ws, assets)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(body))
}

// scriptError answers with a script that prints the error and fails, so a
// piped one-liner says why instead of running an HTML or JSON error page.
func scriptError(w http.ResponseWriter, kind string, status int, msg string) {
	var body string
	if kind == "ps1" {
		body = "throw " + psQuote("RD Panel: "+msg) + "\n"
	} else {
		body = "echo " + shQuote("RD Panel: "+msg) + " >&2\nexit 1\n"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
