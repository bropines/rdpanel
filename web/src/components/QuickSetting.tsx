import { useMutation, useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { settingsApi, type PanelSettings, type PanelSettingsPatch } from "@/api/system";
import { useToastError } from "@/components";
import { Switch } from "@/components/ui/misc";
import { useMe } from "@/lib/session";
import { cn } from "@/lib/utils";

/**
 * Reads and changes panel settings from the page of the feature they control
 * (the same values as Settings → General). Only admins may read settings, so
 * `settings` stays undefined for everyone else. `invalidate` lists the queries
 * that depend on the change (for example the About or client-download data).
 */
export function useQuickSettings(invalidate: QueryKey[] = []) {
  const isAdmin = useMe().user.role === "admin";
  const qc = useQueryClient();
  const toastError = useToastError();
  const q = useQuery({ queryKey: ["settings"], queryFn: settingsApi.get, enabled: isAdmin });
  const update = useMutation({
    mutationFn: (patch: PanelSettingsPatch) => settingsApi.update(patch),
    onSuccess: (st: PanelSettings) => {
      qc.setQueryData(["settings"], st);
      for (const key of invalidate) void qc.invalidateQueries({ queryKey: key });
    },
    onError: toastError,
  });
  return { isAdmin, settings: isAdmin ? q.data : undefined, update };
}

/** An inline admin switch for one boolean panel setting. */
export function QuickSwitch({
  label,
  hint,
  checked,
  disabled,
  onChange,
  className,
}: {
  label: ReactNode;
  hint?: ReactNode;
  checked: boolean;
  disabled?: boolean;
  onChange: (v: boolean) => void;
  className?: string;
}) {
  return (
    <label className={cn("flex cursor-pointer items-start gap-2 text-sm", className)}>
      <Switch checked={checked} disabled={disabled} onCheckedChange={onChange} className="mt-0.5" />
      <span className="min-w-0">
        <span className="font-medium">{label}</span>
        {hint && <span className="block text-xs text-muted-foreground">{hint}</span>}
      </span>
    </label>
  );
}
