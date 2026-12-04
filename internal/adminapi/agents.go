package adminapi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/bropines/rdpanel/internal/events"
	"github.com/bropines/rdpanel/internal/httpx"
	"github.com/bropines/rdpanel/internal/store"
)

// Agent endpoints (RdMCP and similar): approval requests that a person
// approves in the panel, and the agent's own journal.
//
// The agent authenticates with an API token, normally of a service account
// with scope connect; connect tokens may POST exactly these endpoints (see
// connectMayPost). Deciding needs a panel (cookie) session of an admin who
// is not the requester: an agent never approves its own request, even with
// an admin's token.

const (
	approvalTTLDefault = 10 * time.Minute
	approvalTTLMin     = time.Minute
	approvalTTLMax     = time.Hour
	// maxPendingApprovals bounds the open requests of one requester.
	maxPendingApprovals = 20
	maxApprovalTargets  = 1000
	maxApprovalWhy      = 20

	// Agent audit ingest limits.
	maxAgentAuditBatch  = 500
	maxAgentAuditRecord = 64 << 10
	maxAgentAuditBody   = 8 << 20
	maxAgentAuditTarget = 1000
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// connectMayPost reports whether a connect-scoped API token may make this
// non-GET request: minting its client token and the agent endpoints.
func connectMayPost(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	p := r.URL.Path
	if strings.HasSuffix(p, "/auth/client-token") || strings.HasSuffix(p, "/approvals") || strings.HasSuffix(p, "/audit/external") {
		return true
	}
	return strings.HasSuffix(p, "/consume") && strings.Contains(p, "/approvals/")
}

// TargetsSHA256 is the canonical hash of a device set: sha256 over the
// sorted, de-duplicated ids joined by "\n", lowercase hex.
func TargetsSHA256(ids []string) string {
	s := slices.Clone(ids)
	slices.Sort(s)
	s = slices.Compact(s)
	sum := sha256.Sum256([]byte(strings.Join(s, "\n")))
	return hex.EncodeToString(sum[:])
}

type agentsCore struct {
	*resources
	createLimit *windowLimiter
	ingestLimit *windowLimiter
}

func registerAgents(r chi.Router, c *authCore) {
	a := &agentsCore{resources: &resources{authCore: c},
		createLimit: newWindowLimiter(30, time.Minute, c.d.Store.Now),
		ingestLimit: newWindowLimiter(120, time.Minute, c.d.Store.Now)}
	r.Group(func(r chi.Router) {
		r.Use(RequireUser)
		r.Post("/approvals", a.handleCreateApproval)
		r.Get("/approvals/{approval_id}", a.handleGetApproval)
		r.Post("/approvals/{approval_id}/consume", a.handleConsumeApproval)
		r.Post("/audit/external", a.handleIngestAgentAudit)
	})
	r.Group(func(r chi.Router) {
		r.Use(RequireAdmin)
		r.Get("/approvals", a.handleListApprovals)
		r.With(requireCookieSession).Post("/approvals/{approval_id}/decision", a.handleDecideApproval)
		r.With(requireCookieSession).Post("/approvals/{approval_id}/close-window", a.handleCloseWindow)
		r.Get("/audit/agents", a.handleListAgentAudit)
	})
}

// ---- approvals ----

type approvalPartyDTO struct {
	ID   *int64 `json:"id"`
	Name string `json:"name"`
}

// approvalDTO is components.schemas.Approval.
type approvalDTO struct {
	ID            string            `json:"id"`
	Status        string            `json:"status"`
	Actor         string            `json:"actor"`
	Summary       string            `json:"summary"`
	Level         string            `json:"level"`
	Targets       []string          `json:"targets"`
	TargetsSHA256 string            `json:"targets_sha256"`
	ArgsSHA256    string            `json:"args_sha256"`
	Why           []string          `json:"why"`
	Requester     approvalPartyDTO  `json:"requester"`
	CreatedAt     time.Time         `json:"created_at"`
	ExpiresAt     time.Time         `json:"expires_at"`
	DecidedBy     *approvalPartyDTO `json:"decided_by"`
	DecidedAt     *time.Time        `json:"decided_at"`
	Reason        string            `json:"reason"`
	ConsumedAt    *time.Time        `json:"consumed_at"`
	URL           string            `json:"url"`
	WindowSeconds int               `json:"window_seconds"`
	WindowUntil   *time.Time        `json:"window_until"`
}

func (a *agentsCore) newApprovalDTO(ap *store.Approval) approvalDTO {
	out := newApprovalDTO(ap, a.d.Store.Now())
	out.URL = a.approvalURL(ap.ID)
	return out
}

// approvalURL links to the request in the panel: absolute with a public or
// admin URL configured, a path otherwise.
func (a *agentsCore) approvalURL(id string) string {
	base := ""
	if c := a.d.Config; c != nil {
		base = c.AdminURL
		if base == "" {
			base = c.PublicURL
		}
	}
	return strings.TrimRight(base, "/") + "/approvals?approval=" + id
}

func newApprovalDTO(a *store.Approval, now time.Time) approvalDTO {
	out := approvalDTO{ID: a.ID, Status: string(a.Effective(now)), Actor: a.Actor, Summary: a.Summary, Level: a.Level, Targets: a.Targets,
		TargetsSHA256: a.TargetsSHA256, ArgsSHA256: a.ArgsSHA256, Why: a.Why,
		Requester: approvalPartyDTO{ID: a.RequesterUserID, Name: a.RequesterName}, CreatedAt: a.CreatedAt,
		ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt, Reason: a.Reason, ConsumedAt: a.ConsumedAt,
		WindowSeconds: a.WindowSeconds, WindowUntil: a.WindowUntil}
	if a.DecidedByName != "" || a.DecidedByUserID != nil {
		out.DecidedBy = &approvalPartyDTO{ID: a.DecidedByUserID, Name: a.DecidedByName}
	}
	return out
}

type approvalRequest struct {
	Actor         string   `json:"actor"`
	Summary       string   `json:"summary"`
	Level         string   `json:"level"`
	Targets       []string `json:"targets"`
	TargetsSHA256 string   `json:"targets_sha256"`
	ArgsSHA256    string   `json:"args_sha256"`
	Why           []string `json:"why"`
	TTLSeconds    *int     `json:"ttl_seconds"`
	WindowSeconds *int     `json:"window_seconds"`
}

func newApprovalID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "apr_" + hex.EncodeToString(b), nil
}

