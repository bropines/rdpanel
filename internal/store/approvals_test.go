package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestApprovalsConsumeOnceAndPurge(t *testing.T) {
	s, clk := newTestStore(t)
	ctx := context.Background()
	agent := &User{Username: "agent", Role: RoleUser, IsService: true}
	human := &User{Username: "root", Role: RoleAdmin}
	for _, u := range []*User{agent, human} {
		if err := s.Users.Create(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	h := strings.Repeat("a", 64)
	a := &Approval{ID: "apr_0123456789abcdef", RequesterUserID: &agent.ID, RequesterName: "agent", Summary: "s", Level: "write",
		Targets: []string{"1"}, TargetsSHA256: h, ArgsSHA256: h, ExpiresAt: clk.now().Add(time.Minute)}
	if err := s.Approvals.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Approvals.Decide(ctx, a.ID, true, agent.ID, "agent", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("self decide: %v", err)
	}
	if err := s.Approvals.Decide(ctx, a.ID, true, human.ID, "root", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Approvals.Consume(ctx, a.ID, agent.ID, h, strings.Repeat("b", 64)); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatch: %v", err)
	}
	if err := s.Approvals.Consume(ctx, a.ID, agent.ID, h, h); err != nil {
		t.Fatal(err)
	}
	if err := s.Approvals.Consume(ctx, a.ID, agent.ID, h, h); !errors.Is(err, ErrConflict) {
		t.Fatalf("twice: %v", err)
	}
	if err := s.Approvals.Consume(ctx, "apr_missing_000000", agent.ID, h, h); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	rec := json.RawMessage(`{"event_id":"e1"}`)
	if acc, dup, err := s.AgentAudits.InsertBatch(ctx, agent.ID, "agent", []AgentAuditEntry{
		{EventID: "e1", OccurredAt: clk.now(), Tool: "t", Record: rec}, {EventID: "e1", OccurredAt: clk.now(), Tool: "t", Record: rec},
	}); err != nil || acc != 1 || dup != 1 {
		t.Fatalf("insert: %d %d %v", acc, dup, err)
	}
	// Retention (365 days by default) removes both kinds.
	out, err := s.PurgeRetention(ctx, clk.now().AddDate(1, 0, 1))
	if err != nil || out[RetentionAgentAudit] != 2 {
		t.Fatalf("purge: %v %v", out, err)
	}
}
