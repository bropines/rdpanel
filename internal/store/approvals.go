package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/bropines/rdpanel/internal/db"
)

// ApprovalStatus is the effective state of an approval request.
type ApprovalStatus string

// Approval states. Expired is never stored: a pending or approved request
// past its expires_at reads as expired.
const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalConsumed ApprovalStatus = "consumed"
	ApprovalExpired  ApprovalStatus = "expired"
)

// Approval is a row of approvals: an agent's request for one call (args
// hash) on one device set (targets hash) that a person other than the
// requester approves or denies in the panel. An approved request is
// consumed once, before it expires.
type Approval struct {
	ID string
	// RequesterUserID is nil once the requester is deleted; RequesterName
	// stays.
	RequesterUserID *int64
	RequesterName   string
	// APITokenID is the token the request came with (informational).
	APITokenID *int64
	// Actor is the agent's client (e.g. its HTTP token name), informational.
	Actor   string
	Summary string
	Level   string
	Targets []string
	// TargetsSHA256 and ArgsSHA256 are lowercase hex.
	TargetsSHA256 string
	ArgsSHA256    string
	Why           []string
	// Status is the stored state; use Effective for what callers see.
	Status          ApprovalStatus
	DecidedByUserID *int64
	DecidedByName   string
	Reason          string
	CreatedAt       time.Time
	ExpiresAt       time.Time
	DecidedAt       *time.Time
	ConsumedAt      *time.Time
	// WindowSeconds is the length of the access window consuming opens;
	// WindowUntil is its end (nil until consumed).
	WindowSeconds int
	WindowUntil   *time.Time
}

// Effective returns the state at now: pending and approved requests past
// their expiry are expired.
func (a *Approval) Effective(now time.Time) ApprovalStatus {
	if (a.Status == ApprovalPending || a.Status == ApprovalApproved) && !a.ExpiresAt.After(now) {
		return ApprovalExpired
	}
	return a.Status
}

// Approvals is the approvals repository.
// Access window lengths (approvals.window_seconds). The panel settings
// agents.access_window_default_minutes / _max_minutes choose the default and
// the cap within these bounds.
const (
	DefaultWindowSeconds = 900
	MinWindowSeconds     = 60
	MaxWindowSeconds     = 86400
)

type Approvals struct {
	q   db.Querier
	now func() time.Time
}

const approvalSelect = `SELECT id, requester_user_id, requester_name, api_token_id, actor, summary, level, targets,
	targets_sha256, args_sha256, why, status, decided_by_user_id, decided_by_name, decision_reason,
	created_at, expires_at, decided_at, consumed_at, window_seconds, window_until FROM approvals`

func scanApproval(row interface{ Scan(...any) error }) (*Approval, error) {
	var (
		a                           Approval
		requester, token, decidedBy sql.NullInt64
		targets, why, status        string
		createdAt, expiresAt        int64
		decidedAt, consumedAt       sql.NullInt64
		windowUntil                 sql.NullInt64
	)
	if err := row.Scan(&a.ID, &requester, &a.RequesterName, &token, &a.Actor, &a.Summary, &a.Level, &targets, &a.TargetsSHA256,
		&a.ArgsSHA256, &why, &status, &decidedBy, &a.DecidedByName, &a.Reason, &createdAt, &expiresAt, &decidedAt,
		&consumedAt, &a.WindowSeconds, &windowUntil); err != nil {
		return nil, mapErr(err)
	}
	a.RequesterUserID, a.APITokenID, a.DecidedByUserID = ptrID(requester), ptrID(token), ptrID(decidedBy)
	a.Status = ApprovalStatus(status)
	a.CreatedAt, a.ExpiresAt = fromMs(createdAt), fromMs(expiresAt)
	a.DecidedAt, a.ConsumedAt = ptrMs(decidedAt), ptrMs(consumedAt)
	a.WindowUntil = ptrMs(windowUntil)
	if json.Unmarshal([]byte(targets), &a.Targets) != nil || a.Targets == nil {
		a.Targets = []string{}
	}
	if json.Unmarshal([]byte(why), &a.Why) != nil || a.Why == nil {
		a.Why = []string{}
	}
	return &a, nil
}