func (a *agentsCore) publishApproval(t events.Type, ap *store.Approval) {
	if a.d.Events == nil {
		return
	}
	ev := events.Approval{ID: ap.ID, Status: string(ap.Effective(a.d.Store.Now())), Summary: ap.Summary, Level: ap.Level,
		Requester: ap.RequesterName, Targets: len(ap.Targets), ExpiresAt: ap.ExpiresAt, DecidedBy: ap.DecidedByName}
	if u := a.approvalURL(ap.ID); strings.HasPrefix(u, "http") {
		ev.URL = u
	}
	a.d.Events.Publish(t, ev, events.Admins)
}

func (a *agentsCore) handleCreateApproval(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := CurrentSession(ctx)
	u := s.User
	if ok, wait := a.createLimit.allow(u.ID); !ok {
		rateLimited(w, wait)
		return
	}
	var req approvalRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	f := map[string]string{}
	req.Summary = strings.TrimSpace(req.Summary)
	if n := runes(req.Summary); n < 1 || n > 2000 {
		f["summary"] = "must be 1-2000 characters"
	}
	req.Level = strings.TrimSpace(req.Level)
	if n := runes(req.Level); n < 1 || n > 128 {
		f["level"] = "must be 1-128 characters"
	}
	req.Actor = strings.TrimSpace(req.Actor)
	if runes(req.Actor) > 128 {
		f["actor"] = "must be at most 128 characters"
	}
	if len(req.Targets) > maxApprovalTargets {
		f["targets"] = "at most 1000 devices"
	}
	for _, t := range req.Targets {
		if n := len(t); n < 1 || n > 64 || strings.TrimSpace(t) != t {
			f["targets"] = "each device id must be 1-64 characters without surrounding spaces"
			break
		}
	}
	if !sha256Hex.MatchString(req.ArgsSHA256) {
		f["args_sha256"] = "must be 64 lowercase hex characters"
	}
	if !sha256Hex.MatchString(req.TargetsSHA256) {
		f["targets_sha256"] = "must be 64 lowercase hex characters"
	} else if _, bad := f["targets"]; !bad && req.TargetsSHA256 != TargetsSHA256(req.Targets) {
		f["targets_sha256"] = `does not match targets: sha256 of the sorted, de-duplicated ids joined by "\n"`
	}
	if len(req.Why) > maxApprovalWhy {
		f["why"] = "at most 20 reasons"
	}
	for _, y := range req.Why {
		if runes(y) > 500 {
			f["why"] = "each reason must be at most 500 characters"
			break
		}
	}
	ttl := approvalTTLDefault
	if req.TTLSeconds != nil {
		ttl = time.Duration(*req.TTLSeconds) * time.Second
		if ttl < approvalTTLMin || ttl > approvalTTLMax {
			f["ttl_seconds"] = "must be between 60 and 3600"
		}
	}
	defMin, maxMin := a.d.rt().AgentWindowMinutes(r.Context())
	window := defMin * 60
	if req.WindowSeconds != nil {
		window = *req.WindowSeconds
		if window < store.MinWindowSeconds || window > maxMin*60 {
			f["window_seconds"] = "must be between 60 and " + strconv.Itoa(maxMin*60)
		}
	}
	if len(f) > 0 {
		validationFailed(w, "invalid approval request", f)
		return
	}
	n, err := a.countPendingFor(r, u.ID)
	if err != nil {
		a.fail500(w, r, "count approvals", err)
		return
	}
	if n >= maxPendingApprovals {
		conflict(w, "approval_limit", "too many pending approval requests")
		return
	}
	id, err := newApprovalID()
	if err != nil {
		a.fail500(w, r, "approval id", err)
		return
	}
	targets := slices.Clone(req.Targets)
	slices.Sort(targets)
	targets = slices.Compact(targets)
	why := req.Why
	if why == nil {
		why = []string{}
	}
	ap := &store.Approval{ID: id, RequesterUserID: &u.ID, RequesterName: u.Username, Actor: req.Actor, Summary: req.Summary,
		Level: req.Level, Targets: targets, TargetsSHA256: req.TargetsSHA256, ArgsSHA256: req.ArgsSHA256, Why: why,
		ExpiresAt: a.d.Store.Now().Add(ttl), WindowSeconds: window}
	if s.APIToken != nil {
		ap.APITokenID = &s.APIToken.ID
	}
	if err := a.d.Store.Approvals.Create(ctx, ap); err != nil {
		a.fail500(w, r, "create approval", err)
		return
	}
	a.audit(ctx, r, "approval.request", "approval", ap.ID, map[string]any{"summary": ap.Summary, "level": ap.Level,
		"targets": len(ap.Targets)})
	a.publishApproval(events.ApprovalRequested, ap)
	httpx.WriteJSON(w, http.StatusCreated, a.newApprovalDTO(ap))
}

