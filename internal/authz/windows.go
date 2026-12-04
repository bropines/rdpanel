package authz

import (
	"context"
	"time"

	"github.com/bropines/rdpanel/internal/store"
)

// Access windows (docs/acl-policy.md#access-windows): a service account in
// window mode connects to a device only while a consumed approval of its
// own covers that device. Windows only narrow: the rules decide first.
const (
	CauseNoWindow = "no_window"
	// ReasonNoWindow is shown to the agent; agents match it exactly, so it
	// never changes.
	ReasonNoWindow = "No approved access window for this device"
)

// Windows is the access-window state.
type Windows interface {
	// Enforced is the panel setting agents.access_windows_enforce, read on
	// every call (no restart).
	Enforced(ctx context.Context) bool
	// Until is the end of the latest open window of userID that covers the
	// device, or nil.
	Until(ctx context.Context, userID int64, rustdeskID string) (*time.Time, error)
}

// StoreWindows implements Windows over the approvals table.
type StoreWindows struct {
	Approvals *store.Approvals
	// Enforce reads the global switch (nil: off).
	Enforce func(context.Context) bool
}

// Enforced implements Windows.
func (w StoreWindows) Enforced(ctx context.Context) bool {
	return w.Enforce != nil && w.Enforce(ctx)
}

// Until implements Windows.
func (w StoreWindows) Until(ctx context.Context, userID int64, rustdeskID string) (*time.Time, error) {
	return w.Approvals.WindowUntil(ctx, userID, rustdeskID)
}

// WindowRequired reports whether user's connections need an open access
// window: an active service account with access_windows on, while the
// global switch is on. People (anyone else) never do.
func WindowRequired(ctx context.Context, w Windows, user *store.User) bool {
	return w != nil && user != nil && user.IsService && user.AccessWindows && user.IsActive() && w.Enforced(ctx)
}

// ApplyWindow narrows dec, the decision for user's connection to the device
// rustdeskID: when a window is required and none is open, an allowed
// connection is denied with ReasonNoWindow. Other decisions are returned
// unchanged.
func ApplyWindow(ctx context.Context, w Windows, user *store.User, rustdeskID string, dec Decision) (Decision, error) {
	if !dec.Allow || !WindowRequired(ctx, w, user) {
		return dec, nil
	}
	until, err := w.Until(ctx, user.ID, rustdeskID)
	if err != nil {
		return Decision{}, err
	}
	if until == nil {
		return Decision{Reason: ReasonNoWindow, Cause: CauseNoWindow, UserID: user.ID, Rule: dec.Rule, Role: dec.Role}, nil
	}
	return dec, nil
}
