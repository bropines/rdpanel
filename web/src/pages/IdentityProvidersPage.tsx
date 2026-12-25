import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowRight, ArrowUp, CheckCircle2, Fingerprint, FlaskConical, GripVertical, KeyRound, Pencil, Plus, Trash2, XCircle } from "lucide-react";
import { useEffect, useState } from "react";
import { Controller, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "@tanstack/react-router";
import { toast } from "sonner";
import { z } from "zod";

import { auth } from "@/api/auth";
import { ApiError } from "@/api/client";
import {
  identityProviders,
  type IdentityProvider,
  type IdentityProviderInput,
  type IdentityProviderPatch,
  type IdentityProviderTestResult,
  type IdpKind,
} from "@/api/identityProviders";
import { ConfirmDialog, CopyButton, EmptyState, ErrorState, Field, Mono, PageHeader, useToastError } from "@/components";
import { SteamIcon } from "@/components/SteamIcon";
import { TelegramIcon } from "@/components/TelegramIcon";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Segmented, Skeleton, Switch } from "@/components/ui/misc";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

const DEFAULT_SCOPES: Record<IdpKind, string> = {
  github: "read:user, user:email",
  google: "openid, email, profile",
  oidc: "openid, email, profile",
  yandex: "login:email, login:info, login:avatar",
  vk: "email",
  facebook: "email, public_profile",
};

export const idpSchema = z
  .object({
    kind: z.enum(["github", "google", "oidc", "yandex", "vk", "facebook"]),
    slug: z.string().trim().regex(/^[a-z0-9][a-z0-9_-]{0,63}$/, "idp.slugInvalid"),
    display_name: z.string().trim().min(1, "validation.required").max(64, "validation.tooLong"),
    client_id: z.string().trim().min(1, "validation.required"),
    client_secret: z.string(),
    issuer: z.string().trim(),
    scopes: z.string(),
    pkce_enabled: z.boolean(),
    pkce_method: z.enum(["S256", "plain"]),
    auto_register: z.boolean(),
    link_by_verified_email: z.boolean(),
    enabled: z.boolean(),
    sort_order: z.string().regex(/^-?\d+$/, "validation.integer"),
    has_secret: z.boolean(),
  })
  .superRefine((v, ctx) => {
    if (v.kind === "oidc") {
      let ok = false;
      try {
        ok = new URL(v.issuer).protocol === "https:";
      } catch {
        ok = false;
      }
      if (!ok) ctx.addIssue({ code: "custom", path: ["issuer"], message: "idp.issuerInvalid" });
    }
    if (!v.has_secret && !v.client_secret) ctx.addIssue({ code: "custom", path: ["client_secret"], message: "validation.required" });
  });
export type IdpValues = z.infer<typeof idpSchema>;

function toValues(p: IdentityProvider | null): IdpValues {
  const kind: IdpKind = p && p.kind !== "linuxdo" ? p.kind : "oidc";
  return {
    kind,
    slug: p?.slug ?? "",
    display_name: p?.display_name ?? "",
    client_id: p?.client_id ?? "",
    client_secret: "",
    issuer: p?.issuer ?? "",
    scopes: p ? p.scopes.join(", ") : DEFAULT_SCOPES[kind],
    pkce_enabled: p?.pkce_enabled ?? true,
    pkce_method: p?.pkce_method ?? "S256",
    auto_register: p?.auto_register ?? false,
    link_by_verified_email: p?.link_by_verified_email ?? false,
    enabled: p?.enabled ?? true,
    sort_order: String(p?.sort_order ?? 0),
    has_secret: p?.has_client_secret ?? false,
  };
}

/**
 * Form → API body; the secret is only sent when typed (write-only, omitted =
 * keep). Editing sends a PATCH body without slug/kind. Exported for tests.
 */