// countPendingFor counts the open requests of a requester.
func (a *agentsCore) countPendingFor(r *http.Request, userID int64) (int, error) {
	var n int
	err := a.d.Store.Querier().QueryRowContext(r.Context(), `SELECT count(*) FROM approvals
		WHERE requester_user_id = ? AND status = 'pending' AND expires_at > ?`, userID, a.d.Store.Now().UnixMilli()).Scan(&n)
	return n, err
}

// loadApproval returns approval_id when the caller may see it (the
// requester or an admin); it writes 404 otherwise.
func (a *agentsCore) loadApproval(w http.ResponseWriter, r *http.Request) *store.Approval {
	ap, err := a.d.Store.Approvals.Get(r.Context(), chi.URLParam(r, "approval_id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w, r)
		return nil
	}
	if err != nil {
		a.fail500(w, r, "load approval", err)
		return nil
	}
	u := CurrentUser(r.Context())
	if !u.IsAdmin() && (ap.RequesterUserID == nil || *ap.RequesterUserID != u.ID) {
		httpx.NotFound(w, r)
		return nil
	}
	return ap
}

func (a *agentsCore) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	if ap := a.loadApproval(w, r); ap != nil {
		httpx.WriteJSON(w, http.StatusOK, a.newApprovalDTO(ap))
	}
}

