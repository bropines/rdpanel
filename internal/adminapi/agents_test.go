package adminapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bropines/rdpanel/internal/runtimecfg"
	"github.com/bropines/rdpanel/internal/store"
)

func hexSum(s string) string {
	b := sha256.Sum256([]byte(s))
	return hex.EncodeToString(b[:])
}

// agentEnv is a panel with an admin (cookie session) and a service account
// whose connect token plays the agent.
type agentEnv struct {
	e       *tenv
	admin   *client
	adminU  *store.User
	agent   string // connect token of the service account
	agentID int64
}

func newAgentEnv(t *testing.T) *agentEnv {
	e := newTEnv(t)
	admin, adminU := e.loggedIn("root", store.RoleAdmin)
	id := createService(t, admin, "rdmcp")
	code, m, _ := admin.do(http.MethodPost, "/users/"+idStr(id)+"/api-tokens", map[string]any{"name": "rdmcp", "scope": "connect"})
	if code != http.StatusCreated {
		t.Fatalf("issue: %d %v", code, m)
	}
	return &agentEnv{e: e, admin: admin, adminU: adminU, agent: m["token"].(string), agentID: id}
}

var testTargets = []string{"222333444", "111222333"}

func (a *agentEnv) request(t *testing.T, extra map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"summary": "fleet_exec: hostname", "level": "write", "targets": testTargets,
		"targets_sha256": TargetsSHA256(testTargets), "args_sha256": hexSum("hostname"), "why": []string{"rule: write"}}
	for k, v := range extra {
		body[k] = v
	}
	code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body)
	if code != http.StatusCreated || m["status"] != "pending" {
		t.Fatalf("request: %d %v", code, m)
	}
	return m
}

func (a *agentEnv) consume(id, args, targets string) (int, map[string]any) {
	return a.e.bearer(http.MethodPost, "/approvals/"+id+"/consume", a.agent, map[string]any{"args_sha256": args, "targets_sha256": targets})
}

func TestTargetsSHA256Canonical(t *testing.T) {
	if got, want := TargetsSHA256([]string{"b", "a", "b"}), hexSum("a\nb"); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestApprovalFlow(t *testing.T) {
	a := newAgentEnv(t)
	ap := a.request(t, nil)
	id := ap["id"].(string)
	if ap["requester"].(map[string]any)["name"] != "rdmcp" || len(ap["targets"].([]any)) != 2 {
		t.Fatalf("approval: %v", ap)
	}
	args, tgt := hexSum("hostname"), TargetsSHA256(testTargets)

	// Not yet approved.
	if code, m := a.consume(id, args, tgt); code != http.StatusConflict || errCode(m) != "approval_pending" {
		t.Fatalf("consume pending: %d %v", code, m)
	}
	// The agent polls its request.
	if code, m := a.e.bearer(http.MethodGet, "/approvals/"+id, a.agent, nil); code != 200 || m["status"] != "pending" {
		t.Fatalf("poll: %d %v", code, m)
	}
	// The queue shows it.
	if code, m, _ := a.admin.do(http.MethodGet, "/approvals?status=pending", nil); code != 200 || m["total"] != float64(1) {
		t.Fatalf("queue: %d %v", code, m)
	}
	code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id+"/decision", map[string]any{"decision": "approve", "reason": "ok"})
	if code != 200 || m["status"] != "approved" || m["decided_by"].(map[string]any)["name"] != "root" {
		t.Fatalf("approve: %d %v", code, m)
	}
	// Decided once.
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id+"/decision", map[string]any{"decision": "deny"}); code != http.StatusConflict {
		t.Fatalf("decide twice: %d %v", code, m)
	}

	// A swapped device set or call is refused and does not use the approval up.
	other := TargetsSHA256([]string{"111222333", "999999999"})
	if code, m := a.consume(id, args, other); code != http.StatusUnprocessableEntity || errCode(m) != "approval_mismatch" {
		t.Fatalf("consume other targets: %d %v", code, m)
	}
	if code, m := a.consume(id, hexSum("rm -rf /"), tgt); code != http.StatusUnprocessableEntity {
		t.Fatalf("consume other args: %d %v", code, m)
	}
	// Once.
	if code, m := a.consume(id, args, tgt); code != 200 || m["status"] != "consumed" {
		t.Fatalf("consume: %d %v", code, m)
	}
	if code, m := a.consume(id, args, tgt); code != http.StatusConflict || errCode(m) != "approval_consumed" {
		t.Fatalf("consume twice: %d %v", code, m)
	}
	// Audited.
	_, au, _ := a.admin.do(http.MethodGet, "/audit/admin?action=approval.", nil)
	seen := map[string]bool{}
	for _, it := range au["items"].([]any) {
		seen[it.(map[string]any)["action"].(string)] = true
	}
	for _, act := range []string{"approval.request", "approval.approve", "approval.mismatch", "approval.consume"} {
		if !seen[act] {
			t.Errorf("audit lacks %s: %v", act, seen)
		}
	}
}