// Create inserts a pending request (ID, requester, call fields, ExpiresAt);
// CreatedAt and Status are set.
func (r *Approvals) Create(ctx context.Context, a *Approval) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = r.now()
	}
	a.Status = ApprovalPending
	if a.WindowSeconds == 0 {
		a.WindowSeconds = DefaultWindowSeconds
	}
	if a.Targets == nil {
		a.Targets = []string{}
	}
	if a.Why == nil {
		a.Why = []string{}
	}
	targets, _ := json.Marshal(a.Targets)
	why, _ := json.Marshal(a.Why)
	_, err := r.q.ExecContext(ctx, `INSERT INTO approvals (id, requester_user_id, requester_name, api_token_id, actor, summary,
		level, targets, targets_sha256, args_sha256, why, status, created_at, expires_at, window_seconds)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, nullID(a.RequesterUserID), a.RequesterName, nullID(a.APITokenID), a.Actor, a.Summary, a.Level, string(targets),
		a.TargetsSHA256, a.ArgsSHA256, string(why), string(a.Status), toMs(a.CreatedAt), toMs(a.ExpiresAt), a.WindowSeconds)
	return mapErr(err)
}

// Get returns request id.
func (r *Approvals) Get(ctx context.Context, id string) (*Approval, error) {
	return scanApproval(r.q.QueryRowContext(ctx, approvalSelect+` WHERE id = ?`, id))
}

// ApprovalQuery filters List.
type ApprovalQuery struct {
	// Status: "" (all), a stored state, or ApprovalExpired. Pending excludes
	// expired requests.
	Status ApprovalStatus
	Limit  int
	Offset int
}

// List returns requests newest first and the total.
func (r *Approvals) List(ctx context.Context, f ApprovalQuery) ([]*Approval, int, error) {
	w := &whereBuilder{}
	now := toMs(r.now())
	switch f.Status {
	case "":
	case ApprovalExpired:
		w.add("status IN ('pending', 'approved') AND expires_at <= ?", now)
	case ApprovalPending, ApprovalApproved:
		w.add("status = ? AND expires_at > ?", string(f.Status), now)
	default:
		w.add("status = ?", string(f.Status))
	}
	total, err := countRows(ctx, r.q, "approvals", w)
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.q.QueryContext(ctx, approvalSelect+w.String()+` ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		pageArgs(w, AuditQuery{Limit: f.Limit, Offset: f.Offset})...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []*Approval{}
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, mapErr(rows.Err())
}

// CountPending returns the number of pending, unexpired requests.
func (r *Approvals) CountPending(ctx context.Context) (int, error) {
	var n int
	err := r.q.QueryRowContext(ctx, `SELECT count(*) FROM approvals WHERE status = 'pending' AND expires_at > ?`,
		toMs(r.now())).Scan(&n)
	return n, mapErr(err)
}

// Decide approves or denies a pending, unexpired request on behalf of
// decider, who must not be the requester. ErrConflict: the request is no
// longer pending (decided, consumed, expired) or the decider is the
// requester; ErrNotFound: no such request.
func (r *Approvals) Decide(ctx context.Context, id string, approve bool, deciderID int64, deciderName, reason string) error {
	status := ApprovalDenied
	if approve {
		status = ApprovalApproved
	}
	now := toMs(r.now())
	res, err := r.q.ExecContext(ctx, `UPDATE approvals SET status = ?, decided_by_user_id = ?, decided_by_name = ?,
		decision_reason = ?, decided_at = ? WHERE id = ? AND status = 'pending' AND expires_at > ?
		AND (requester_user_id IS NULL OR requester_user_id <> ?)`,
		string(status), deciderID, deciderName, reason, now, id, now, deciderID)
	return r.affected(ctx, res, err, id)
}

// Consume marks an approved, unexpired request of requester as used, if
// the call and the device set match what was approved. It succeeds once:
// ErrConflict for anything else (not approved, already consumed, expired,
// another requester, a hash mismatch); ErrNotFound: no such request.
func (r *Approvals) Consume(ctx context.Context, id string, requesterID int64, argsSHA256, targetsSHA256 string) error {
	now := toMs(r.now())
	res, err := r.q.ExecContext(ctx, `UPDATE approvals SET status = 'consumed', consumed_at = ?,
		window_until = CAST(? AS BIGINT) + window_seconds * 1000
		WHERE id = ? AND status = 'approved' AND expires_at > ? AND requester_user_id = ?
		AND args_sha256 = ? AND targets_sha256 = ?`, now, now, id, now, requesterID, argsSHA256, targetsSHA256)
	return r.affected(ctx, res, err, id)
}

// CloseWindow ends the open access window of request id now.
// ErrConflict: no open window; ErrNotFound: no such request.
func (r *Approvals) CloseWindow(ctx context.Context, id string) error {
	now := toMs(r.now())
	res, err := r.q.ExecContext(ctx, `UPDATE approvals SET window_until = ?
		WHERE id = ? AND status = 'consumed' AND window_until > ?`, now, id, now)
	return r.affected(ctx, res, err, id)
}

// OpenWindows returns, for every device an open access window of userID
// covers, the latest end among those windows.
func (r *Approvals) OpenWindows(ctx context.Context, userID int64) (map[string]time.Time, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT targets, window_until FROM approvals
		WHERE requester_user_id = ? AND window_until > ? AND status = 'consumed'`, userID, toMs(r.now()))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var (
			targets string
			until   int64
		)
		if err := rows.Scan(&targets, &until); err != nil {
			return nil, mapErr(err)
		}
		var ids []string
		if json.Unmarshal([]byte(targets), &ids) != nil {
			continue
		}
		end := fromMs(until)
		for _, id := range ids {
			if cur, ok := out[id]; !ok || end.After(cur) {
				out[id] = end
			}
		}
	}
	return out, mapErr(rows.Err())
}

// WindowUntil is the end of the latest open access window of userID that
// covers device rustdeskID, or nil.
func (r *Approvals) WindowUntil(ctx context.Context, userID int64, rustdeskID string) (*time.Time, error) {
	m, err := r.OpenWindows(ctx, userID)
	if err != nil {
		return nil, err
	}
	if end, ok := m[rustdeskID]; ok {
		return &end, nil
	}
	return nil, nil
}

func (r *Approvals) affected(ctx context.Context, res sql.Result, err error, id string) error {
	if err != nil {
		return mapErr(err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := r.Get(ctx, id); err != nil {
		return err
	}
	return ErrConflict
}
