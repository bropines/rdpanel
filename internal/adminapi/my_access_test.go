package adminapi

import (
	"net/http"
	"slices"
	"testing"

	"github.com/bropines/rdpanel/internal/store"
)

func TestMyAccess(t *testing.T) {
	e := newB2Env(t, b2opts{})
	ctx := e.ctx
	admin, _ := e.as("ma_admin", store.RoleAdmin)
	agent, agentRow := e.as("rdmcp-agent", store.RoleUser)
	_, bob := e.as("ma_bob", store.RoleUser)
	adminRow, _ := e.st.Users.GetByUsername(ctx, "ma_admin")

	test := &store.DeviceGroup{Name: "Test"}
	acct := &store.DeviceGroup{Name: "Accounting"}
	for _, g := range []*store.DeviceGroup{test, acct} {
		if err := e.st.DeviceGroups.Create(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	dev := func(id string, group *store.DeviceGroup, owner *store.User) {
		d := &store.Device{RustdeskID: id, Hostname: "host-" + id, OS: "windows / Windows 11"}
		if group != nil {
			d.DeviceGroupID = &group.ID
		}
		if owner != nil {
			d.OwnerUserID = &owner.ID
		}
		if err := e.st.Devices.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	dev("100000001", test, nil)
	dev("100000002", acct, nil)
	dev("100000003", nil, agentRow) // the agent's own device
	dev("100000004", nil, bob)      // nobody grants the agent this one

	exec := &store.ControlRole{Name: "agent-exec", AllowFileTransfer: true, AllowTerminal: true}
	read := &store.ControlRole{Name: "agent-read", AllowFileTransfer: true}
	for _, r := range []*store.ControlRole{exec, read} {
		if err := e.st.ControlRoles.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, rule := range []*store.ConnectionACL{
		{Name: "agent test", UserID: &agentRow.ID, DeviceGroupID: &test.ID, ControlRoleID: &exec.ID,
			Action: store.ACLActionAllow, Priority: 10, Enabled: true},
		{Name: "agent accounting", UserID: &agentRow.ID, DeviceGroupID: &acct.ID, ControlRoleID: &read.ID,
			Action: store.ACLActionAllow, Priority: 20, Enabled: true},
	} {
		if err := e.st.ConnectionACLs.Create(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}

	// A shared book with a password for 100000001, and the agent's personal book.
	fleet := &store.AddressBook{OwnerUserID: adminRow.ID, Name: "Fleet"}
	if err := e.st.AddressBooks.CreateShared(ctx, fleet); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddressBooks.CreateShare(ctx, fleet.ID, &agentRow.ID, nil, store.ABRead, nil); err != nil {
		t.Fatal(err)
	}
	secret, tags := "s3cret-device-pw", []string{"kassa"}
	if _, err := e.st.AddressBooks.UpsertEntry(ctx, fleet.ID, "100000001", store.ABEntryPatch{Password: &secret, Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	personal, err := e.st.AddressBooks.EnsurePersonal(ctx, agentRow.ID)
	if err != nil {
		t.Fatal(err)
	}
	mine := []string{"mine", "kassa"}
	if _, err := e.st.AddressBooks.UpsertEntry(ctx, personal.ID, "100000001", store.ABEntryPatch{Tags: &mine}); err != nil {
		t.Fatal(err)
	}

	code, m, _ := agent.do("GET", "/auth/me/access?sort=rustdesk_id", nil)
	want(t, "agent access", code, http.StatusOK, m)
	items := b2bItems(m)
	if b2bNum(m["total"]) != 3 || len(items) != 3 {
		t.Fatalf("agent sees %v", m)
	}
	byID := map[string]map[string]any{}
	for _, it := range items {
		byID[it["rustdesk_id"].(string)] = it
	}
	if _, ok := byID["100000004"]; ok {
		t.Fatal("a denied device is listed")
	}
	d1, d2, d3 := byID["100000001"], byID["100000002"], byID["100000003"]
	caps := func(it map[string]any) map[string]any { return it["capabilities"].(map[string]any) }
	if d1["cause"] != "rule" || d1["rule"] != "agent test" || d1["role"] != "agent-exec" ||
		caps(d1)["terminal"] != true || caps(d1)["file_transfer"] != true || caps(d1)["restart"] != false ||
		caps(d1)["keyboard_mouse"] != false {
		t.Fatalf("d1 %v", d1)
	}
	if d1["password_available"] != true || !hasStr(d1["tags"], "kassa") || !hasStr(d1["tags"], "mine") ||
		len(d1["tags"].([]any)) != 2 || len(d1["books"].([]any)) != 2 {
		t.Fatalf("d1 books %v", d1)
	}
	if d1["device_group"].(map[string]any)["name"] != "Test" || d1["os_family"] != "windows" || d1["hostname"] != "host-100000001" {
		t.Fatalf("d1 device fields %v", d1)
	}
	if d2["role"] != "agent-read" || caps(d2)["terminal"] != false || caps(d2)["file_transfer"] != true ||
		d2["password_available"] != false || len(d2["tags"].([]any)) != 0 {
		t.Fatalf("d2 %v", d2)
	}
	if d3["cause"] != "owner" || d3["rule"] != nil || d3["owner"].(map[string]any)["username"] != "rdmcp-agent" || d1["owner"] != nil {
		t.Fatalf("d3 %v", d3)
	}
	_, raw := agent.b2bRaw("GET", "/auth/me/access", nil)
	noSecret(t, "me/access", raw, secret)

	// Filters and paging work on the allowed set.
	code, m, _ = agent.do("GET", "/auth/me/access?device_group="+idStr(test.ID), nil)
	want(t, "filtered", code, http.StatusOK, m)
	if b2bNum(m["total"]) != 1 || b2bItems(m)[0]["rustdesk_id"] != "100000001" {
		t.Fatalf("group filter %v", m)
	}
	code, m, _ = agent.do("GET", "/auth/me/access?sort=rustdesk_id&page=2&page_size=2", nil)
	want(t, "paged", code, http.StatusOK, m)
	if b2bNum(m["total"]) != 3 || len(b2bItems(m)) != 1 || b2bItems(m)[0]["rustdesk_id"] != "100000003" {
		t.Fatalf("paging %v", m)
	}
	code, m, _ = agent.do("GET", "/auth/me/access?device_group=x", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("bad filter: %d %v", code, m)
	}

	// The same answer hbbs gets: a deny rule for the agent hides the device.
	if err := e.st.ConnectionACLs.Create(ctx, &store.ConnectionACL{Name: "no accounting", UserID: &agentRow.ID,
		DeviceGroupID: &acct.ID, Action: store.ACLActionDeny, Priority: 5, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	code, m, _ = agent.do("GET", "/auth/me/access", nil)
	want(t, "after deny", code, http.StatusOK, m)
	ids := []string{}
	for _, it := range b2bItems(m) {
		ids = append(ids, it["rustdesk_id"].(string))
	}
	if slices.Contains(ids, "100000002") || len(ids) != 2 {
		t.Fatalf("deny rule ignored: %v", ids)
	}

	// Admins are never restricted.
	code, m, _ = admin.do("GET", "/auth/me/access", nil)
	want(t, "admin access", code, http.StatusOK, m)
	if b2bNum(m["total"]) != 4 {
		t.Fatalf("admin sees %v", m)
	}
	for _, it := range b2bItems(m) {
		if it["cause"] != "admin" || it["role"] != nil || caps(it)["restart"] != true {
			t.Fatalf("admin item %v", it)
		}
	}

	// Signed out: 401.
	if code, _, _ := e.client().do("GET", "/auth/me/access", nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
}
