import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Bot } from "lucide-react";
import { useState } from "react";
import { Trans, useTranslation } from "react-i18next";

import { aboutQuery, settingsApi } from "@/api/system";
import { CopyButton, Mono, useToastError } from "@/components";
import { Badge } from "@/components/ui/badge";
import { Segmented } from "@/components/ui/misc";
import { useMe } from "@/lib/session";

type Mode = "http" | "local";
type EndpointMode = "off" | "read" | "write" | "dangerous";
const ENDPOINT_MODES: readonly EndpointMode[] = ["off", "read", "write", "dangerous"];

const TOKEN = "rdp_...";

/** Commands and config for connecting an MCP client. Exported for tests. */
export function mcpSnippets(panelUrl: string, mcpUrl: string | null) {
  const base = panelUrl.replace(/\/+$/, "");
  return {
    httpClaudeCode: mcpUrl ? `claude mcp add --transport http rdpanel ${mcpUrl} \\\n  --header "Authorization: Bearer ${TOKEN}"` : "",
    localClaudeCode: `claude mcp add rdpanel --scope user \\\n  --env RDPANEL_URL=${base} \\\n  --env RDPANEL_TOKEN=${TOKEN} \\\n  -- rdpanel mcp`,
    localDesktop: JSON.stringify(
      { mcpServers: { rdpanel: { command: "rdpanel", args: ["mcp", "--url", base], env: { RDPANEL_TOKEN: TOKEN } } } },
      null,
      2,
    ),
    install: "go install github.com/bropines/rdpanel/cmd/rdpanel@latest",
  };
}

function Snippet({ title, value }: { title: string; value: string }) {
  return (
    <div className="space-y-1">
      <div className="text-xs font-medium text-muted-foreground">{title}</div>
      <div className="flex items-start gap-1 rounded-md border bg-muted/40 p-2">
        <Mono className="min-w-0 flex-1 whitespace-pre-wrap break-all text-[11px] leading-relaxed">{value}</Mono>
        <CopyButton value={value} />
      </div>
    </div>
  );
}

/** Profile → "Connect an AI agent": the MCP endpoint state and ready-made commands. */
export function McpConnectSection() {
  const { t } = useTranslation();
  const about = useQuery(aboutQuery);
  const mcp = about.data?.mcp;
  const httpOn = !!mcp?.url && mcp.mode !== "off";
  const [mode, setMode] = useState<Mode | null>(null);
  const shown: Mode = mode ?? (httpOn ? "http" : "local");
  const s = mcpSnippets(window.location.origin, mcp?.url ?? null);
  const isAdmin = useMe().user.role === "admin";
  const qc = useQueryClient();
  const toastError = useToastError();
  // Admins switch the endpoint right here (the same setting as Settings → General).
  const setEndpoint = useMutation({
    mutationFn: (m: EndpointMode) => settingsApi.update({ mcp: { mode: m } }),
    onSuccess: (st) => {
      qc.setQueryData(["settings"], st);
      void qc.invalidateQueries({ queryKey: aboutQuery.queryKey });
    },
    onError: toastError,
  });

  return (
    <div className="space-y-4" id="ai-agents">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <Bot className="h-4 w-4 text-muted-foreground" />
        <span>{t("mcpConnect.endpoint")}</span>
        {isAdmin && mcp ? (
          <Segmented
            aria-label={t("mcpConnect.endpoint")}
            size="sm"
            className="flex-wrap"
            value={(setEndpoint.isPending ? setEndpoint.variables : mcp.mode) as EndpointMode}
            onChange={(m) => m !== mcp.mode && setEndpoint.mutate(m)}
            options={ENDPOINT_MODES.map((m) => ({ value: m, label: t(`mcpConnect.modes.${m}`) }))}
          />
        ) : (
          <Badge variant={httpOn ? "default" : "secondary"}>{t(`mcpConnect.modes.${mcp?.mode ?? "off"}`)}</Badge>
        )}
      </div>
      {isAdmin ? (
        <p className="text-xs text-muted-foreground">{t("mcpConnect.adminHint")}</p>
      ) : (
        !httpOn && <p className="text-xs text-muted-foreground">{t("mcpConnect.offHint")}</p>
      )}

      <Segmented
        aria-label={t("mcpConnect.how")}
        value={shown}
        onChange={setMode}
        options={[
          { value: "http", label: t("mcpConnect.http"), hint: httpOn ? t("mcpConnect.recommended") : undefined },
          { value: "local", label: t("mcpConnect.local") },
        ]}
      />

      {shown === "http" &&
        (httpOn ? (
          <div className="space-y-3">
            <Snippet title="Claude Code" value={s.httpClaudeCode} />
            <p className="text-xs text-muted-foreground">{t("mcpConnect.httpHint")}</p>
          </div>
        ) : (
          <p className="rounded-md border border-dashed p-3 text-sm text-muted-foreground">
            <Trans i18nKey="mcpConnect.httpOff" components={{ code: <code className="font-mono text-xs" /> }} />
          </p>
        ))}

      {shown === "local" && (
        <div className="space-y-3">
          <p className="text-xs text-muted-foreground">{t("mcpConnect.localHint")}</p>
          <Snippet title={t("mcpConnect.installBinary")} value={s.install} />
          <Snippet title="Claude Code" value={s.localClaudeCode} />
          <Snippet title={t("mcpConnect.desktop")} value={s.localDesktop} />
        </div>
      )}

      <p className="text-xs text-muted-foreground">{t("mcpConnect.tokenNote")}</p>
    </div>
  );
}
