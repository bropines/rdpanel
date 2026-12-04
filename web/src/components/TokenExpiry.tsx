import { useTranslation } from "react-i18next";

import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/misc";

/** Token lifetime as typed: days (1–3650) or no expiry. */
export type ExpiryState = { days: string; never: boolean };

export const MAX_TOKEN_DAYS = 3650;

/** The API's expires_in_days: a number, null (never) or undefined when the input is invalid. */
export function expiryDays(s: ExpiryState): number | null | undefined {
  if (s.never) return null;
  const v = s.days.trim();
  if (!/^\d+$/.test(v)) return undefined;
  const n = Number(v);
  return n >= 1 && n <= MAX_TOKEN_DAYS ? n : undefined;
}

/** Days input with a "no expiry" switch, for API tokens. */
export function TokenExpiry({ id, value, onChange }: { id: string; value: ExpiryState; onChange: (v: ExpiryState) => void }) {
  const { t } = useTranslation();
  const invalid = expiryDays(value) === undefined;
  return (
    <div className="space-y-1">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          id={id}
          type="number"
          inputMode="numeric"
          min={1}
          max={MAX_TOKEN_DAYS}
          className="h-8 w-24"
          value={value.never ? "" : value.days}
          disabled={value.never}
          aria-label={t("apiTokens.expiry")}
          aria-invalid={invalid}
          onChange={(e) => onChange({ ...value, days: e.target.value })}
        />
        <span className="text-sm text-muted-foreground">{t("apiTokens.expiryUnit")}</span>
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={value.never} onCheckedChange={(never) => onChange({ ...value, never })} aria-label={t("apiTokens.noExpiry")} />
          {t("apiTokens.noExpiry")}
        </label>
      </div>
      {invalid && <p className="text-xs text-destructive">{t("apiTokens.expiryInvalid", { max: MAX_TOKEN_DAYS })}</p>}
    </div>
  );
}
