import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Bot, KeyRound } from "lucide-react";
import { useState } from "react";
import { Trans, useTranslation } from "react-i18next";

import { security, type ApiTokenCreated } from "@/api/security";
import { aboutQuery, settingsApi } from "@/api/system";
import { CopyButton, Mono, useToastError } from "@/components";
import { expiryDays, TokenExpiry, type ExpiryState } from "@/components/TokenExpiry";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/misc";
import { useMe } from "@/lib/session";
import { apiTokenKeys } from "./ApiTokensSection";

type Mode = "http" | "local";
type Secret = "env" | "inline";
type Scope = "read" | "write";
type EndpointMode = "off" | "read" | "write" | "dangerous";
const ENDPOINT_MODES: readonly EndpointMode[] = ["off", "read", "write", "dangerous"];

const PLACEHOLDER = "rdp_...";
const ENV = "RDPANEL_TOKEN";

/**
 * Commands and config for connecting an MCP client. `token` is a freshly
 * created token (or null: the rdp_... placeholder). The env* variants never
 * contain the token: they read RDPANEL_TOKEN from the user's environment, so
 * they can be pasted into an agent's chat; setEnv* put the token there once.
 * Exported for tests.
 */
export function mcpSnippets(panelUrl: string, mcpUrl: string | null, token: string | null = null, allowWrite = false) {
  const base = panelUrl.replace(/\/+$/, "");
  const tok = token ?? PLACEHOLDER;
  const write = allowWrite ? " --allow-write" : "";
  const args = allowWrite ? ["mcp", "--url", base, "--allow-write"] : ["mcp", "--url", base];
  const httpJson = (auth: string) => JSON.stringify({ type: "http", url: mcpUrl, headers: { Authorization: `Bearer ${auth}` } });
  return {
    httpClaudeCode: mcpUrl ? `claude mcp add --transport http rdpanel ${mcpUrl} \\\n  --header "Authorization: Bearer ${tok}"` : "",
    localClaudeCode: `claude mcp add rdpanel --scope user \\\n  --env RDPANEL_URL=${base} \\\n  --env ${ENV}=${tok} \\\n  -- rdpanel mcp${write}`,
    localDesktop: JSON.stringify({ mcpServers: { rdpanel: { command: "rdpanel", args, env: { [ENV]: tok } } } }, null, 2),
    install: "go install github.com/bropines/rdpanel/cmd/rdpanel@latest",
    // Run by the user, not the agent: the only place the token appears.
    setEnvPowerShell: `[Environment]::SetEnvironmentVariable("${ENV}", "${tok}", "User")`,
    setEnvPosix: `printf 'export ${ENV}=%s\\n' '${tok}' >> ~/.profile`,
    // Claude Code expands \${VAR} in MCP server config when it starts the server.
    envHttpClaudeCode: mcpUrl ? `claude mcp add-json rdpanel --scope user '${httpJson(`\${${ENV}}`)}'` : "",
    envHttpProject: mcpUrl
      ? JSON.stringify({ mcpServers: { rdpanel: { type: "http", url: mcpUrl, headers: { Authorization: `Bearer \${${ENV}}` } } } }, null, 2)
      : "",
    // rdpanel mcp reads RDPANEL_TOKEN itself; the server inherits the environment.
    envLocalClaudeCode: `claude mcp add rdpanel --scope user -- rdpanel mcp --url ${base}${write}`,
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

/** Creates a personal API token for the agent right here; the secret is shown once. */
function TokenCreator({ created, onCreated }: { created: ApiTokenCreated | null; onCreated: (c: ApiTokenCreated) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toastError = useToastError();
  const [scope, setScope] = useState<Scope>("read");
  const [expiry, setExpiry] = useState<ExpiryState>({ days: "90", never: false });
  const days = expiryDays(expiry);
  const create = useMutation({
    mutationFn: () =>
      security.createApiToken({ name: t("mcpConnect.token.defaultName", { date: new Date().toISOString().slice(0, 10) }), scope, expires_in_days: days ?? null }),
    onSuccess: (res) => {
      onCreated(res);
      void qc.invalidateQueries({ queryKey: apiTokenKeys.mine });
    },
    onError: toastError,
  });

  if (created) {
    return (
      <div className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/5 p-3" data-testid="mcp-token-created">
        <div className="flex items-center gap-1 rounded-md border bg-background p-2">
          <Mono className="min-w-0 flex-1 break-all text-xs">{created.token}</Mono>
          <CopyButton value={created.token} />
        </div>
        <p className="flex items-start gap-1.5 text-xs text-amber-700 dark:text-amber-400">
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          {t("mcpConnect.token.shownOnce", { name: created.api_token.name })}
        </p>
      </div>
    );
  }
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md border p-3">
      <KeyRound className="h-4 w-4 text-muted-foreground" />
      <span className="text-sm">{t("mcpConnect.token.title")}</span>
      <Segmented
        aria-label={t("apiTokens.scope")}
        size="sm"
        value={scope}
        onChange={setScope}
        options={[
          { value: "read", label: t("apiTokens.scope_read") },
          { value: "write", label: t("apiTokens.scope_write") },
        ]}
      />
      <TokenExpiry id="mcp-token-expiry" value={expiry} onChange={setExpiry} />
      <Button size="sm" onClick={() => create.mutate()} disabled={create.isPending || days === undefined}>
        {t("mcpConnect.token.create")}
      </Button>
      <p className="basis-full text-xs text-muted-foreground">{t("mcpConnect.token.hint")}</p>
    </div>
  );
}

/** Profile → "Connect an AI agent": the MCP endpoint state, a token and ready-made commands. */
export function McpConnectSection() {
  const { t } = useTranslation();
  const about = useQuery(aboutQuery);
  const mcp = about.data?.mcp;
  const httpOn = !!mcp?.url && mcp.mode !== "off";
  const [mode, setMode] = useState<Mode | null>(null);
  const [secret, setSecret] = useState<Secret>("env");
  const [created, setCreated] = useState<ApiTokenCreated | null>(null);
  const shown: Mode = mode ?? (httpOn ? "http" : "local");
  const allowWrite = created?.api_token.scope === "write";
  const s = mcpSnippets(window.location.origin, mcp?.url ?? null, created?.token ?? null, allowWrite);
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

      <TokenCreator created={created} onCreated={setCreated} />

      <div className="flex flex-wrap gap-2">
        <Segmented
          aria-label={t("mcpConnect.how")}
          value={shown}
          onChange={setMode}
          options={[
            { value: "http", label: t("mcpConnect.http"), hint: httpOn ? t("mcpConnect.recommended") : undefined },
            { value: "local", label: t("mcpConnect.local") },
          ]}
        />
        <Segmented
          aria-label={t("mcpConnect.secret.label")}
          value={secret}
          onChange={setSecret}
          options={[
            { value: "env", label: t("mcpConnect.secret.env") },
            { value: "inline", label: t("mcpConnect.secret.inline") },
          ]}
        />
      </div>

      {secret === "env" && (
        <div className="space-y-3 rounded-md border p-3" data-testid="mcp-env-setup">
          <p className="text-xs text-muted-foreground">
            <Trans i18nKey="mcpConnect.secret.envStep1" components={{ code: <code className="font-mono" /> }} />
          </p>
          <Snippet title="Windows (PowerShell)" value={s.setEnvPowerShell} />
          <Snippet title="macOS / Linux" value={s.setEnvPosix} />
          <p className="text-xs text-muted-foreground">{t("mcpConnect.secret.envStep2")}</p>
        </div>
      )}

      {shown === "http" &&
        (httpOn ? (
          <div className="space-y-3">
            {secret === "env" ? (
              <>
                <Snippet title="Claude Code" value={s.envHttpClaudeCode} />
                <Snippet title={t("mcpConnect.secret.projectFile")} value={s.envHttpProject} />
              </>
            ) : (
              <Snippet title="Claude Code" value={s.httpClaudeCode} />
            )}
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
          {secret === "env" ? (
            <>
              <Snippet title="Claude Code" value={s.envLocalClaudeCode} />
              <p className="text-xs text-muted-foreground">{t("mcpConnect.secret.desktopEnv")}</p>
            </>
          ) : (
            <>
              <Snippet title="Claude Code" value={s.localClaudeCode} />
              <Snippet title={t("mcpConnect.desktop")} value={s.localDesktop} />
            </>
          )}
        </div>
      )}

      <p className="text-xs text-muted-foreground">{created ? t("mcpConnect.tokenNoteCreated") : t("mcpConnect.tokenNote")}</p>
    </div>
  );
}
