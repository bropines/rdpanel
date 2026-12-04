import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { BotMessageSquare, Check, TimerOff, X } from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { agentsApi, approvalKeys, type Approval, type ApprovalStatus } from "@/api/agents";
import { EmptyState, ErrorState, Mono, PageHeader, RelativeTime, useToastError } from "@/components";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Segmented, Skeleton } from "@/components/ui/misc";
import { useMe } from "@/lib/session";
import { cn } from "@/lib/utils";

type Filter = "pending" | "all";
const TARGETS_SHOWN = 12;

const statusVariant: Record<ApprovalStatus, "default" | "secondary" | "destructive" | "outline" | "success"> = {
  pending: "default",
  approved: "success",
  consumed: "secondary",
  denied: "destructive",
  expired: "outline",
};

function ApprovalCard({ a, highlight }: { a: Approval; highlight: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toastError = useToastError();
  const me = useMe();
  const [reason, setReason] = useState("");
  const [allTargets, setAllTargets] = useState(false);
  const own = a.requester.id === me.user.id;
  const decide = useMutation({
    mutationFn: (decision: "approve" | "deny") => agentsApi.decide(a.id, { decision, reason: reason.trim() }),
    onSuccess: (res) => {
      toast.success(t(res.status === "approved" ? "approvals.approvedToast" : "approvals.deniedToast"));
      void qc.invalidateQueries({ queryKey: approvalKeys.all });
    },
    onError: (e) => {
      toastError(e);
      void qc.invalidateQueries({ queryKey: approvalKeys.all });
    },
  });
  const closeWindow = useMutation({
    mutationFn: () => agentsApi.closeWindow(a.id),
    onSuccess: () => {
      toast.success(t("approvals.windowClosedToast"));
      void qc.invalidateQueries({ queryKey: approvalKeys.all });
    },
    onError: (e) => {
      toastError(e);
      void qc.invalidateQueries({ queryKey: approvalKeys.all });
    },
  });
  const windowOpen = !!a.window_until && new Date(a.window_until).getTime() > Date.now();
  const targets = allTargets ? a.targets : a.targets.slice(0, TARGETS_SHOWN);

  return (
    <Card id={`approval-${a.id}`} className={cn("space-y-3 p-4", highlight && "ring-2 ring-amber-500")} data-testid="approval">
      <div className="flex flex-wrap items-start gap-2">
        <p className="min-w-0 flex-1 whitespace-pre-wrap break-words font-medium">{a.summary}</p>
        <Badge variant="outline">{a.level}</Badge>
        <Badge variant={statusVariant[a.status]}>{t(`approvals.status.${a.status}`)}</Badge>
      </div>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
        <span>
          {t("approvals.requestedBy", { name: a.requester.name })}
          {a.actor && ` (${a.actor})`} · <RelativeTime iso={a.created_at} />
        </span>
        {(a.status === "pending" || a.status === "approved") && (
          <span>
            {t("approvals.expires")} <RelativeTime iso={a.expires_at} />
          </span>
        )}
        {a.decided_by && (
          <span>
            {t(a.status === "denied" ? "approvals.deniedBy" : "approvals.approvedBy", { name: a.decided_by.name })}
            {a.reason && `: ${a.reason}`}
          </span>
        )}
        {a.consumed_at && (
          <span>
            {t("approvals.used")} <RelativeTime iso={a.consumed_at} />
          </span>
        )}
        {windowOpen && (
          <span>
            {t("approvals.windowOpen")} <RelativeTime iso={a.window_until} />
          </span>
        )}
      </div>
      {windowOpen && me.user.role === "admin" && (
        <div>
          <Button size="sm" variant="outline" onClick={() => closeWindow.mutate()} disabled={closeWindow.isPending}>
            <TimerOff />
            {t("approvals.closeWindow")}
          </Button>
        </div>
      )}
      <div className="space-y-1">
        <div className="text-xs font-medium text-muted-foreground">{t("approvals.devices", { count: a.targets.length })}</div>
        {a.targets.length > 0 && (
          <div className="flex flex-wrap gap-1">
            {targets.map((id) => (
              <Mono key={id} className="rounded border bg-muted/40 px-1.5 py-0.5 text-xs">
                {id}
              </Mono>
            ))}
            {a.targets.length > TARGETS_SHOWN && (
              <Button size="sm" variant="ghost" className="h-6 px-2 text-xs" onClick={() => setAllTargets((v) => !v)}>
                {allTargets ? t("approvals.showLess") : t("approvals.showAll", { count: a.targets.length })}
              </Button>
            )}
          </div>
        )}
      </div>
      {a.why.length > 0 && (
        <ul className="list-inside list-disc text-xs text-muted-foreground">
          {a.why.map((w, i) => (
            <li key={i}>{w}</li>
          ))}
        </ul>
      )}
      {a.status === "pending" &&
        (own ? (
          <p className="text-xs text-muted-foreground">{t("approvals.ownRequest")}</p>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <Input
              className="h-8 min-w-0 flex-1 basis-48"
              maxLength={500}
              placeholder={t("approvals.reasonPlaceholder")}
              aria-label={t("approvals.reason")}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
            />
            <Button size="sm" onClick={() => decide.mutate("approve")} disabled={decide.isPending}>
              <Check />
              {t("approvals.approve")}
            </Button>
            <Button size="sm" variant="outline" onClick={() => decide.mutate("deny")} disabled={decide.isPending}>
              <X />
              {t("approvals.deny")}
            </Button>
          </div>
        ))}
    </Card>
  );
}

/** System → Approvals: what agents ask to do, decided by a person other than the requester. */
export function ApprovalsPage() {
  const { t } = useTranslation();
  const search = useSearch({ strict: false }) as { approval?: string };
  const focus = typeof search.approval === "string" ? search.approval : undefined;
  const [filter, setFilter] = useState<Filter>("pending");
  const q = useQuery({
    queryKey: approvalKeys.list(filter),
    queryFn: () => agentsApi.approvals({ status: filter === "pending" ? "pending" : undefined, page_size: 100 }),
  });
  // A link from a notification may point at a request outside the list.
  const focused = useQuery({
    queryKey: [...approvalKeys.all, "one", focus],
    queryFn: () => agentsApi.approval(focus!),
    enabled: !!focus && !!q.data && !q.data.items.some((a) => a.id === focus),
  });
  const items = [...(focused.data ? [focused.data] : []), ...(q.data?.items ?? [])];
  useEffect(() => {
    if (focus && items.some((a) => a.id === focus)) document.getElementById(`approval-${focus}`)?.scrollIntoView?.({ block: "center" });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focus, items.length]);

  return (
    <div>
      <PageHeader
        title={t("approvals.title")}
        description={t("approvals.description")}
        actions={
          <Segmented
            className="flex-nowrap"
            aria-label={t("approvals.filter")}
            value={filter}
            onChange={setFilter}
            options={[
              { value: "pending", label: t("approvals.filterPending") },
              { value: "all", label: t("approvals.filterAll") },
            ]}
          />
        }
      />
      {q.isLoading ? (
        <Skeleton className="h-40" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState
          icon={BotMessageSquare}
          title={filter === "pending" ? t("approvals.emptyPending") : t("approvals.empty")}
          description={t("approvals.emptyHint")}
        />
      ) : (
        <div className="space-y-3">
          {items.map((a) => (
            <ApprovalCard key={a.id} a={a} highlight={a.id === focus} />
          ))}
        </div>
      )}
    </div>
  );
}
