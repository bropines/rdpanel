package adminapi

// GET /auth/me/access: the devices the caller may connect to and the control
// role each connection runs under, decided by authz exactly as hbbs gets it
// from /internal/hbbs/authorize. It is the inventory of a non-admin user
// (an AI agent such as RdMCP among them), whose /devices only lists the
// devices it owns.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/bropines/rdpanel/internal/authz"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
)

type controlCapabilitiesDTO struct {
	KeyboardMouse bool `json:"keyboard_mouse"`
	Clipboard     bool `json:"clipboard"`
	FileTransfer  bool `json:"file_transfer"`
	Audio         bool `json:"audio"`
	TCPTunneling  bool `json:"tcp_tunneling"`
	Terminal      bool `json:"terminal"`
	Restart       bool `json:"restart"`
}

func newControlCapabilities(r *store.ControlRole) controlCapabilitiesDTO {
	if r == nil {
		return controlCapabilitiesDTO{true, true, true, true, true, true, true}
	}
	return controlCapabilitiesDTO{KeyboardMouse: r.AllowKeyboardMouse, Clipboard: r.AllowClipboard,
		FileTransfer: r.AllowFileTransfer, Audio: r.AllowAudio, TCPTunneling: r.AllowTCPTunneling,
		Terminal: r.AllowTerminal, Restart: r.AllowRestart}
}

type bookRefDTO struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Personal bool   `json:"personal"`
}

// deviceAccessDTO is components.schemas.DeviceAccess.
type deviceAccessDTO struct {
	ID                int64                  `json:"id"`
	RustdeskID        string                 `json:"rustdesk_id"`
	Hostname          string                 `json:"hostname"`
	Alias             string                 `json:"alias"`
	OS                string                 `json:"os"`
	OSFamily          string                 `json:"os_family"`
	OSUsername        string                 `json:"os_username"`
	ClientVersion     string                 `json:"client_version"`
	CPU               string                 `json:"cpu"`
	Memory            string                 `json:"memory"`
	Owner             *userRefDTO            `json:"owner"`
	DeviceGroup       *groupRefDTO           `json:"device_group"`
	Strategy          *groupRefDTO           `json:"strategy"`
	Online            bool                   `json:"online"`
	OnlineSince       *time.Time             `json:"online_since"`
	NotRegistered     bool                   `json:"not_registered"`
	LastSeenAt        *time.Time             `json:"last_seen_at"`
	LastSeenIP        *string                `json:"last_seen_ip"`
	SysinfoAt         *time.Time             `json:"sysinfo_at"`
	WindowRequired    bool                   `json:"window_required"`
	WindowUntil       *time.Time             `json:"window_until"`
	Cause             string                 `json:"cause"`
	Rule              *string                `json:"rule"`
	Role              *string                `json:"role"`
	Capabilities      controlCapabilitiesDTO `json:"capabilities"`
	Tags              []string               `json:"tags"`
	Books             []bookRefDTO           `json:"books"`
	PasswordAvailable bool                   `json:"password_available"`
}

// bookInfo is what the caller's address books say about one device.
type bookInfo struct {
	tags     []string
	books    []bookRefDTO
	password bool
}

