import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { Bot, BotMessageSquare, Check, Hourglass, Monitor, ShieldAlert, SquareTerminal, TimerOff, X } from "lucide-react";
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
import { useNow } from "@/lib/hooks";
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

/** The status as of now: pending and approved requests expire on the clock, not on an event. */
function liveStatus(a: Approval, now: number): ApprovalStatus {
  if ((a.status === "pending" || a.status === "approved") && new Date(a.expires_at).getTime() <= now) return "expired";
  return a.status;
}

interface ParsedSummary {
  title?: string;
  tool?: string;
  command?: string;
  devices?: string[];
}

/**
 * Splits a request's summary into a title, the command and the device names. RdMCP sends
 * "An AI agent asks to run on N device(s), access level L:\n\n  tool: command\n\nDevices: a, b
 * \nApproval needed because: ..." (level, devices and reasons are shown from their own
 * fields); any other text is a title line followed by the command.
 */
function parseSummary(s: string): ParsedSummary {
  const m = /^An AI agent asks to run on \d+ device\(s\), access level [^\n]*:\n\n([\s\S]*?)\n\nDevices: ([^\n]*)(?:\nApproval needed because: [\s\S]*)?$/.exec(s);
  if (m) {
    const body = (m[1] ?? "").replace(/^ {2}/gm, "").trim();
    const tool = /^([A-Za-z0-9_.-]+): ([\s\S]+)$/.exec(body);
    const devices = (m[2] ?? "").replace(/ and \d+ more$/, "").split(", ").filter(Boolean);
    return tool ? { tool: tool[1], command: tool[2], devices } : { command: body, devices };
  }
  const [first = "", ...rest] = s.split("\n");
  const command = rest.join("\n").trim();
  return { title: first.replace(/:\s*$/, "").trim(), command: command || undefined };
}

function formatLeft(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000));
  const h = Math.floor(s / 3600);
  const mm = String(Math.floor((s % 3600) / 60)).padStart(2, "0");
  const ss = String(s % 60).padStart(2, "0");
  return h > 0 ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

/** A ticking countdown with a bar of the time left between `from` and `until`. */
function Countdown({ label, from, until, now, tone }: { label: string; from: string; until: string; now: number; tone: "amber" | "emerald" }) {
  const start = new Date(from).getTime();
  const end = new Date(until).getTime();
  const left = end - now;
  const frac = end > start ? Math.min(1, Math.max(0, left / (end - start))) : 0;
  const low = frac < 0.2;
  return (
    <div className="min-w-0 flex-1 space-y-1">
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="text-muted-foreground">{label}</span>
        <span className={cn("font-mono text-sm font-semibold tabular-nums", low && "text-destructive")} role="timer">
          {formatLeft(left)}
        </span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-muted">
        <div
          className={cn(
            "h-full rounded-full transition-[width] duration-1000 ease-linear",
            low ? "bg-destructive" : tone === "amber" ? "bg-amber-500" : "bg-emerald-500",
          )}
          style={{ width: `${frac * 100}%` }}
        />
      </div>
    </div>
  );
}

