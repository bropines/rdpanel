package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/bropines/rdpanel/internal/db"
)

// AgentAuditEntry is a row of agent_audit: one record of an agent's own
// journal (what it ran, where, the decision and outcome), sent by the agent.
// EventID is the agent's id of the record; (UserID, EventID) is unique, so a
// resent record is ignored.
type AgentAuditEntry struct {
	ID         int64
	EventID    string
	UserID     *int64
	UserName   string
	OccurredAt time.Time
	ReceivedAt time.Time
	Actor      string
	Tool       string
	Level      string
	Decision   string
	ApprovedBy string
	Targets    []string
	Error      string
	// Record is the whole record as the agent sent it (a JSON object).
	Record json.RawMessage
}

// AgentAudits is the agent_audit repository.
type AgentAudits struct {
	q   db.Querier
	d   *db.DB
	now func() time.Time
}

// InsertBatch stores entries of user (one agent) in one transaction and
// returns how many were new and how many were already stored (same
// event_id). ReceivedAt is set.
func (r *AgentAudits) InsertBatch(ctx context.Context, userID int64, userName string, entries []AgentAuditEntry) (accepted, duplicates int, err error) {
	now := toMs(r.now())
	err = r.d.WithTx(ctx, func(tx *sql.Tx) error {
		q := r.d.Wrap(tx)
		accepted, duplicates = 0, 0
		for i := range entries {
			e := &entries[i]
			targets := e.Targets
			if targets == nil {
				targets = []string{}
			}
			tj, _ := json.Marshal(targets)
			res, err := q.ExecContext(ctx, `INSERT INTO agent_audit (event_id, user_id, user_name, occurred_at, received_at,
				actor, tool, level, decision, approved_by, targets, error, record)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (user_id, event_id) DO NOTHING`,
				e.EventID, userID, userName, toMs(e.OccurredAt), now, e.Actor, e.Tool, e.Level, e.Decision, e.ApprovedBy,
				string(tj), e.Error, string(e.Record))
			if err != nil {
				return mapErr(err)
			}
			if n, _ := res.RowsAffected(); n == 1 {
				accepted++
			} else {
				duplicates++
			}
		}
		return nil
	})
	return accepted, duplicates, err
}

// AgentAuditQuery filters ListPanel.
type AgentAuditQuery struct {
	AuditQuery
	UserID   *int64
	Tool     string
	Decision string
	// Target matches entries that list this device id.
	Target string
}

// ListPanel returns a page of agent audit entries and the total.
func (r *AgentAudits) ListPanel(ctx context.Context, f AgentAuditQuery) ([]*AgentAuditEntry, int, error) {
	w := &whereBuilder{}
	w.timeRange("occurred_at", f.AuditQuery)
	if f.UserID != nil {
		w.add("user_id = ?", *f.UserID)
	}
	if f.Tool != "" {
		w.add("tool = ?", f.Tool)
	}
	if f.Decision != "" {
		w.add("decision = ?", f.Decision)
	}
	if f.Target != "" {
		b, _ := json.Marshal(f.Target)
		w.add(`targets LIKE ? ESCAPE '\'`, "%"+escapeLike(string(b))+"%")
	}
	w.like(f.Q, "user_name", "actor", "tool", "decision", "approved_by", "error", "targets")
	total, err := countRows(ctx, r.q, "agent_audit", w)
	if err != nil {
		return nil, 0, err
	}
	rows, err := r.q.QueryContext(ctx, `SELECT id, event_id, user_id, user_name, occurred_at, received_at, actor, tool,
		level, decision, approved_by, targets, error, record FROM agent_audit`+w.String()+
		orderBy("occurred_at", "id", f.Desc)+` LIMIT ? OFFSET ?`, pageArgs(w, f.AuditQuery)...)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	out := []*AgentAuditEntry{}
	for rows.Next() {
		var (
			e                  AgentAuditEntry
			user               sql.NullInt64
			occurred, received int64
			targets, record    string
		)
		if err := rows.Scan(&e.ID, &e.EventID, &user, &e.UserName, &occurred, &received, &e.Actor, &e.Tool, &e.Level,
			&e.Decision, &e.ApprovedBy, &targets, &e.Error, &record); err != nil {
			return nil, 0, mapErr(err)
		}
		e.UserID = ptrID(user)
		e.OccurredAt, e.ReceivedAt = fromMs(occurred), fromMs(received)
		if json.Unmarshal([]byte(targets), &e.Targets) != nil || e.Targets == nil {
			e.Targets = []string{}
		}
		e.Record = json.RawMessage(record)
		out = append(out, &e)
	}
	return out, total, mapErr(rows.Err())
}
