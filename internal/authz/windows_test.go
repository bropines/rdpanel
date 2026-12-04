package authz

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bropines/rdpanel/internal/store"
)

func TestAccessWindows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	enforce := true
	f.svc.Windows = StoreWindows{Approvals: f.st.Approvals, Enforce: func(context.Context) bool { return enforce }}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// Two service accounts: one in window mode, one not.
	mkAgent := func(name string, windows bool) *store.User {
		u := &store.User{Username: name, IsService: true}
		must(f.st.Users.Create(ctx, u))
		if windows {
			must(f.st.Users.SetAccessWindows(ctx, u.ID, true))
		}
		tok, err := f.svc.JWT.Mint(uint32(u.ID), testNow.Add(time.Hour))
		must(err)
		f.tokens[name] = tok
		f.users[name] = u
		return u
	}
	agent := mkAgent("agent", true)
	plain := mkAgent("agent-plain", false)
	other := mkAgent("agent-other", true)

	// approve creates and decides a request of u for targets (consumed: opens
	// the window now).
	seq := 0
	approve := func(u *store.User, targets []string, consume bool, window int) string {
		seq++
		id := "apr_test_window_" + strings.Repeat("0", 8) + string(rune('a'+seq))
		ap := &store.Approval{ID: id, RequesterUserID: &u.ID, RequesterName: u.Username, Summary: "x", Level: "read",
			Targets: targets, TargetsSHA256: strings.Repeat("a", 64), ArgsSHA256: strings.Repeat("b", 64),
			ExpiresAt: testNow.Add(10 * time.Minute), WindowSeconds: window}
		must(f.st.Approvals.Create(ctx, ap))
		must(f.st.Approvals.Decide(ctx, id, true, f.users["admin"].ID, "admin", ""))
		if consume {
			must(f.st.Approvals.Consume(ctx, id, u.ID, ap.ArgsSHA256, ap.TargetsSHA256))
		}
		return id
	}

	noWin := func(name, target string) authzCase {
		return authzCase{name: name, token: "agent", target: target, reason: ReasonNoWindow, cause: CauseNoWindow,
			user: "agent", role: "Full Control"}
	}
	allowed := func(name, token, target string) authzCase {
		return authzCase{name: name, token: token, target: target, allow: true, cause: CauseNoRules, user: token,
			role: "Full Control"}
	}

	t.Run("no window", func(t *testing.T) {
		f.run(t, []authzCase{
			noWin("registered device", devOffice),
			{name: "unknown device", token: "agent", target: devUnknown, reason: ReasonNoWindow, cause: CauseNoWindow, user: "agent"},
			allowed("service account without window mode", "agent-plain", devOffice),
		})
	})

	// Approved but not consumed: no window yet. Another agent's window does
	// not count.
	approve(agent, []string{devOffice}, false, 900)
	approve(other, []string{devOffice, devServer}, true, 900)
	t.Run("approved only, or another agent's window", func(t *testing.T) {
		f.run(t, []authzCase{noWin("approved not consumed", devOffice), noWin("other agent's window", devServer)})
	})

	// A consumed approval opens the window for its targets (any subset).
	id := approve(agent, []string{devOffice, devUnknown}, true, 900)
	t.Run("open window", func(t *testing.T) {
		f.run(t, []authzCase{
			allowed("covered device", "agent", devOffice),
			{name: "covered unknown device", token: "agent", target: devUnknown, allow: true, cause: CauseUnknownDevice},
			noWin("device outside the window", devServer),
		})
	})
	until, err := f.st.Approvals.WindowUntil(ctx, agent.ID, devOffice)
	if err != nil || until == nil || !until.Equal(testNow.Add(900*time.Second)) {
		t.Fatalf("window until: %v %v", until, err)
	}

	// The rules still decide first: a window never allows what they deny.
	must(f.st.ConnectionACLs.Create(ctx, &store.ConnectionACL{Name: "agent no office", Action: store.ACLActionDeny,
		Priority: 5, Enabled: true, UserID: &agent.ID, DeviceGroupID: ptr(f.groups["office"])}))
	t.Run("rules deny despite window", func(t *testing.T) {
		f.run(t, []authzCase{{name: "denied by rule", token: "agent", target: devOffice,
			reason: "Denied by access rule agent no office", cause: CauseRule, user: "agent", rule: "agent no office"}})
	})
	must(f.st.ConnectionACLs.Create(ctx, &store.ConnectionACL{Name: "agent office", Action: store.ACLActionAllow,
		Priority: 1, Enabled: true, UserID: &agent.ID, DeviceGroupID: ptr(f.groups["office"]),
		ControlRoleID: &f.roles["View Only"].ID}))
	t.Run("role still applies in the window", func(t *testing.T) {
		f.run(t, []authzCase{
			{name: "terminal forbidden by role", token: "agent", target: devOffice, conn: ConnTerminal,
				reason: "Terminal is not allowed by control role View Only", cause: CauseConnType, user: "agent",
				rule: "agent office", role: "View Only"},
			{name: "view allowed", token: "agent", target: devOffice, allow: true, perms: permsViewOnly, cause: CauseRule,
				user: "agent", rule: "agent office", role: "View Only"},
		})
	})

	// The global switch turns it all off at once.
	enforce = false
	t.Run("switch off", func(t *testing.T) {
		f.run(t, []authzCase{{name: "no window needed", token: "agent", target: devServer, reason: ReasonDefaultDeny,
			cause: CauseDefaultDeny, user: "agent"}})
	})
	enforce = true

	// An admin closes the window early.
	must(f.st.Approvals.CloseWindow(ctx, id))
	t.Run("closed window", func(t *testing.T) {
		f.run(t, []authzCase{{name: "after close", token: "agent", target: devOffice, reason: ReasonNoWindow,
			cause: CauseNoWindow, user: "agent", rule: "agent office", role: "View Only"}})
	})
	if err := f.st.Approvals.CloseWindow(ctx, id); err != store.ErrConflict {
		t.Fatalf("close twice: %v", err)
	}
	_ = plain
}

