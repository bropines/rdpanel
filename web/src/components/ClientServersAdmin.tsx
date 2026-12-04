import { useState } from "react";
import { useTranslation } from "react-i18next";

import { useQuickSettings } from "@/components/QuickSetting";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { isHostPort } from "@/lib/validate";

/** The queries that show the addresses handed to clients. */
export const CLIENT_SERVER_QUERIES = [["clients"], ["server", "client-config"]];

/**
 * Admins set the ID server and relay handed to RustDesk clients here (the
 * same settings as Settings → General → Addresses for clients). Renders
 * nothing for other users.
 */
export function ClientServersAdmin({ className }: { className?: string }) {
  const { t } = useTranslation();
  const { settings, update } = useQuickSettings(CLIENT_SERVER_QUERIES);
  const [draft, setDraft] = useState<{ id: string; relay: string } | null>(null);
  const cs = settings?.client_servers;
  if (!cs) return null;
  const id = draft?.id ?? cs.id_server;
  const relay = draft?.relay ?? cs.relay_server;
  const idOk = !id.trim() || isHostPort(id);
  const relayOk = !relay.trim() || isHostPort(relay);
  const dirty = id.trim() !== cs.id_server || relay.trim() !== cs.relay_server;
  const save = () => {
    if (!idOk || !relayOk || !dirty) return;
    update.mutate({ client_servers: { id_server: id.trim(), relay_server: relay.trim() } }, { onSuccess: () => setDraft(null) });
  };
  const field = (key: "id" | "relay", label: string, value: string, ok: boolean, auto: string) => (
    <label className="min-w-56 flex-1 space-y-1 text-sm">
      <span className="block text-xs font-medium text-muted-foreground">{label}</span>
      <Input
        className="h-8"
        placeholder={auto}
        value={value}
        aria-invalid={!ok}
        spellCheck={false}
        autoCapitalize="off"
        onChange={(e) => setDraft({ id, relay, [key]: e.target.value })}
        onKeyDown={(e) => e.key === "Enter" && save()}
      />
      <span className={cn("block break-all text-xs", ok ? "text-muted-foreground" : "text-destructive")}>
        {ok ? t("settings.clientServers.auto", { value: auto }) : t("settings.clientServers.invalid")}
      </span>
    </label>
  );
  return (
    <div className={cn("space-y-3", className)} data-testid="client-servers-admin">
      <div className="space-y-1">
        <p className="text-sm font-medium">{t("settings.clientServers.title")}</p>
        <p className="text-xs text-muted-foreground">{t("settings.clientServers.hint")}</p>
      </div>
      <div className="flex flex-wrap items-start gap-3">
        {field("id", t("settings.clientServers.idServer"), id, idOk, cs.auto_id_server)}
        {field("relay", t("settings.clientServers.relayServer"), relay, relayOk, cs.auto_relay_server)}
        <Button size="sm" variant="outline" className="mt-5" disabled={!idOk || !relayOk || !dirty || update.isPending} onClick={save}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}