func TestApprovalSelfApprovalAndAgentCannotDecide(t *testing.T) {
	a := newAgentEnv(t)
	// The agent's own token cannot decide (admin-only, cookie session only).
	id := a.request(t, nil)["id"].(string)
	if code, _ := a.e.bearer(http.MethodPost, "/approvals/"+id+"/decision", a.agent, map[string]any{"decision": "approve"}); code != http.StatusForbidden {
		t.Fatalf("agent decided: %d", code)
	}
	// Even an admin's write token cannot decide.
	wtok, _ := a.admin.mint("ops", "write", nil)
	if code, m := a.e.bearer(http.MethodPost, "/approvals/"+id+"/decision", wtok, map[string]any{"decision": "approve"}); code != http.StatusForbidden || errCode(m) != "cookie_session_required" {
		t.Fatalf("API token decided: %d %v", code, m)
	}
	// An admin who asks cannot approve their own request.
	code, m, _ := a.admin.do(http.MethodPost, "/approvals", map[string]any{"summary": "mine", "level": "write", "targets": []string{},
		"targets_sha256": TargetsSHA256(nil), "args_sha256": hexSum("x")})
	if code != http.StatusCreated {
		t.Fatalf("admin request: %d %v", code, m)
	}
	own := m["id"].(string)
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+own+"/decision", map[string]any{"decision": "approve"}); code != http.StatusForbidden || errCode(m) != "self_approval" {
		t.Fatalf("self approval: %d %v", code, m)
	}
	// Another admin can.
	other, _ := a.e.loggedIn("second", store.RoleAdmin)
	if code, m, _ := other.do(http.MethodPost, "/approvals/"+own+"/decision", map[string]any{"decision": "deny", "reason": "no"}); code != 200 || m["status"] != "denied" {
		t.Fatalf("other admin: %d %v", code, m)
	}
	// The store refuses self-approval on its own.
	if err := a.e.st.Approvals.Decide(t.Context(), id, true, a.agentID, "rdmcp", ""); err == nil {
		t.Fatal("store let the requester decide")
	}
}

func TestApprovalExpiresAndIsPrivate(t *testing.T) {
	a := newAgentEnv(t)
	id := a.request(t, map[string]any{"ttl_seconds": 60})["id"].(string)
	args, tgt := hexSum("hostname"), TargetsSHA256(testTargets)

	// Another user (not the requester, not an admin) sees nothing.
	bob, _ := a.e.loggedIn("bob", store.RoleUser)
	bobTok, _ := bob.mint("b", "write", nil)
	if code, _ := a.e.bearer(http.MethodGet, "/approvals/"+id, bobTok, nil); code != http.StatusNotFound {
		t.Fatalf("stranger read: %d", code)
	}
	if code, _ := a.e.bearer(http.MethodPost, "/approvals/"+id+"/consume", bobTok, map[string]any{"args_sha256": args, "targets_sha256": tgt}); code != http.StatusNotFound {
		t.Fatalf("stranger consume: %d", code)
	}

	// Approved but not used in time: expired.
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id+"/decision", map[string]any{"decision": "approve"}); code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	a.e.clk.advance(61 * time.Second)
	if code, m := a.consume(id, args, tgt); code != http.StatusConflict || errCode(m) != "approval_expired" {
		t.Fatalf("consume expired: %d %v", code, m)
	}
	// A pending request past its TTL cannot be approved.
	id2 := a.request(t, map[string]any{"ttl_seconds": 60})["id"].(string)
	a.e.clk.advance(61 * time.Second)
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id2+"/decision", map[string]any{"decision": "approve"}); code != http.StatusConflict || errCode(m) != "approval_expired" {
		t.Fatalf("approve expired: %d %v", code, m)
	}
	if _, m, _ := a.admin.do(http.MethodGet, "/approvals?status=expired", nil); m["total"] != float64(2) {
		t.Fatalf("expired list: %v", m)
	}
	if _, m, _ := a.admin.do(http.MethodGet, "/approvals?status=pending", nil); m["total"] != float64(0) {
		t.Fatalf("pending list: %v", m)
	}
}