function ApprovalCard({ a, highlight, now }: { a: Approval; highlight: boolean; now: number }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toastError = useToastError();
  const me = useMe();
  const [reason, setReason] = useState("");
  const [allTargets, setAllTargets] = useState(false);
  const own = a.requester.id === me.user.id;
  const invalidate = () => void qc.invalidateQueries({ queryKey: approvalKeys.all });
  const decide = useMutation({
    mutationFn: (decision: "approve" | "deny") => agentsApi.decide(a.id, { decision, reason: reason.trim() }),
    onSuccess: (res) => {
      toast.success(t(res.status === "approved" ? "approvals.approvedToast" : "approvals.deniedToast"));
      invalidate();
    },
    onError: (e) => {
      toastError(e);
      invalidate();
    },
  });
  const closeWindow = useMutation({
    mutationFn: () => agentsApi.closeWindow(a.id),
    onSuccess: () => {
      toast.success(t("approvals.windowClosedToast"));
      invalidate();
    },
    onError: (e) => {
      toastError(e);
      invalidate();
    },
  });
  const status = liveStatus(a, now);
  const windowOpen = !!a.window_until && new Date(a.window_until).getTime() > now;
  const targets = allTargets ? a.targets : a.targets.slice(0, TARGETS_SHOWN);
  const p = parseSummary(a.summary);
  const live = status === "pending" || status === "approved" || windowOpen;

  return (
    <Card
      id={`approval-${a.id}`}
      className={cn("overflow-hidden", highlight && "ring-2 ring-amber-500", !live && "opacity-80")}
      data-testid="approval"
    >
      <div className="flex items-start gap-3 p-4 pb-3">
        <div
          className={cn(
            "flex size-9 shrink-0 items-center justify-center rounded-full",
            status === "pending" ? "bg-amber-500/15 text-amber-600 dark:text-amber-400" : "bg-muted text-muted-foreground",
          )}
        >
          <Bot className="size-5" />
        </div>
        <div className="min-w-0 flex-1">
          <p className="break-words font-semibold leading-tight">{p.title || t("approvals.runOn", { count: a.targets.length })}</p>
          <p className="mt-1 text-xs text-muted-foreground">
            {t("approvals.requestedBy", { name: a.requester.name })}
            {a.actor && ` (${a.actor})`} · <RelativeTime iso={a.created_at} />
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap justify-end gap-1.5">
          <Badge variant="outline" className="font-mono">
            {a.level}
          </Badge>
          <Badge variant={statusVariant[status]}>{t(`approvals.status.${status}`)}</Badge>
        </div>
      </div>

      <div className="space-y-3 px-4 pb-4">
        {p.command && (
          <div className="overflow-hidden rounded-md border bg-muted/40">
            <div className="flex items-center gap-1.5 border-b px-3 py-1 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
              <SquareTerminal className="size-3.5" />
              {p.tool ?? t("approvals.command")}
            </div>
            <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all px-3 py-2 font-mono text-sm">{p.command}</pre>
          </div>
        )}

        <div className={cn("grid gap-3", a.why.length > 0 && "sm:grid-cols-2")}>
          <div className="space-y-1.5">
            <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
              <Monitor className="size-3.5" />
              {t("approvals.devices", { count: a.targets.length })}
              {p.devices && p.devices.length > 0 && <span className="truncate font-normal">· {p.devices.join(", ")}</span>}
            </div>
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
            <div className="space-y-1.5">
              <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <ShieldAlert className="size-3.5" />
                {t("approvals.whyTitle")}
              </div>
              <ul className="space-y-1 text-sm">
                {a.why.map((w, i) => (
                  <li key={i} className="border-l-2 border-amber-500/60 pl-2">
                    {w}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>

        {(status === "pending" || status === "approved" || windowOpen) && (
          <div className="flex flex-wrap items-center gap-3 rounded-md border px-3 py-2">
            {windowOpen ? (
              <>
                <Countdown label={t("approvals.windowOpen")} from={a.consumed_at ?? a.created_at} until={a.window_until!} now={now} tone="emerald" />
                {me.user.role === "admin" && (
                  <Button size="sm" variant="outline" onClick={() => closeWindow.mutate()} disabled={closeWindow.isPending}>
                    <TimerOff />
                    {t("approvals.closeWindow")}
                  </Button>
                )}
              </>
            ) : (
              <>
                <Hourglass className="size-4 shrink-0 text-muted-foreground" />
                <Countdown label={t("approvals.expiresIn")} from={a.decided_at ?? a.created_at} until={a.expires_at} now={now} tone="amber" />
              </>
            )}
          </div>
        )}

        {(a.decided_by || a.consumed_at) && (
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            {a.decided_by && (
              <span>
                {t(status === "denied" ? "approvals.deniedBy" : "approvals.approvedBy", { name: a.decided_by.name })}
                {a.reason && `: ${a.reason}`}
              </span>
            )}
            {a.consumed_at && (
              <span>
                {t("approvals.used")} <RelativeTime iso={a.consumed_at} />
              </span>
            )}
          </div>
        )}
      </div>

      {status === "pending" && (
        <div className="border-t bg-muted/30 px-4 py-3">
          {own ? (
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
          )}
        </div>
      )}
    </Card>
  );
}

/** System → Approvals: what agents ask to do, decided by a person other than the requester. */
export function ApprovalsPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as { approval?: string };
  const focus = typeof search.approval === "string" ? search.approval : undefined;
  const [filter, setFilter] = useState<Filter>("pending");
  const now = useNow(1000);
  // The live stream refreshes the list on every change; polling backs it up when the
  // stream is buffered by a proxy or reconnecting.
  const q = useQuery({
    queryKey: approvalKeys.list(filter),
    queryFn: () => agentsApi.approvals({ status: filter === "pending" ? "pending" : undefined, page_size: 100 }),
    refetchInterval: 15_000,
  });
  // A link from a notification may point at a request outside the list.
  const focused = useQuery({
    queryKey: [...approvalKeys.all, "one", focus],
    queryFn: () => agentsApi.approval(focus!),
    enabled: !!focus && !!q.data && !q.data.items.some((a) => a.id === focus),
    refetchInterval: 15_000,
  });
  const all = [...(focused.data ? [focused.data] : []), ...(q.data?.items ?? [])];
  // Requests that expired or were used since the last fetch leave the pending queue at once.
  const items = filter === "pending" ? all.filter((a) => a.id === focus || liveStatus(a, now) === "pending") : all;
  const expiredNow = all.some((a) => a.status !== liveStatus(a, now));
  useEffect(() => {
    if (expiredNow) void qc.invalidateQueries({ queryKey: approvalKeys.all });
  }, [expiredNow, qc]);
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
            <ApprovalCard key={a.id} a={a} highlight={a.id === focus} now={now} />
          ))}
        </div>
      )}
    </div>
  );
}