func TestAccessWindowExpires(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := testNow
	st := f.st.WithClock(func() time.Time { return now })
	f.svc.Store = st
	f.svc.Windows = StoreWindows{Approvals: st.Approvals, Enforce: func(context.Context) bool { return true }}
	u := &store.User{Username: "agent", IsService: true}
	if err := st.Users.Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := st.Users.SetAccessWindows(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	// Window mode is for service accounts only.
	if err := st.Users.SetAccessWindows(ctx, f.users["alice"].ID, true); err != store.ErrServiceAccount {
		t.Fatalf("person in window mode: %v", err)
	}
	tok, _ := f.svc.JWT.Mint(uint32(u.ID), testNow.Add(time.Hour))
	ap := &store.Approval{ID: "apr_expiring_window_0001", RequesterUserID: &u.ID, Summary: "x", Level: "read",
		Targets: []string{devOffice}, TargetsSHA256: strings.Repeat("a", 64), ArgsSHA256: strings.Repeat("b", 64),
		ExpiresAt: now.Add(10 * time.Minute), WindowSeconds: 60}
	if err := st.Approvals.Create(ctx, ap); err != nil {
		t.Fatal(err)
	}
	if err := st.Approvals.Decide(ctx, ap.ID, true, f.users["admin"].ID, "admin", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Approvals.Consume(ctx, ap.ID, u.ID, ap.ArgsSHA256, ap.TargetsSHA256); err != nil {
		t.Fatal(err)
	}
	try := func() Decision {
		d, err := f.svc.Authorize(ctx, Request{TargetID: devOffice, Token: tok})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := try(); !d.Allow {
		t.Fatalf("inside the window: %+v", d)
	}
	now = now.Add(59 * time.Second)
	if d := try(); !d.Allow {
		t.Fatalf("just before the end: %+v", d)
	}
	now = now.Add(time.Second)
	if d := try(); d.Allow || d.Reason != ReasonNoWindow {
		t.Fatalf("at the end: %+v", d)
	}
}
