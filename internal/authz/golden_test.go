package authz

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bropines/rdpanel/internal/store"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite testdata/human_decisions.golden")

// humanDecisions renders the decision for every human controller (all
// fixture tokens and anonymous) × device × connection type, one line each.
func humanDecisions(t *testing.T, f *fixture, phase string) []string {
	t.Helper()
	// Without access windows, and with them enforced: people get the same.
	f.svc.Windows = nil
	plain := humanDecisionsOnce(t, f, phase)
	f.svc.Windows = StoreWindows{Approvals: f.st.Approvals, Enforce: func(context.Context) bool { return true }}
	defer func() { f.svc.Windows = nil }()
	enforced := humanDecisionsOnce(t, f, phase)
	if strings.Join(plain, "|") != strings.Join(enforced, "|") {
		t.Fatalf("%s: access windows changed a decision for people", phase)
	}
	return plain
}

func humanDecisionsOnce(t *testing.T, f *fixture, phase string) []string {
	t.Helper()
	tokens := make([]string, 0, len(f.tokens)+1)
	for name := range f.tokens {
		tokens = append(tokens, name)
	}
	sort.Strings(tokens)
	tokens = append([]string{""}, tokens...)
	var out []string
	for _, name := range tokens {
		for _, dev := range []string{devOffice, devOwned, devServer, devUnknown} {
			for ct := ConnDefault; ct <= ConnTerminal; ct++ {
				tok := ""
				if name != "" {
					tok = f.tokens[name]
				}
				d, err := f.svc.Authorize(context.Background(), Request{TargetID: dev, Token: tok, ConnType: ct})
				if err != nil {
					t.Fatal(err)
				}
				who := name
				if who == "" {
					who = "-"
				}
				out = append(out, fmt.Sprintf("%s %s %s conn=%d allow=%v perms=%s cause=%s user=%d rule=%q role=%q reason=%q",
					phase, who, dev, ct, d.Allow, d.Permissions, d.Cause, d.UserID, d.Rule, d.Role, d.Reason))
			}
		}
	}
	return out
}

// TestHumanDecisionsGolden pins the decisions for people: connections of
// anyone who is not a service account in access-window mode must not change
// (docs/acl-policy.md). Regenerate only for a deliberate change:
// go test ./internal/authz -run Golden -update-golden
func TestHumanDecisionsGolden(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var lines []string
	lines = append(lines, humanDecisions(t, f, "no-rules")...)

	if err := f.st.ControlRoles.SetDefault(ctx, f.roles["View Only"].ID); err != nil {
		t.Fatal(err)
	}
	lines = append(lines, humanDecisions(t, f, "view-only-default")...)
	if err := f.st.ControlRoles.SetDefault(ctx, f.roles["Full Control"].ID); err != nil {
		t.Fatal(err)
	}

	for _, r := range []*store.ConnectionACL{
		{Name: "support office", Action: store.ACLActionAllow, Priority: 10, Enabled: true,
			UserGroupID: ptr(f.groups["support"]), DeviceGroupID: ptr(f.groups["office"]), ControlRoleID: &f.roles["Support (No Files)"].ID},
		{Name: "alice no server", Action: store.ACLActionDeny, Priority: 20, Enabled: true, UserID: &f.users["alice"].ID,
			DeviceID: &f.devs[devServer].ID},
		{Name: "alice office", Action: store.ACLActionAllow, Priority: 30, Enabled: true, UserID: &f.users["alice"].ID,
			DeviceGroupID: ptr(f.groups["office"])},
	} {
		if err := f.st.ConnectionACLs.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	lines = append(lines, humanDecisions(t, f, "rules")...)

	got := strings.Join(lines, "\n") + "\n"
	path := filepath.Join("testdata", "human_decisions.golden")
	if *updateGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		g, w := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := range g {
			if i >= len(w) || g[i] != w[i] {
				t.Fatalf("decision changed at line %d:\n got  %s\n want %s", i+1, g[i], at(w, i))
			}
		}
		t.Fatalf("decisions changed: %d lines, want %d", len(g), len(w))
	}
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return "<missing>"
}
