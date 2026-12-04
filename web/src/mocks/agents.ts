import type { components } from "@/api/schema";

type S = components["schemas"];

/** Seed data for agent approvals and the agents' journal (mock mode). */
const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const inMin = (min: number) => new Date(Date.now() + min * 60_000).toISOString();
const H = (c: string) => c.repeat(64);
const agent = { id: 90, name: "rdmcp-agent" };

export function seedApprovals(): S["Approval"][] {
  return [
    {
      id: "apr_9f1c2d3e4b5a69788796a5b4c3d2e1f0",
      status: "pending",
      actor: "claude-code",
      url: "/approvals?approval=apr_9f1c2d3e4b5a69788796a5b4c3d2e1f0",
      summary: "fleet_exec on 3 devices:\nRestart-Service Spooler",
      level: "write",
      targets: ["123456789", "234567890", "345678901"],
      targets_sha256: H("a"),
      args_sha256: H("b"),
      why: ["policy: write needs an approval", "role helpdesk: services"],
      requester: agent,
      created_at: ago(2),
      expires_at: inMin(8),
      decided_by: null,
      decided_at: null,
      reason: "",
      consumed_at: null,
      window_seconds: 900,
      window_until: null,
    },
    {
      id: "apr_0a1b2c3d4e5f60718293a4b5c6d7e8f9",
      status: "consumed",
      actor: "",
      url: "/approvals?approval=apr_0a1b2c3d4e5f60718293a4b5c6d7e8f9",
      summary:
        "An AI agent asks to run on 1 device(s), access level dangerous:\n\n  exec: winget upgrade --all\n\nDevices: office-pc\nApproval needed because: policy: dangerous",
      level: "dangerous",
      targets: ["123456789"],
      targets_sha256: H("c"),
      args_sha256: H("d"),
      why: ["policy: dangerous"],
      requester: agent,
      created_at: ago(90),
      expires_at: ago(80),
      decided_by: { id: 1, name: "admin" },
      decided_at: ago(88),
      reason: "maintenance window",
      consumed_at: ago(87),
      window_seconds: 900,
      window_until: ago(72),
    },
    {
      id: "apr_5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b",
      status: "consumed",
      actor: "claude-code",
      url: "/approvals?approval=apr_5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b",
      summary: "read window on 2 devices",
      level: "read",
      targets: ["123456789", "234567890"],
      targets_sha256: H("e"),
      args_sha256: H("f"),
      why: ["access windows: reading needs a window"],
      requester: agent,
      created_at: ago(6),
      expires_at: inMin(4),
      decided_by: { id: 1, name: "admin" },
      decided_at: ago(5),
      reason: "",
      consumed_at: ago(4),
      window_seconds: 900,
      window_until: inMin(11),
    },
  ];
}

export function seedAgentAudit(): S["AgentAuditEntry"][] {
  const rec = (i: number, tool: string, decision: string, targets: string[], extra: Partial<S["AgentAuditEntry"]> = {}): S["AgentAuditEntry"] => ({
    id: i,
    event_id: `evt-${i}`,
    user_id: agent.id,
    user_name: agent.name,
    occurred_at: ago(i * 7),
    received_at: ago(i * 7 - 1),
    actor: "claude-code",
    tool,
    level: decision === "approval_required" ? "write" : "read",
    decision,
    approved_by: "",
    targets,
    error: "",
    record: { event_id: `evt-${i}`, tool, args: tool === "fleet_exec" ? { command: "hostname" } : {}, duration_ms: 1200 + i * 10 },
    ...extra,
  });
  return [
    rec(1, "facts_collect", "allow", ["123456789", "234567890"]),
    rec(2, "fleet_exec", "allow", ["123456789"], { approved_by: "admin", level: "dangerous" }),
    rec(3, "fleet_exec", "deny", ["345678901"], { error: "blocked by policy: rm" }),
    rec(4, "device_screenshot", "allow", ["234567890"]),
    rec(5, "fleet_exec", "approval_required", ["123456789", "234567890", "345678901"]),
  ];
}