func (a *resources) handleMyAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := CurrentUser(ctx)
	q := newQuery(r)
	pg := q.paging()
	p := a.deviceSearch(q, user)
	p.Sort, p.Desc = q.sort("-last_seen_at", deviceSorts...)
	if !q.ok(w) {
		return
	}
	a.onlineSet(&p)
	// Collect first: deciding may query roles, which must not run while the
	// device rows are still open.
	var devs []*store.Device
	if err := a.d.Store.Devices.SearchEach(ctx, p, func(d *store.Device) error {
		devs = append(devs, d)
		return nil
	}); err != nil {
		a.fail500(w, r, "my access", err)
		return
	}
	dc, err := authz.NewDecider(ctx, a.d.Store.ConnectionACLs, user)
	if err != nil {
		a.fail500(w, r, "my access", err)
		return
	}
	type allowed struct {
		d    *store.Device
		dec  authz.Decision
		role *store.ControlRole
	}
	var ok []allowed
	for _, d := range devs {
		dec, err := dc.Decide(ctx, d, authz.ConnDefault)
		if err != nil {
			a.fail500(w, r, "my access", err)
			return
		}
		if !dec.Allow {
			continue
		}
		role, err := dc.RoleFor(ctx, d)
		if err != nil {
			a.fail500(w, r, "my access", err)
			return
		}
		ok = append(ok, allowed{d, dec, role})
	}
	total := len(ok)
	start := min(pg.offset(), total)
	end := min(start+pg.Size, total)
	ok = ok[start:end]

	books, err := a.bookInfo(ctx, user.ID)
	if err != nil {
		a.fail500(w, r, "my access", err)
		return
	}
	// Access windows: with window mode on, the device also needs an open window.
	win := authz.WindowRequired(ctx, authz.StoreWindows{Approvals: a.d.Store.Approvals, Enforce: a.d.rt().AgentWindowsEnforced}, user)
	var open map[string]time.Time
	if win {
		if open, err = a.d.Store.Approvals.OpenWindows(ctx, user.ID); err != nil {
			a.fail500(w, r, "my access", err)
			return
		}
	}
	now := a.d.Store.Now()
	out := make([]deviceAccessDTO, 0, len(ok))
	for _, x := range ok {
		dd := a.newDeviceDTO(x.d, nil, now)
		o := deviceAccessDTO{ID: dd.ID, RustdeskID: dd.RustdeskID, Hostname: dd.Hostname, Alias: dd.Alias, OS: dd.OS,
			OSFamily: dd.OSFamily, OSUsername: dd.OSUsername, ClientVersion: dd.ClientVersion, CPU: dd.CPU,
			Memory: dd.Memory, Owner: dd.Owner, DeviceGroup: dd.DeviceGroup, Strategy: dd.Strategy, Online: dd.Online,
			OnlineSince: dd.OnlineSince, NotRegistered: dd.NotRegistered, LastSeenAt: dd.LastSeenAt,
			LastSeenIP: dd.LastSeenIP, SysinfoAt: dd.SysinfoAt, Cause: x.dec.Cause, Capabilities: newControlCapabilities(x.role),
			Tags: []string{}, Books: []bookRefDTO{}}
		o.WindowRequired = win
		if end, found := open[x.d.RustdeskID]; found {
			o.WindowUntil = &end
		}
		if x.dec.Rule != "" {
			o.Rule = &x.dec.Rule
		}
		if x.role != nil {
			o.Role = &x.role.Name
		}
		if b, ok := books[x.d.RustdeskID]; ok {
			o.Tags, o.Books, o.PasswordAvailable = b.tags, b.books, b.password
		}
		out = append(out, o)
	}
	httpx.WriteJSON(w, http.StatusOK, newListPage(out, total, pg))
}

// bookInfo indexes the entries of userID's personal book and of the shared
// books the user can see by RustDesk id.
func (a *resources) bookInfo(ctx context.Context, userID int64) (map[string]*bookInfo, error) {
	ab := a.d.Store.AddressBooks
	var books []store.SharedBook // own personal book first (Scope nil: every entry)
	if b, err := ab.GetPersonal(ctx, userID); err == nil {
		books = append(books, store.SharedBook{AddressBook: b})
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	for offset := 0; ; {
		page, total, err := ab.ListShared(ctx, userID, 500, offset)
		if err != nil {
			return nil, err
		}
		books = append(books, page...)
		offset += len(page)
		if len(page) == 0 || offset >= total {
			break
		}
	}
	out := map[string]*bookInfo{}
	for _, b := range books {
		ref := bookRefDTO{ID: b.ID, Name: b.Name, Personal: b.IsPersonal}
		for offset := 0; ; {
			entries, total, err := ab.ListEntriesScoped(ctx, b.ID, b.Scope, 1000, offset)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				bi := out[e.RustdeskID]
				if bi == nil {
					bi = &bookInfo{}
					out[e.RustdeskID] = bi
				}
				bi.books = append(bi.books, ref)
				for _, t := range e.Tags {
					if !slices.Contains(bi.tags, t) {
						bi.tags = append(bi.tags, t)
					}
				}
				if e.Password != "" || e.Hash != "" || (!b.IsPersonal && b.DefaultPassword != "") {
					bi.password = true
				}
			}
			offset += len(entries)
			if len(entries) == 0 || offset >= total {
				break
			}
		}
	}
	return out, nil
}