export function toInput(v: IdpValues, editing: true): IdentityProviderPatch;
export function toInput(v: IdpValues, editing: false): IdentityProviderInput;
export function toInput(v: IdpValues, editing: boolean): IdentityProviderInput | IdentityProviderPatch {
  const body: IdentityProviderPatch = {
    display_name: v.display_name.trim(),
    client_id: v.client_id.trim(),
    issuer: v.kind === "oidc" ? v.issuer.trim() : null,
    scopes: v.scopes.split(/[\s,]+/).filter(Boolean),
    pkce_enabled: v.pkce_enabled,
    pkce_method: v.pkce_method,
    auto_register: v.auto_register,
    link_by_verified_email: v.link_by_verified_email,
    enabled: v.enabled,
    sort_order: Number(v.sort_order),
  };
  if (v.client_secret) body.client_secret = v.client_secret;
  if (editing) return body;
  return { ...body, client_id: v.client_id.trim(), kind: v.kind, slug: v.slug.trim() };
}

function ProviderDialog({
  provider,
  nextSortOrder,
  open,
  onOpenChange,
}: {
  provider: IdentityProvider | null;
  nextSortOrder: number;
  open: boolean;
  onOpenChange: (o: boolean) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toastError = useToastError();
  const form = useForm<IdpValues>({ resolver: zodResolver(idpSchema), defaultValues: toValues(provider) });
  useEffect(() => {
    if (open) {
      const vals = toValues(provider);
      if (!provider) vals.sort_order = String(nextSortOrder);
      form.reset(vals);
    }
  }, [open, provider, nextSortOrder, form]);
  const kind = form.watch("kind");
  const editing = provider !== null;
  const save = useMutation({
    mutationFn: (v: IdpValues) => (editing ? identityProviders.update(provider.id, toInput(v, true)) : identityProviders.create(toInput(v, false))),
    onSuccess: () => {
      toast.success(t("common.saved"));
      void qc.invalidateQueries({ queryKey: ["identity-providers"] });
      void qc.invalidateQueries({ queryKey: ["auth", "providers"] });
      onOpenChange(false);
    },
    onError: (e) => {
      if (e instanceof ApiError && e.code === "conflict") form.setError("slug", { message: "idp.slugTaken" });
      else toastError(e);
    },
  });
  const errors = form.formState.errors;
  const err = (k: keyof IdpValues) => (errors[k]?.message ? t(errors[k]!.message!) : undefined);
  const sw = (name: "pkce_enabled" | "auto_register" | "link_by_verified_email" | "enabled", label: string, hint?: string) => (
    <div className="flex items-start justify-between gap-3 rounded-md border px-3 py-2">
      <div>
        <label htmlFor={`idp-${name}`} className="text-sm">
          {label}
        </label>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      </div>
      <Controller control={form.control} name={name} render={({ field }) => <Switch id={`idp-${name}`} checked={field.value} onCheckedChange={field.onChange} />} />
    </div>
  );

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[92vh] max-w-3xl overflow-y-auto" closeLabel={t("common.close")}>
        <form
          onSubmit={form.handleSubmit((v) => {
            if (/^(gosuslugi|госуслуги|esia)$/i.test(v.slug.trim()) || /госуслуг|gosuslugi/i.test(v.display_name.trim())) {
              toast.info("ГОЙДА! 🇷🇺", {
                description: "Вход через Госуслуги требует аккредитации, подписи ГОСТ Р 34.10-2012 и справки из МФЦ.",
              });
              return;
            }
            save.mutate(v);
          })}
          noValidate
          className="space-y-4"
        >
          <DialogHeader>
            <DialogTitle>{editing ? t("idp.edit", { name: provider.display_name }) : t("idp.add")}</DialogTitle>
            <DialogDescription>{t("idp.dialogHint")}</DialogDescription>
          </DialogHeader>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label={t("idp.kind")} className="sm:col-span-2">
              <Controller
                control={form.control}
                name="kind"
                render={({ field }) => (
                  <div className="overflow-x-auto pb-0.5">
                    <Segmented
                      aria-label={t("idp.kind")}
                      className="inline-flex w-max flex-nowrap whitespace-nowrap"
                      disabled={editing}
                      value={field.value}
                      onChange={(v) => {
                        field.onChange(v);
                        form.setValue("scopes", DEFAULT_SCOPES[v as IdpKind]);
                        if (!form.getValues("display_name")) form.setValue("display_name", t(`idp.kinds.${v}`));
                        if (!form.getValues("slug")) form.setValue("slug", v);
                      }}
                      options={(["github", "google", "oidc", "yandex", "vk", "facebook"] as const).map((k) => ({
                        value: k,
                        label: t(`idp.kinds.${k}`),
                      }))}
                    />
                  </div>
                )}
              />
            </Field>
            <Field label={t("idp.slug")} htmlFor="idp-slug" error={err("slug")} hint={t("idp.slugHint")}>
              <Input id="idp-slug" className="font-mono" disabled={editing} {...form.register("slug")} />
            </Field>
            <Field label={t("idp.displayName")} htmlFor="idp-name" error={err("display_name")}>
              <Input id="idp-name" {...form.register("display_name")} />
            </Field>
            {kind === "oidc" && (
              <Field label={t("idp.issuer")} htmlFor="idp-issuer" error={err("issuer")} hint={t("idp.issuerHint")} className="sm:col-span-2">
                <Input id="idp-issuer" placeholder="https://accounts.example.com" {...form.register("issuer")} />
              </Field>
            )}
            <Field label={t("idp.clientId")} htmlFor="idp-cid" error={err("client_id")}>
              <Input id="idp-cid" className="font-mono" autoComplete="off" {...form.register("client_id")} />
            </Field>
            <Field
              label={t("idp.clientSecret")}
              htmlFor="idp-secret"
              error={err("client_secret")}
              hint={provider?.has_client_secret ? t("idp.secretStored") : t("idp.secretHint")}
            >
              <Input
                id="idp-secret"
                type="password"
                autoComplete="new-password"
                placeholder={provider?.has_client_secret ? "••••••••••••" : ""}
                {...form.register("client_secret")}
              />
            </Field>
            <Field label={t("idp.scopes")} htmlFor="idp-scopes" className="sm:col-span-2">
              <Input id="idp-scopes" className="font-mono" {...form.register("scopes")} />
            </Field>
          </div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
            {sw("enabled", t("idp.enabled"))}
            <div className="flex items-center justify-between gap-3 rounded-md border px-3 py-2">
              <label htmlFor="idp-pkce_enabled" className="text-sm">
                {t("idp.pkce")}
              </label>
              <div className="flex items-center gap-2">
                <Controller
                  control={form.control}
                  name="pkce_method"
                  render={({ field }) => (
                    <Select value={field.value} onValueChange={field.onChange} disabled={!form.watch("pkce_enabled")}>
                      <SelectTrigger className="h-7 w-24" aria-label={t("idp.pkceMethod")}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="S256">S256</SelectItem>
                        <SelectItem value="plain">plain</SelectItem>
                      </SelectContent>
                    </Select>
                  )}
                />
                <Controller control={form.control} name="pkce_enabled" render={({ field }) => <Switch id="idp-pkce_enabled" checked={field.value} onCheckedChange={field.onChange} />} />
              </div>
            </div>
            {sw("auto_register", t("idp.autoRegister"), t("idp.autoRegisterHint"))}
            {sw("link_by_verified_email", t("idp.linkByEmail"), t("idp.linkByEmailHint"))}
          </div>
          {provider && (
            <div className="rounded-md bg-muted/50 p-3 text-sm">
              <div className="mb-1 text-xs text-muted-foreground">{t("idp.callbackUrl")}</div>
              <div className="flex items-center gap-1">
                <Mono className="break-all text-xs">{provider.callback_url}</Mono>
                <CopyButton value={provider.callback_url} />
              </div>
            </div>
          )}
          <DialogFooter className="gap-2">
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={save.isPending}>
              {editing ? t("common.save") : t("common.create")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ProviderCard({
  p,
  index,
  total,
  reordering,
  dragging,
  dragOver,
  onDragStart,
  onDragOver,
  onDrop,
  onDragEnd,
  onMove,
  onOrderCommit,
  onEdit,
  onDelete,
}: {
  p: IdentityProvider;
  index: number;
  total: number;
  reordering: boolean;
  dragging: boolean;
  dragOver: boolean;
  onDragStart: () => void;
  onDragOver: (e: React.DragEvent) => void;
  onDrop: () => void;
  onDragEnd: () => void;
  onMove: (delta: -1 | 1) => void;
  onOrderCommit: (value: number) => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation();
  const toastError = useToastError();
  const [result, setResult] = useState<IdentityProviderTestResult | null>(null);
  const [orderDraft, setOrderDraft] = useState(String(p.sort_order));
  useEffect(() => {
    setOrderDraft(String(p.sort_order));
  }, [p.sort_order]);
  const commitOrder = () => {
    const n = Number(orderDraft.trim());
    if (!Number.isInteger(n) || n < 0 || n === p.sort_order) {
      setOrderDraft(String(p.sort_order));
      return;
    }
    onOrderCommit(n);
  };
  const test = useMutation({ mutationFn: () => identityProviders.test(p.id), onSuccess: setResult, onError: toastError });
  return (
    <Card
      draggable
      onDragStart={onDragStart}
      onDragOver={onDragOver}
      onDrop={onDrop}
      onDragEnd={onDragEnd}
      className={`min-w-0 transition-all ${dragging ? "opacity-50" : ""} ${dragOver ? "ring-2 ring-primary" : ""}`}
    >
      <CardContent className="space-y-3 p-4">
        <div className="flex flex-wrap items-start gap-3">
          <div className="flex items-center gap-1 self-center">
            <span
              className="flex h-8 w-6 cursor-grab items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground active:cursor-grabbing"
              aria-label={t("idp.sortOrder")}
              title={t("idp.sortOrder")}
            >
              <GripVertical className="h-4 w-4" />
            </span>
            <Input
              type="number"
              min={0}
              aria-label={t("idp.sortOrder")}
              className="h-8 w-14 px-1.5 text-center font-mono text-xs"
              value={orderDraft}
              disabled={reordering}
              onChange={(e) => setOrderDraft(e.target.value)}
              onBlur={commitOrder}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  commitOrder();
                } else if (e.key === "Escape") {
                  setOrderDraft(String(p.sort_order));
                }
              }}
            />
            <div className="flex flex-col">
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-4 w-6"
                disabled={reordering || index === 0}
                onClick={() => onMove(-1)}
                aria-label="Move up"
              >
                <ArrowUp className="h-3 w-3" />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-4 w-6"
                disabled={reordering || index === total - 1}
                onClick={() => onMove(1)}
                aria-label="Move down"
              >
                <ArrowDown className="h-3 w-3" />
              </Button>
            </div>
          </div>
          <div className="rounded-md bg-muted p-2">
            <KeyRound className="h-4 w-4" />
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-medium">{p.display_name}</span>
              <Badge variant="outline" className="font-normal">
                {t(`idp.kinds.${p.kind}`, { defaultValue: p.kind })}
              </Badge>
              {p.enabled ? <Badge variant="success">{t("idp.enabledBadge")}</Badge> : <Badge variant="secondary">{t("idp.disabledBadge")}</Badge>}
            </div>
            <div className="mt-0.5 break-all text-xs text-muted-foreground">
              <Mono>{p.slug}</Mono>
              {p.issuer && ` · ${p.issuer}`}
            </div>
          </div>
          <div className="flex gap-1">
            <Button variant="outline" size="sm" onClick={() => test.mutate()} disabled={test.isPending}>
              <FlaskConical />
              {t("idp.test")}
            </Button>
            <Button variant="ghost" size="icon" className="h-8 w-8" onClick={onEdit} aria-label={t("common.edit")}>
              <Pencil />
            </Button>
            <Button variant="ghost" size="icon" className="h-8 w-8" onClick={onDelete} aria-label={t("common.delete")}>
              <Trash2 />
            </Button>
          </div>
        </div>
        <div className="flex flex-wrap gap-1.5 text-xs">
          <Badge variant="secondary" className="font-normal">{p.pkce_enabled ? `PKCE ${p.pkce_method}` : t("idp.noPkce")}</Badge>
          {p.auto_register && <Badge variant="secondary" className="font-normal">{t("idp.autoRegister")}</Badge>}
          {p.link_by_verified_email && <Badge variant="secondary" className="font-normal">{t("idp.linkByEmail")}</Badge>}
          <Badge variant="secondary" className="font-normal">{p.has_client_secret ? t("idp.secretSet") : t("idp.secretMissing")}</Badge>
          <span className="break-all text-muted-foreground">{p.scopes.join(" ")}</span>
        </div>
        <div className="flex items-center gap-1 rounded-md bg-muted/50 px-2 py-1.5 text-xs">
          <span className="shrink-0 text-muted-foreground">{t("idp.callbackUrl")}:</span>
          {p.callback_url ? (
            <>
              <Mono className="min-w-0 truncate text-xs">{p.callback_url}</Mono>
              <CopyButton value={p.callback_url} className="ml-auto" />
            </>
          ) : (
            <span className="text-amber-700 dark:text-amber-300">{t("idp.noPublicUrl")}</span>
          )}
        </div>
        {result && (
          <div className={`flex items-start gap-2 rounded-md border px-3 py-2 text-sm ${result.ok ? "border-emerald-500/30 bg-emerald-500/10" : "border-destructive/30 bg-destructive/10"}`} role="status">
            {result.ok ? <CheckCircle2 className="mt-0.5 h-4 w-4 text-emerald-600" /> : <XCircle className="mt-0.5 h-4 w-4 text-destructive" />}
            <div className="min-w-0">
              <div>{result.ok ? t("idp.testOk") : result.error || t("idp.testFailed")}</div>
              {result.authorization_endpoint && <Mono className="block truncate text-xs text-muted-foreground">{result.authorization_endpoint}</Mono>}
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export function IdentityProvidersPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toastError = useToastError();
  const q = useQuery({ queryKey: ["identity-providers"], queryFn: identityProviders.list });
  const loginOpts = useQuery({ queryKey: ["auth", "providers", "login-options"], queryFn: () => auth.loginOptions(), staleTime: 30_000 });
  const [editing, setEditing] = useState<IdentityProvider | null>(null);
  const [open, setOpen] = useState(false);
  const [deleting, setDeleting] = useState<IdentityProvider | null>(null);
  const [dragId, setDragId] = useState<number | null>(null);
  const [overId, setOverId] = useState<number | null>(null);
  const del = useMutation({
    mutationFn: (p: IdentityProvider) => identityProviders.remove(p.id),
    onSuccess: () => {
      toast.success(t("idp.deleted"));
      setDeleting(null);
      void qc.invalidateQueries({ queryKey: ["identity-providers"] });
      void qc.invalidateQueries({ queryKey: ["auth", "providers"] });
    },
    onError: toastError,
  });
  const reorder = useMutation({
    mutationFn: async (updates: { id: number; sort_order: number }[]) => {
      await Promise.all(updates.map((u) => identityProviders.update(u.id, { sort_order: u.sort_order })));
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["identity-providers"] });
      void qc.invalidateQueries({ queryKey: ["auth", "providers"] });
    },
    onError: toastError,
  });
  const items = [...(q.data?.items ?? [])].sort((a, b) => a.sort_order - b.sort_order || a.display_name.localeCompare(b.display_name));
  const nextSortOrder = items.length > 0 ? Math.max(...items.map((x) => x.sort_order)) + 1 : 0;
  const applyOrder = (next: IdentityProvider[]) => {
    const updates = next
      .map((item, i) => ({ id: item.id, old: item.sort_order, sort_order: i }))
      .filter((u) => u.old !== u.sort_order)
      .map(({ id, sort_order }) => ({ id, sort_order }));
    if (updates.length > 0) reorder.mutate(updates);
  };
  const moveItem = (fromIndex: number, toIndex: number) => {
    if (toIndex < 0 || toIndex >= items.length || fromIndex === toIndex) return;
    const next = [...items];
    const [moved] = next.splice(fromIndex, 1);
    if (!moved) return;
    next.splice(toIndex, 0, moved);
    applyOrder(next);
  };
  return (
    <div>
      <PageHeader
        title={t("nav.identityProviders")}
        description={t("idp.description")}
        actions={
          <Button
            size="sm"
            onClick={() => {
              setEditing(null);
              setOpen(true);
            }}
          >
            <Plus />
            {t("idp.add")}
          </Button>
        }
      />
      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.isLoading ? (
        <div className="space-y-3">
          <Skeleton className="h-36" />
          <Skeleton className="h-36" />
        </div>
      ) : items.length === 0 ? (
        <Card>
          <EmptyState icon={KeyRound} title={t("idp.empty")} description={t("idp.emptyHint")} />
        </Card>
      ) : (
        <div className="space-y-2.5">
          {items.map((p, index) => (
            <ProviderCard
              key={p.id}
              p={p}
              index={index}
              total={items.length}
              reordering={reorder.isPending}
              dragging={dragId === p.id}
              dragOver={overId === p.id && dragId !== p.id}
              onDragStart={() => setDragId(p.id)}
              onDragOver={(e) => {
                e.preventDefault();
                if (overId !== p.id) setOverId(p.id);
              }}
              onDrop={() => {
                if (dragId !== null && dragId !== p.id) {
                  const from = items.findIndex((x) => x.id === dragId);
                  if (from >= 0) moveItem(from, index);
                }
                setDragId(null);
                setOverId(null);
              }}
              onDragEnd={() => {
                setDragId(null);
                setOverId(null);
              }}
              onMove={(delta) => moveItem(index, index + delta)}
              onOrderCommit={(value) => reorder.mutate([{ id: p.id, sort_order: value }])}
              onEdit={() => {
                setEditing(p);
                setOpen(true);
              }}
              onDelete={() => setDeleting(p)}
            />
          ))}
        </div>
      )}
      <ProviderDialog provider={editing} nextSortOrder={nextSortOrder} open={open} onOpenChange={setOpen} />
      <section className="mt-8 space-y-3">
        <div>
          <h2 className="text-sm font-semibold">{t("idp.builtinTitle")}</h2>
          <p className="text-xs text-muted-foreground">{t("idp.builtinHint")}</p>
        </div>
        <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
          {[
            {
              key: "telegram-bot",
              icon: <TelegramIcon className="h-4 w-4 text-[#2AABEE]" />,
              name: t("idp.builtin.telegramBot"),
              hint: t("idp.builtin.telegramLocation"),
              enabled: !!loginOpts.data?.telegram?.enabled,
              to: "/settings",
              tab: "telegram",
            },
            {
              key: "telegram-oidc",
              icon: <TelegramIcon className="h-4 w-4 text-[#2AABEE]" />,
              name: t("idp.builtin.telegramOidc"),
              hint: t("idp.builtin.telegramLocation"),
              enabled: !!loginOpts.data?.telegram?.oidc_enabled,
              to: "/settings",
              tab: "telegram",
            },
            {
              key: "steam",
              icon: <SteamIcon className="h-4 w-4" />,
              name: t("idp.builtin.steam"),
              hint: t("idp.builtin.securityLocation"),
              enabled: !!loginOpts.data?.steam,
              to: "/settings",
              tab: "security",
            },
            {
              key: "passkey",
              icon: <Fingerprint className="h-4 w-4" />,
              name: t("idp.builtin.passkey"),
              hint: t("idp.builtin.securityLocation"),
              enabled: !!loginOpts.data?.passkey,
              to: "/settings",
              tab: "security",
            },
          ].map((b) => (
            <Card key={b.key} className="min-w-0">
              <CardContent className="flex items-center gap-3 p-3.5">
                <div className="rounded-md bg-muted p-2">{b.icon}</div>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-sm font-medium">{b.name}</span>
                    {b.enabled ? (
                      <Badge variant="success">{t("idp.enabledBadge")}</Badge>
                    ) : (
                      <Badge variant="secondary">{t("idp.disabledBadge")}</Badge>
                    )}
                  </div>
                  <p className="truncate text-xs text-muted-foreground">{b.hint}</p>
                </div>
                <Button asChild variant="outline" size="sm" className="shrink-0">
                  <Link to={b.to} search={{ tab: b.tab }}>
                    {t("idp.configure")}
                    <ArrowRight className="h-3.5 w-3.5" />
                  </Link>
                </Button>
              </CardContent>
            </Card>
          ))}
        </div>
      </section>
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={t("idp.deleteTitle", { name: deleting?.display_name ?? "" })}
        description={t("idp.deleteDescription")}
        confirmLabel={t("common.delete")}
        destructive
        confirmText={deleting?.slug}
        pending={del.isPending}
        onConfirm={() => deleting && del.mutate(deleting)}
      />
    </div>
  );
}