func (a *agentsCore) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	q := newListQuery(r)
	p := q.b2bPaging()
	f := store.ApprovalQuery{Status: store.ApprovalStatus(q.enum("status", "pending", "approved", "denied", "consumed", "expired")),
		Limit: p.Size, Offset: p.offset()}
	if !q.ok(w) {
		return
	}
	rows, total, err := a.d.Store.Approvals.List(r.Context(), f)
	if err != nil {
		a.fail500(w, r, "list approvals", err)
		return
	}
	out := make([]approvalDTO, 0, len(rows))
	for _, ap := range rows {
		out = append(out, a.newApprovalDTO(ap))
	}
	httpx.WriteJSON(w, http.StatusOK, newPagedList(out, total, p))
}

type approvalDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

func (a *agentsCore) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ap := a.loadApproval(w, r)
	if ap == nil {
		return
	}
	var req approvalDecision
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	f := map[string]string{}
	if req.Decision != "approve" && req.Decision != "deny" {
		f["decision"] = "must be approve or deny"
	}
	if runes(req.Reason) > 500 {
		f["reason"] = "must be at most 500 characters"
	}
	if len(f) > 0 {
		validationFailed(w, "invalid decision", f)
		return
	}
	u := CurrentUser(ctx)
	if ap.RequesterUserID != nil && *ap.RequesterUserID == u.ID {
		httpx.WriteError(w, http.StatusForbidden, "self_approval", "the requester cannot decide their own request")
		return
	}
	if st := ap.Effective(a.d.Store.Now()); st != store.ApprovalPending {
		conflict(w, "approval_"+string(st), "the request is no longer pending: "+string(st))
		return
	}
	err := a.d.Store.Approvals.Decide(ctx, ap.ID, req.Decision == "approve", u.ID, u.Username, req.Reason)
	if errors.Is(err, store.ErrConflict) {
		conflict(w, "approval_not_pending", "the request is no longer pending")
		return
	}
	if err != nil {
		a.fail500(w, r, "decide approval", err)
		return
	}
	if ap, err = a.d.Store.Approvals.Get(ctx, ap.ID); err != nil {
		a.fail500(w, r, "load approval", err)
		return
	}
	a.audit(ctx, r, "approval."+req.Decision, "approval", ap.ID, map[string]any{"summary": ap.Summary,
		"level": ap.Level, "requester": ap.RequesterName, "targets": len(ap.Targets), "reason": req.Reason})
	a.publishApproval(events.ApprovalChanged, ap)
	httpx.WriteJSON(w, http.StatusOK, a.newApprovalDTO(ap))
}

// handleCloseWindow ends the access window an approval opened, before its
// time (admins, browser session).
func (a *agentsCore) handleCloseWindow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ap := a.loadApproval(w, r)
	if ap == nil {
		return
	}
	err := a.d.Store.Approvals.CloseWindow(ctx, ap.ID)
	if errors.Is(err, store.ErrConflict) {
		conflict(w, "approval_window_closed", "the approval has no open access window")
		return
	}
	if err != nil {
		a.fail500(w, r, "close window", err)
		return
	}
	if ap, err = a.d.Store.Approvals.Get(ctx, ap.ID); err != nil {
		a.fail500(w, r, "load approval", err)
		return
	}
	a.audit(ctx, r, "approval.window_close", "approval", ap.ID, map[string]any{"summary": ap.Summary,
		"requester": ap.RequesterName, "targets": len(ap.Targets)})
	a.publishApproval(events.ApprovalChanged, ap)
	httpx.WriteJSON(w, http.StatusOK, a.newApprovalDTO(ap))
}

type consumeRequest struct {
	ArgsSHA256    string `json:"args_sha256"`
	TargetsSHA256 string `json:"targets_sha256"`
}