func TestApprovalValidation(t *testing.T) {
	a := newAgentEnv(t)
	base := map[string]any{"summary": "x", "level": "write", "targets": testTargets,
		"targets_sha256": TargetsSHA256(testTargets), "args_sha256": hexSum("x")}
	for name, patch := range map[string]map[string]any{
		"targets hash of another set": {"targets_sha256": TargetsSHA256([]string{"1"})},
		"uppercase hash":              {"args_sha256": strings.ToUpper(hexSum("x"))},
		"empty summary":               {"summary": " "},
		"ttl too long":                {"ttl_seconds": 7200},
		"level too long":              {"level": strings.Repeat("l", 129)},
		"actor too long":              {"actor": strings.Repeat("a", 129)},
	} {
		body := map[string]any{}
		for k, v := range base {
			body[k] = v
		}
		for k, v := range patch {
			body[k] = v
		}
		if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}
	// A long level (runbook:<name>) and the actor pass; the answer links to the request.
	long := map[string]any{"actor": "claude-code"}
	for k, v := range base {
		long[k] = v
	}
	long["level"] = "runbook:" + strings.Repeat("r", 120)
	code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, long)
	if code != http.StatusCreated || m["actor"] != "claude-code" || m["level"] != long["level"] ||
		m["url"] != "http://panel.test/approvals?approval="+m["id"].(string) {
		t.Fatalf("long level: %d %v", code, m)
	}
	// A read token cannot ask.
	rtok, _ := a.admin.mint("ro", "read", nil)
	if code, _ := a.e.bearer(http.MethodPost, "/approvals", rtok, base); code != http.StatusForbidden {
		t.Fatalf("read token asked: %d", code)
	}
	// The connect token stays read-only elsewhere.
	if code, _ := a.e.bearer(http.MethodPost, "/user-groups", a.agent, map[string]any{"name": "x"}); code != http.StatusForbidden {
		t.Fatalf("connect token wrote: %d", code)
	}
	// Pending requests per requester are bounded.
	for i := 1; i < maxPendingApprovals; i++ {
		a.request(t, nil)
	}
	if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, base); code != http.StatusConflict || errCode(m) != "approval_limit" {
		t.Fatalf("limit: %d %v", code, m)
	}
}

func (a *agentEnv) ingest(t *testing.T, body any) (int, map[string]any) {
	t.Helper()
	return a.e.bearer(http.MethodPost, "/audit/external", a.agent, body)
}

