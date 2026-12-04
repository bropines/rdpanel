import { fileURLToPath } from "node:url";

import type { Page } from "@playwright/test";

import { adminApi, expect, loginAdmin, test } from "./fixtures";

/**
 * Documentation screenshots from the REAL backend with seed-demo data
 * (run with hbbs so the server page and presence are live):
 *
 *   HBB_BIN=... scripts/e2e-server.sh && cd web && npm run screenshots:real
 *
 * The profile page needs linked OIDC identities the demo cannot produce: it
 * comes from the mock build (npm run screenshots).
 *
 * Every page is taken twice: docs/screenshots/<name>.jpg (light) and
 * <name>-dark.jpg (dark). The README shows the one matching the reader's
 * GitHub theme through <picture>. 1440×900 JPEG, each well under 300 KB.
 */
const OUT = fileURLToPath(new URL("../../../docs/screenshots/", import.meta.url));

type Theme = "light" | "dark";

async function settle(page: Page) {
  await page.waitForLoadState("networkidle");
  await expect(page.locator(".animate-pulse")).toHaveCount(0, { timeout: 15_000 });
  await page.mouse.move(0, 0);
  await page.waitForTimeout(500);
}

function shooter(page: Page, t: Theme) {
  return async (name: string) => {
    await settle(page);
    await page.screenshot({ path: `${OUT}${name}${t === "dark" ? "-dark" : ""}.jpg`, type: "jpeg", quality: 82 });
  };
}

async function theme(page: Page, t: Theme, lang = "en") {
  await page.addInitScript(
    ([t, lang]) => {
      localStorage.setItem("rdpanel-theme", t);
      localStorage.setItem("rdpanel-lang", lang);
      // No welcome tour over the pages (the demo users have small ids).
      for (let id = 1; id <= 50; id++) localStorage.setItem(`rdpanel-onboarding-seen:${id}`, "1");
    },
    [t, lang] as const,
  );
}

test.describe("@screenshots", () => {
  for (const t of ["light", "dark"] as const) {
    test(`login ${t}`, async ({ page }) => {
      await theme(page, t);
      await page.goto("/login");
      await expect(page.getByRole("button", { name: "Sign in", exact: true })).toBeVisible();
      await shooter(page, t)("login");
    });

    test(`admin pages ${t}`, async ({ page }) => {
      const shot = shooter(page, t);
      await theme(page, t);
      await loginAdmin(page);
      // Nice-looking providers for the identity-providers page.
      const list = (await (await page.request.get("/api/v1/admin/identity-providers")).json()) as { items: { slug: string }[] };
      if (!list.items.some((p) => p.slug === "github")) {
        await adminApi(page, "POST", "/identity-providers", { slug: "github", kind: "github", display_name: "GitHub", client_id: "Iv1.8a61f9b3a7aba766", client_secret: "demo", sort_order: 1 });
        await adminApi(page, "POST", "/identity-providers", { slug: "corp-sso", kind: "oidc", display_name: "Corporate SSO", client_id: "rdpanel", client_secret: "demo", issuer: "https://sso.example.com/realms/corp", sort_order: 2, link_by_verified_email: true });
      }
      await page.goto("/");
      await expect(page.getByText("10 devices in total")).toBeVisible();
      await shot("dashboard");

      await page.goto("/devices");
      await expect(page.getByRole("row")).toHaveCount(11);
      await shot("devices");
      await page.getByRole("row", { name: /ws-alexei/ }).first().click();
      await expect(page.getByRole("dialog").getByText("Recent connections")).toBeVisible();
      await shot("device-drawer");

      await page.goto("/users");
      await shot("users");
      await page.getByRole("row", { name: /Ivan Sokolov/ }).click();
      await page.getByRole("dialog").getByRole("tab", { name: "Security" }).click();
      await shot("user-drawer");

      await page.goto("/groups");
      await shot("groups");

      await page.goto("/address-books");
      await page.getByRole("button", { name: /ivan/ }).first().click();
      await expect(page.getByRole("row", { name: /Build 01/ })).toBeVisible();
      await shot("address-books");

      await page.goto("/audit");
      await shot("audit");
      await page.goto("/audit?tab=logins");
      await shot("audit-logins");

      await page.goto("/identity-providers");
      await shot("identity-providers");

      await page.goto("/server");
      await expect(page.getByText("ID server (hbbs)").first()).toBeVisible();
      await shot("server");
      await page.goto("/server?tab=console");
      await page.getByRole("combobox", { name: "Command" }).click();
      await page.getByRole("option", { name: /^h\b|help/ }).first().click();
      await page.getByRole("button", { name: "Run" }).click();
      await expect(page.locator("pre").first()).toBeVisible();
      await shot("server-console");

      await page.goto("/settings");
      await shot("settings");
      await page.goto("/my/sessions");
      await shot("my-sessions");
      await page.goto("/my/devices");
      await shot("my-devices");
    });

    test(`russian ${t}`, async ({ page }) => {
      await theme(page, t, "ru");
      await page.goto("/login");
      await page.getByLabel("Имя пользователя").fill("admin");
      await page.getByLabel("Пароль").fill(process.env.E2E_ADMIN_PASSWORD ?? "e2e-admin-password-1");
      await page.getByRole("button", { name: "Войти", exact: true }).click();
      await expect(page).not.toHaveURL(/\/login/);
      await page.goto("/devices");
      await shooter(page, t)("devices-ru");
    });

    test(`mobile ${t}`, async ({ page }) => {
      await theme(page, t);
      await page.setViewportSize({ width: 390, height: 844 });
      await loginAdmin(page);
      await page.goto("/");
      await shooter(page, t)("dashboard-mobile");
    });
  }
});
