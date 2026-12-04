import { api, type QueryOf, type Schemas } from "@/api/client";

export type Approval = Schemas["Approval"];
export type ApprovalStatus = Approval["status"];
export type AgentAuditEntry = Schemas["AgentAuditEntry"];

/** Agent approvals (queue and decisions) and the agents' journal. */
export const agentsApi = {
  approvals: (query: QueryOf<"listApprovals">) => api.request<Schemas["ApprovalPage"]>("/approvals", { query }),
  approval: (id: string) => api.request<Approval>(`/approvals/${encodeURIComponent(id)}`),
  decide: (id: string, body: Schemas["ApprovalDecision"]) =>
    api.request<Approval>(`/approvals/${encodeURIComponent(id)}/decision`, { method: "POST", body }),
  closeWindow: (id: string) => api.request<Approval>(`/approvals/${encodeURIComponent(id)}/close-window`, { method: "POST" }),
  audit: (query: QueryOf<"listAgentAudit">) => api.request<Schemas["AgentAuditPage"]>("/audit/agents", { query }),
};

export const approvalKeys = {
  all: ["approvals"] as const,
  list: (status: string) => ["approvals", "list", status] as const,
  pendingCount: ["approvals", "pending-count"] as const,
};