func auditRecord(id string, extra map[string]any) map[string]any {
	r := map[string]any{"event_id": id, "time": "2026-10-15T11:59:00Z", "actor": "claude", "tool": "fleet_exec",
		"level": "write", "decision": "allow", "approved_by": "root", "targets": []string{"111222333"},
		"args": map[string]any{"command": "hostname"}, "results": []any{map[string]any{"device": "111222333", "exit_code": 0}}}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func TestAgentAuditIngest(t *testing.T) {
	a := newAgentEnv(t)
	code, m := a.ingest(t, map[string]any{"records": []any{auditRecord("e1", nil), auditRecord("e2", map[string]any{"decision": "deny"}), auditRecord("e1", nil)}})
	if code != 200 || m["accepted"] != float64(2) || m["duplicates"] != float64(1) {
		t.Fatalf("ingest: %d %v", code, m)
	}
	// Resending is harmless.
	if code, m := a.ingest(t, map[string]any{"records": []any{auditRecord("e1", nil), auditRecord("e3", nil)}}); code != 200 || m["accepted"] != float64(1) || m["duplicates"] != float64(1) {
		t.Fatalf("resend: %d %v", code, m)
	}
	code, l, _ := a.admin.do(http.MethodGet, "/audit/agents?decision=allow", nil)
	if code != 200 || l["total"] != float64(2) {
		t.Fatalf("list: %d %v", code, l)
	}
	it := l["items"].([]any)[0].(map[string]any)
	if it["user_name"] != "rdmcp" || it["tool"] != "fleet_exec" || it["record"].(map[string]any)["args"] == nil {
		t.Fatalf("entry: %v", it)
	}
	if _, l, _ := a.admin.do(http.MethodGet, "/audit/agents?target=111222333", nil); l["total"] != float64(3) {
		t.Fatalf("by target: %v", l)
	}
	// The agent cannot read the list.
	if code, _ := a.e.bearer(http.MethodGet, "/audit/agents", a.agent, nil); code != http.StatusForbidden {
		t.Fatalf("agent listed: %d", code)
	}
}

func TestAgentAuditLimits(t *testing.T) {
	a := newAgentEnv(t)
	for name, body := range map[string]any{
		"empty batch":   map[string]any{"records": []any{}},
		"no event id":   map[string]any{"records": []any{auditRecord("", nil)}},
		"no tool":       map[string]any{"records": []any{auditRecord("x", map[string]any{"tool": ""})}},
		"no time":       map[string]any{"records": []any{auditRecord("x", map[string]any{"time": nil})}},
		"not an object": map[string]any{"records": []any{"text"}},
		"huge record":   map[string]any{"records": []any{auditRecord("x", map[string]any{"output": strings.Repeat("a", 70<<10)})}},
	} {
		if code, m := a.ingest(t, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", name, code, m)
		}
	}
	many := make([]any, maxAgentAuditBatch+1)
	for i := range many {
		many[i] = auditRecord(fmt.Sprint("m", i), nil)
	}
	if code, _ := a.ingest(t, map[string]any{"records": many}); code != http.StatusBadRequest {
		t.Fatalf("501 records: %d", code)
	}
	// Body cap.
	big := bytes.Repeat([]byte(" "), maxAgentAuditBody+1)
	req, _ := http.NewRequest(http.MethodPost, a.e.srv.URL+"/api/v1/admin/audit/external", io.MultiReader(strings.NewReader(`{"records":[`), bytes.NewReader(big)))
	req.Header.Set("Authorization", "Bearer "+a.agent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body: %d", resp.StatusCode)
	}
	// Rate limit per agent.
	limited := false
	for i := 0; i < 130 && !limited; i++ {
		code, _ := a.ingest(t, map[string]any{"records": []any{auditRecord(fmt.Sprint("r", i), nil)}})
		limited = code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("no rate limit")
	}
	a.e.clk.advance(time.Minute)
	if code, _ := a.ingest(t, map[string]any{"records": []any{auditRecord("after", nil)}}); code != 200 {
		t.Fatalf("after the window: %d", code)
	}
}

func TestTelegramSettings(t *testing.T) {
	e := newTEnv(t)
	admin, _ := e.loggedIn("root", store.RoleAdmin)
	tok := "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, bad := range []map[string]any{{"chat_id": "chat"}, {"bot_token": "nope"}, {"thread_id": "general"}, {"thread_id": "-5"}} {
		if code, m, _ := admin.do(http.MethodPatch, "/settings", map[string]any{"telegram": bad}); code != http.StatusBadRequest {
			t.Errorf("%v: %d %v", bad, code, m)
		}
	}
	code, m, _ := admin.do(http.MethodPatch, "/settings", map[string]any{"telegram": map[string]any{"chat_id": "-100123", "thread_id": "42", "bot_token": tok}})
	if code != 200 {
		t.Fatalf("save: %d %v", code, m)
	}
	tg := m["telegram"].(map[string]any)
	if tg["chat_id"] != "-100123" || tg["thread_id"] != "42" || tg["has_token"] != true || strings.Contains(fmt.Sprint(m), tok) {
		t.Fatalf("telegram: %v", tg)
	}
	if got, chat, thread := runtimecfg.New(e.st.Settings, e.deps.Config, e.aead).Telegram(t.Context()); got != tok || chat != "-100123" || thread != "42" {
		t.Fatalf("runtime: %q %q %q", got, chat, thread)
	}
	// The chat changes, the token and the topic stay.
	_, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{"telegram": map[string]any{"chat_id": "@rdpanel_alerts"}})
	if tg := m["telegram"].(map[string]any); tg["chat_id"] != "@rdpanel_alerts" || tg["thread_id"] != "42" || tg["has_token"] != true {
		t.Fatalf("chat change: %v", tg)
	}
	// An empty topic posts to the chat itself.
	_, m, _ = admin.do(http.MethodPatch, "/settings", map[string]any{"telegram": map[string]any{"thread_id": ""}})
	if tg := m["telegram"].(map[string]any); tg["chat_id"] != "@rdpanel_alerts" || tg["thread_id"] != "" || tg["has_token"] != true {
		t.Fatalf("topic removal: %v", tg)
	}
	// No sender wired in this test: the test message is unavailable.
	if code, _, _ := admin.do(http.MethodPost, "/settings/telegram/test", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("test: %d", code)
	}
}