func (a *agentsCore) handleConsumeApproval(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := CurrentUser(ctx)
	ap, err := a.d.Store.Approvals.Get(ctx, chi.URLParam(r, "approval_id"))
	// Only the requester consumes: everyone else sees no such request.
	if errors.Is(err, store.ErrNotFound) || (err == nil && (ap.RequesterUserID == nil || *ap.RequesterUserID != u.ID)) {
		httpx.NotFound(w, r)
		return
	}
	if err != nil {
		a.fail500(w, r, "load approval", err)
		return
	}
	var req consumeRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	f := map[string]string{}
	if !sha256Hex.MatchString(req.ArgsSHA256) {
		f["args_sha256"] = "must be 64 lowercase hex characters"
	}
	if !sha256Hex.MatchString(req.TargetsSHA256) {
		f["targets_sha256"] = "must be 64 lowercase hex characters"
	}
	if len(f) > 0 {
		validationFailed(w, "invalid consume request", f)
		return
	}
	if st := ap.Effective(a.d.Store.Now()); st != store.ApprovalApproved {
		conflict(w, "approval_"+string(st), "the request is not approved: "+string(st))
		return
	}
	if req.ArgsSHA256 != ap.ArgsSHA256 || req.TargetsSHA256 != ap.TargetsSHA256 {
		a.audit(ctx, r, "approval.mismatch", "approval", ap.ID, map[string]any{
			"args_match": req.ArgsSHA256 == ap.ArgsSHA256, "targets_match": req.TargetsSHA256 == ap.TargetsSHA256})
		httpx.WriteError(w, http.StatusUnprocessableEntity, "approval_mismatch",
			"the call or the device set differs from what was approved")
		return
	}
	err = a.d.Store.Approvals.Consume(ctx, ap.ID, u.ID, req.ArgsSHA256, req.TargetsSHA256)
	if errors.Is(err, store.ErrConflict) {
		// Lost a race: consumed or expired in between.
		conflict(w, "approval_consumed", "the approval was already used")
		return
	}
	if err != nil {
		a.fail500(w, r, "consume approval", err)
		return
	}
	if ap, err = a.d.Store.Approvals.Get(ctx, ap.ID); err != nil {
		a.fail500(w, r, "load approval", err)
		return
	}
	a.audit(ctx, r, "approval.consume", "approval", ap.ID, map[string]any{"approved_by": ap.DecidedByName})
	a.publishApproval(events.ApprovalChanged, ap)
	httpx.WriteJSON(w, http.StatusOK, a.newApprovalDTO(ap))
}

// ---- agent audit ----

// agentAuditRecord holds the fields of an agent journal record that the
// panel indexes; the record is stored whole.
type agentAuditRecord struct {
	EventID    string    `json:"event_id"`
	Time       time.Time `json:"time"`
	Actor      string    `json:"actor"`
	Tool       string    `json:"tool"`
	Level      string    `json:"level"`
	Decision   string    `json:"decision"`
	ApprovedBy string    `json:"approved_by"`
	Targets    []string  `json:"targets"`
	Error      string    `json:"error"`
}

type agentAuditBatch struct {
	Records []json.RawMessage `json:"records"`
}

