package store

import (
	"context"
	"testing"
	"time"
)

func TestRetentionDays(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	days, err := s.Settings.RetentionDays(ctx)
	if err != nil || days[RetentionAdminAudit] != RetentionDefaults[RetentionAdminAudit] || len(days) != 7 {
		t.Fatalf("default: %v %v", days, err)
	}
	if err := s.Settings.Set(ctx, SettingRetentionLoginEvents, 7, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Settings.Set(ctx, SettingRetentionAdminAudit, 0, nil); err != nil {
		t.Fatal(err)
	}
	days, _ = s.Settings.RetentionDays(ctx)
	if days[RetentionLoginEvents] != 7 || days[RetentionAdminAudit] != 0 ||
		days[RetentionAlarmAudits] != RetentionDefaults[RetentionAlarmAudits] {
		t.Fatalf("settings: %v", days)
	}
	for _, c := range RetentionCategories() {
		if RetentionSettingKey(c) == "" || RetentionDefaults[c] == 0 {
			t.Fatalf("category %s", c)
		}
	}
}

func TestClientTokenLifetimes(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	if tok, jwt := s.Settings.ClientTokenLifetimes(ctx, 10*time.Hour, 10*time.Hour); tok != 10*time.Hour || jwt != 10*time.Hour {
		t.Fatalf("default: %v %v", tok, jwt)
	}
	_ = s.Settings.Set(ctx, SettingClientTokenLifetimeH, 2, nil)
	if tok, jwt := s.Settings.ClientTokenLifetimes(ctx, 10*time.Hour, 10*time.Hour); tok != 2*time.Hour || jwt != 2*time.Hour {
		t.Fatalf("setting: %v %v", tok, jwt)
	}
	if tok, jwt := s.Settings.ClientTokenLifetimes(ctx, 10*time.Hour, 5*time.Hour); tok != 2*time.Hour || jwt != 5*time.Hour {
		t.Fatalf("explicit jwt lifetime: %v %v", tok, jwt)
	}
}

func TestPurgeRetention(t *testing.T) {
	s, clk := newTestStore(t)
	ctx := context.Background()
	old := clk.now().Add(-40 * 24 * time.Hour)
	veryOld := clk.now().Add(-70 * 24 * time.Hour)
	ended := old.Add(time.Hour)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for c, d := range map[string]int{RetentionLoginEvents: 30, RetentionConnectionAudits: 30, RetentionFileTransferAudits: 30,
		RetentionAlarmAudits: 30, RetentionAdminAudit: 0, RetentionPunchRequests: 30} {
		must(s.Settings.Set(ctx, RetentionSettingKey(c), d, nil))
	}
	must(s.LoginEvents.Record(ctx, &LoginEvent{Method: LoginMethodPassword, CreatedAt: old}))
	must(s.LoginEvents.Record(ctx, &LoginEvent{Method: LoginMethodPassword}))
	must(s.ConnectionAudits.Create(ctx, &ConnectionAudit{DeviceID: "1", StartedAt: old, EndedAt: &ended}))
	must(s.ConnectionAudits.Create(ctx, &ConnectionAudit{DeviceID: "2", StartedAt: old}))     // open: kept (< 2x)
	must(s.ConnectionAudits.Create(ctx, &ConnectionAudit{DeviceID: "3", StartedAt: veryOld})) // open but > 2x
	must(s.FileTransferAudits.Create(ctx, &FileTransferAudit{DeviceID: "1", CreatedAt: old}))
	must(s.AlarmAudits.Create(ctx, &AlarmAudit{DeviceID: "1", CreatedAt: old}))
	must(s.AdminAudit.Record(ctx, &AuditEntry{Action: "x.y", CreatedAt: old}))
	must(s.PunchRequests.Insert(ctx, []PunchRequest{{At: old, FromIP: "1.1.1.1", ToRustdeskID: "1"}, {At: clk.now(), FromIP: "1.1.1.1", ToRustdeskID: "2"}}))

	n, err := s.PurgeRetention(ctx, clk.now())
	if err != nil {
		t.Fatal(err)
	}
	wantN := map[string]int64{RetentionLoginEvents: 1, RetentionConnectionAudits: 2, RetentionFileTransferAudits: 1,
		RetentionAlarmAudits: 1, RetentionPunchRequests: 1}
	for k, v := range wantN {
		if n[k] != v {
			t.Fatalf("%s purged %d, want %d (%v)", k, n[k], v, n)
		}
	}
	if _, ok := n[RetentionAdminAudit]; ok {
		t.Fatalf("0 days must keep forever: %v", n)
	}
	if rows, total, _ := s.PunchRequests.ListPanel(ctx, AuditQuery{}); total != 1 || rows[0].ToRustdeskID != "2" {
		t.Fatalf("punch requests left: %v", rows)
	}
}

func TestBookNameUniquenessAndShares(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	u := &User{Username: "o"}
	if err := s.Users.Create(ctx, u); err != nil {
		t.Fatal(err)
	}
	a := &AddressBook{OwnerUserID: u.ID, Name: "Team"}
	if err := s.AddressBooks.CreateShared(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.AddressBooks.CreateShared(ctx, &AddressBook{OwnerUserID: u.ID, Name: "TEAM"}); err == nil {
		t.Fatal("duplicate shared name accepted")
	}
	g := &UserGroup{Name: "g"}
	if err := s.UserGroups.Create(ctx, g); err != nil {
		t.Fatal(err)
	}
	sh, err := s.AddressBooks.CreateShare(ctx, a.ID, nil, &g.ID, ABRead, nil)
	if err != nil || sh.GranteeName != "g" || sh.Permission != ABRead {
		t.Fatalf("share: %+v %v", sh, err)
	}
	if _, err := s.AddressBooks.CreateShare(ctx, a.ID, nil, &g.ID, ABFull, nil); err == nil {
		t.Fatal("duplicate share accepted")
	}
	// The SQL rule (ListBooks) agrees with Permission for a group member.
	m := &User{Username: "m", UserGroupID: &g.ID}
	if err := s.Users.Create(ctx, m); err != nil {
		t.Fatal(err)
	}
	items, total, err := s.AddressBooks.ListBooks(ctx, BookListFilter{ViewerID: m.ID})
	perm, _ := s.AddressBooks.Permission(ctx, a, m.ID)
	if err != nil || total != 1 || items[0].Rule != perm || perm != ABRead || items[0].ShareCount != 1 {
		t.Fatalf("list %+v total %d perm %v err %v", items, total, perm, err)
	}
}

// TestSharedPersonalBookScope: a personal book shared by tag appears in
// ListShared read-only with a scope, and scoped reads return only the
// entries with that tag (the client API and the web client read this way).
func TestSharedPersonalBookScope(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	owner, reader := &User{Username: "owner"}, &User{Username: "reader"}
	for _, u := range []*User{owner, reader} {
		if err := s.Users.Create(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	pb, err := s.AddressBooks.EnsurePersonal(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	tags := func(v ...string) ABEntryPatch { return ABEntryPatch{Tags: &v} }
	for id, p := range map[string]ABEntryPatch{"1": tags("agent", "lab"), "2": tags("home"), "3": tags()} {
		if _, err := s.AddressBooks.UpsertEntry(ctx, pb.ID, id, p); err != nil {
			t.Fatal(err)
		}
	}
	if got, _, _ := s.AddressBooks.ListShared(ctx, reader.ID, 10, 0); len(got) != 0 {
		t.Fatalf("not shared yet: %v", got)
	}
	all, _ := s.AddressBooks.ListTags(ctx, pb.ID)
	var agent int64
	for _, tg := range all {
		if tg.Name == "agent" {
			agent = tg.ID
		}
	}
	if _, err := s.AddressBooks.CreateShare(ctx, pb.ID, &reader.ID, nil, ABRead, &agent); err != nil {
		t.Fatal(err)
	}
	got, total, err := s.AddressBooks.ListShared(ctx, reader.ID, 10, 0)
	if err != nil || total != 1 || len(got) != 1 {
		t.Fatalf("shared: %v %d %v", got, total, err)
	}
	sb := got[0]
	if sb.Rule != ABRead || sb.Name != "owner (personal)" || sb.Scope == nil || len(sb.Scope.TagIDs) != 1 {
		t.Fatalf("shared book: %+v scope %+v", sb.AddressBook, sb.Scope)
	}
	entries, n, err := s.AddressBooks.ListEntriesScoped(ctx, pb.ID, sb.Scope, 0, 0)
	if err != nil || n != 1 || len(entries) != 1 || entries[0].RustdeskID != "1" || len(entries[0].Tags) != 1 {
		t.Fatalf("scoped entries: %v %d %v", entries, n, err)
	}
	if perm, _ := s.AddressBooks.Permission(ctx, pb, reader.ID); perm != ABRead {
		t.Fatalf("permission %v", perm)
	}
	e2, _ := s.AddressBooks.GetEntry(ctx, pb.ID, "2")
	if in, err := s.AddressBooks.InScope(ctx, sb.Scope, e2.ID); err != nil || in {
		t.Fatalf("entry 2 in scope: %v %v", in, err)
	}
	// The owner's own view is never scoped.
	if sc, _ := s.AddressBooks.Scope(ctx, pb, owner.ID); sc != nil {
		t.Fatalf("owner scope %+v", sc)
	}
}