func TestAccessWindowsAPI(t *testing.T) {
	a := newAgentEnv(t)
	ctx := t.Context()
	rt := runtimecfg.New(a.e.st.Settings, a.e.deps.Config, a.e.aead)
	if err := a.e.st.Devices.Create(ctx, &store.Device{RustdeskID: "111222333"}); err != nil {
		t.Fatal(err)
	}
	me := func() map[string]any {
		t.Helper()
		code, m := a.e.bearer(http.MethodGet, "/auth/me", a.agent, nil)
		if code != 200 {
			t.Fatalf("me: %d %v", code, m)
		}
		return m
	}
	access := func() map[string]any {
		t.Helper()
		code, m := a.e.bearer(http.MethodGet, "/auth/me/access", a.agent, nil)
		if code != 200 || len(m["items"].([]any)) != 1 {
			t.Fatalf("access: %d %v", code, m)
		}
		return m["items"].([]any)[0].(map[string]any)
	}

	// Window mode is for service accounts, set on an existing one.
	alice, _ := a.e.loggedIn("alice", store.RoleUser)
	_ = alice
	aliceU, _ := a.e.st.Users.GetByUsername(ctx, "alice")
	if code, m, _ := a.admin.do(http.MethodPatch, "/users/"+idStr(aliceU.ID), map[string]any{"access_windows": true}); code != http.StatusBadRequest {
		t.Fatalf("person: %d %v", code, m)
	}
	if code, m, _ := a.admin.do(http.MethodPost, "/users", map[string]any{"username": "agent2", "role": "user", "is_service": true,
		"access_windows": true}); code != http.StatusBadRequest {
		t.Fatalf("create with access_windows: %d %v", code, m)
	}
	code, m, _ := a.admin.do(http.MethodPatch, "/users/"+idStr(a.agentID), map[string]any{"access_windows": true})
	if code != 200 || m["access_windows"] != true {
		t.Fatalf("enable: %d %v", code, m)
	}

	// The switch is off by default: nothing is required yet.
	if m := me(); m["access_windows_enforced"] != false || m["user"].(map[string]any)["access_windows"] != true {
		t.Fatalf("me: %v", m)
	}
	if rt.AgentWindowsEnforced(ctx) {
		t.Fatal("enforced by default")
	}
	if d := access(); d["window_required"] != false || d["window_until"] != nil {
		t.Fatalf("access before switch: %v", d)
	}
	// Turning it on applies at once, without a restart (the same runtime reads it).
	if code, m, _ := a.admin.do(http.MethodPatch, "/settings", map[string]any{"agents": map[string]any{"access_windows_enforce": true}}); code != 200 ||
		m["agents"].(map[string]any)["access_windows_enforce"] != true {
		t.Fatalf("switch: %d %v", code, m)
	}
	if !rt.AgentWindowsEnforced(ctx) || me()["access_windows_enforced"] != true {
		t.Fatal("switch not applied")
	}
	if d := access(); d["window_required"] != true || d["window_until"] != nil {
		t.Fatalf("access without window: %v", d)
	}

	// window_seconds is bounded; consuming opens the window.
	body := map[string]any{"summary": "read window", "level": "read", "targets": []string{"111222333"},
		"targets_sha256": TargetsSHA256([]string{"111222333"}), "args_sha256": hexSum(`{"window":"read"}`)}
	body["window_seconds"] = 30
	if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body); code != http.StatusBadRequest {
		t.Fatalf("short window: %d %v", code, m)
	}
	body["window_seconds"] = 120
	code, ap := a.e.bearer(http.MethodPost, "/approvals", a.agent, body)
	if code != http.StatusCreated || ap["window_seconds"] != float64(120) || ap["window_until"] != nil {
		t.Fatalf("request: %d %v", code, ap)
	}
	id := ap["id"].(string)
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id+"/decision", map[string]any{"decision": "approve"}); code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	code, m = a.consume(id, body["args_sha256"].(string), body["targets_sha256"].(string))
	want := a.e.st.Now().Add(120 * time.Second).UTC().Format(time.RFC3339)
	if code != 200 || m["window_until"] != want {
		t.Fatalf("consume: %d %v (want until %s)", code, m, want)
	}
	if d := access(); d["window_until"] != want {
		t.Fatalf("access with window: %v", d)
	}

	// Only an admin in the browser closes it, once.
	if code, _ := a.e.bearer(http.MethodPost, "/approvals/"+id+"/close-window", a.agent, nil); code != http.StatusForbidden {
		t.Fatalf("agent closes: %d", code)
	}
	code, m, _ = a.admin.do(http.MethodPost, "/approvals/"+id+"/close-window", nil)
	if code != 200 || m["window_until"] != a.e.st.Now().UTC().Format(time.RFC3339) {
		t.Fatalf("close: %d %v", code, m)
	}
	if code, m, _ := a.admin.do(http.MethodPost, "/approvals/"+id+"/close-window", nil); code != http.StatusConflict || errCode(m) != "approval_window_closed" {
		t.Fatalf("close twice: %d %v", code, m)
	}
	if d := access(); d["window_until"] != nil {
		t.Fatalf("access after close: %v", d)
	}
	// The panel settings choose the default window and the longest one.
	body = map[string]any{"summary": "long window", "level": "read", "targets": []string{"111222333"},
		"targets_sha256": TargetsSHA256([]string{"111222333"}), "args_sha256": hexSum(`{"window":"long"}`), "window_seconds": 7200}
	if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body); code != http.StatusBadRequest {
		t.Fatalf("2 h window over the default cap: %d %v", code, m)
	}
	if code, m, _ := a.admin.do(http.MethodPatch, "/settings", map[string]any{"agents": map[string]any{"access_window_default_minutes": 90}}); code != http.StatusBadRequest {
		t.Fatalf("default over max: %d %v", code, m)
	}
	if code, m, _ := a.admin.do(http.MethodPatch, "/settings", map[string]any{"agents": map[string]any{"access_window_max_minutes": 1441}}); code != http.StatusBadRequest {
		t.Fatalf("max over a day: %d %v", code, m)
	}
	code, m, _ = a.admin.do(http.MethodPatch, "/settings", map[string]any{"agents": map[string]any{"access_window_default_minutes": 120, "access_window_max_minutes": 480}})
	if ag, _ := m["agents"].(map[string]any); code != 200 || ag["access_window_default_minutes"] != float64(120) || ag["access_window_max_minutes"] != float64(480) {
		t.Fatalf("window settings: %d %v", code, m)
	}
	if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body); code != http.StatusCreated || m["window_seconds"] != float64(7200) {
		t.Fatalf("2 h window: %d %v", code, m)
	}
	delete(body, "window_seconds")
	body["args_sha256"] = hexSum(`{"window":"default"}`)
	if code, m := a.e.bearer(http.MethodPost, "/approvals", a.agent, body); code != http.StatusCreated || m["window_seconds"] != float64(7200) {
		t.Fatalf("default window: %d %v", code, m)
	}
}