type agentAuditResult struct {
	Accepted   int `json:"accepted"`
	Duplicates int `json:"duplicates"`
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func (a *agentsCore) handleIngestAgentAudit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := CurrentUser(ctx)
	if ok, wait := a.ingestLimit.allow(u.ID); !ok {
		rateLimited(w, wait)
		return
	}
	var batch agentAuditBatch
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxAgentAuditBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&batch); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "too_large", "the batch exceeds 8 MiB")
			return
		}
		badRequest(w, "invalid JSON body")
		return
	}
	if n := len(batch.Records); n < 1 || n > maxAgentAuditBatch {
		validationFailed(w, "invalid batch", map[string]string{"records": "must hold 1-500 records"})
		return
	}
	entries := make([]store.AgentAuditEntry, 0, len(batch.Records))
	seen := map[string]bool{}
	for i, raw := range batch.Records {
		field := "records[" + strconv.Itoa(i) + "]"
		raw = bytes.TrimSpace(raw)
		if len(raw) > maxAgentAuditRecord {
			validationFailed(w, "invalid record", map[string]string{field: "a record must be at most 64 KiB"})
			return
		}
		if len(raw) == 0 || raw[0] != '{' {
			validationFailed(w, "invalid record", map[string]string{field: "must be a JSON object"})
			return
		}
		var rec agentAuditRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			validationFailed(w, "invalid record", map[string]string{field: "invalid field types"})
			return
		}
		switch {
		case len(rec.EventID) < 1 || len(rec.EventID) > 128:
			validationFailed(w, "invalid record", map[string]string{field + ".event_id": "must be 1-128 characters"})
			return
		case rec.Time.IsZero():
			validationFailed(w, "invalid record", map[string]string{field + ".time": "required (RFC 3339)"})
			return
		case len(rec.Tool) < 1 || len(rec.Tool) > 128:
			validationFailed(w, "invalid record", map[string]string{field + ".tool": "must be 1-128 characters"})
			return
		case len(rec.Targets) > maxAgentAuditTarget:
			validationFailed(w, "invalid record", map[string]string{field + ".targets": "at most 1000 devices"})
			return
		}
		if seen[rec.EventID] {
			continue // the same id twice in one batch: one row
		}
		seen[rec.EventID] = true
		targets := make([]string, 0, len(rec.Targets))
		for _, t := range rec.Targets {
			targets = append(targets, clip(t, 64))
		}
		entries = append(entries, store.AgentAuditEntry{EventID: rec.EventID, OccurredAt: rec.Time.UTC(),
			Actor: clip(rec.Actor, 256), Tool: rec.Tool, Level: clip(rec.Level, 32), Decision: clip(rec.Decision, 32),
			ApprovedBy: clip(rec.ApprovedBy, 256), Targets: targets, Error: clip(rec.Error, 4000), Record: raw})
	}
	accepted, dups, err := a.d.Store.AgentAudits.InsertBatch(ctx, u.ID, u.Username, entries)
	if err != nil {
		a.fail500(w, r, "store agent audit", err)
		return
	}
	dups += len(batch.Records) - len(entries)
	httpx.WriteJSON(w, http.StatusOK, agentAuditResult{Accepted: accepted, Duplicates: dups})
}

// agentAuditDTO is components.schemas.AgentAuditEntry.
type agentAuditDTO struct {
	ID         int64           `json:"id"`
	EventID    string          `json:"event_id"`
	UserID     *int64          `json:"user_id"`
	UserName   string          `json:"user_name"`
	OccurredAt time.Time       `json:"occurred_at"`
	ReceivedAt time.Time       `json:"received_at"`
	Actor      string          `json:"actor"`
	Tool       string          `json:"tool"`
	Level      string          `json:"level"`
	Decision   string          `json:"decision"`
	ApprovedBy string          `json:"approved_by"`
	Targets    []string        `json:"targets"`
	Error      string          `json:"error"`
	Record     json.RawMessage `json:"record"`
}

func (a *agentsCore) handleListAgentAudit(w http.ResponseWriter, r *http.Request) {
	q := newListQuery(r)
	p := q.b2bPaging()
	sort := q.sort("-occurred_at", "occurred_at")
	f := store.AgentAuditQuery{AuditQuery: q.auditQuery(p, strings.HasPrefix(sort, "-")), UserID: q.int64Ptr("user_id"),
		Tool: q.str("tool"), Decision: q.str("decision"), Target: q.str("target")}
	if !q.ok(w) {
		return
	}
	rows, total, err := a.d.Store.AgentAudits.ListPanel(r.Context(), f)
	if err != nil {
		a.fail500(w, r, "list agent audit", err)
		return
	}
	out := make([]agentAuditDTO, 0, len(rows))
	for _, e := range rows {
		out = append(out, agentAuditDTO{ID: e.ID, EventID: e.EventID, UserID: e.UserID, UserName: e.UserName,
			OccurredAt: e.OccurredAt, ReceivedAt: e.ReceivedAt, Actor: e.Actor, Tool: e.Tool, Level: e.Level,
			Decision: e.Decision, ApprovedBy: e.ApprovedBy, Targets: e.Targets, Error: e.Error,
			Record: jsonObject(string(e.Record))})
	}
	httpx.WriteJSON(w, http.StatusOK, newPagedList(out, total, p))
}
