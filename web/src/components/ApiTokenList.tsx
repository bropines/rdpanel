import { KeyRound } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type { ApiToken } from "@/api/security";
import { Mono, RelativeTime } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/misc";

/** Personal API tokens as a bordered list; `actions` renders per-row buttons. */
export function ApiTokenList({
  tokens,
  isLoading,
  actions,
}: {
  tokens: ApiToken[] | undefined;
  isLoading?: boolean;
  actions?: (t: ApiToken) => ReactNode;
}) {
  const { t } = useTranslation();
  if (isLoading) return <Skeleton className="h-16" />;
  if (!tokens?.length) return <p className="text-sm text-muted-foreground">{t("apiTokens.none")}</p>;
  return (
    <ul className="divide-y rounded-md border text-sm">
      {tokens.map((tok) => (
        <li key={tok.id} className="flex items-center gap-3 px-3 py-2.5">
          <KeyRound className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden />
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
              <span className="min-w-0 truncate font-medium">{tok.name}</span>
              <Mono className="text-xs text-muted-foreground">{tok.prefix}…</Mono>
              <Badge variant={tok.scope === "write" ? "default" : "secondary"}>{t(`apiTokens.scope_${tok.scope}`)}</Badge>
              {tok.expired && <Badge variant="destructive">{t("apiTokens.expired")}</Badge>}
            </div>
            <div className="flex flex-col gap-0.5 text-xs text-muted-foreground sm:flex-row sm:flex-wrap sm:gap-x-1.5 sm:[&>span+span]:before:mr-1.5 sm:[&>span+span]:before:content-['·']">
              <span>
                {t("apiTokens.created")} <RelativeTime iso={tok.created_at} />
              </span>
              <span>
                {t("apiTokens.lastUsed")} {tok.last_used_at ? <RelativeTime iso={tok.last_used_at} /> : t("apiTokens.never")}
                {tok.last_used_ip ? ` (${tok.last_used_ip})` : ""}
              </span>
              <span>
                {t("apiTokens.expires")} {tok.expires_at ? <RelativeTime iso={tok.expires_at} /> : t("apiTokens.noExpiry")}
              </span>
            </div>
          </div>
          {actions && <div className="flex shrink-0 items-center gap-1">{actions(tok)}</div>}
        </li>
      ))}
    </ul>
  );
}
