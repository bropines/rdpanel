import { describe, expect, it } from "vitest";

import { resources, SUPPORTED_LANGUAGES } from "@/i18n";

type Tree = { [k: string]: string | Tree };
const en = resources.en.translation;

const PLURAL = /_(zero|one|two|few|many|other)$/;

function keys(tree: Tree, prefix = ""): string[] {
  return Object.entries(tree).flatMap(([k, v]) =>
    typeof v === "string" ? [prefix + k] : keys(v, `${prefix}${k}.`),
  );
}

/** Keys with plural suffixes collapsed for comparison across languages. */
function baseKeys(tree: Tree): string[] {
  return [...new Set(keys(tree).map((k) => k.replace(PLURAL, "")))].sort();
}

describe("locales", () => {
  it.each(SUPPORTED_LANGUAGES)("%s has exactly the same keys as en (modulo plural forms)", (lang) => {
    expect(baseKeys(resources[lang].translation)).toEqual(baseKeys(en));
  });

  it.each(SUPPORTED_LANGUAGES)("%s has every plural form it needs", (lang) => {
    const localeKeys = new Set(keys(resources[lang].translation));
    const plurals = [...new Set(keys(en).filter((k) => PLURAL.test(k)).map((k) => k.replace(PLURAL, "")))];
    const forms = new Intl.PluralRules(lang).resolvedOptions().pluralCategories;
    expect(plurals.length).toBeGreaterThan(0);
    for (const base of plurals) {
      for (const form of forms) expect(localeKeys.has(`${base}_${form}`), `${base}_${form}`).toBe(true);
    }
  });

  it.each(SUPPORTED_LANGUAGES)("%s has no empty strings and keeps interpolation variables", (lang) => {
    const vars = (s: string) => [...s.matchAll(/\{\{(\w+)\}\}/g)].map((m) => m[1]).sort();
    const flat = (t: Tree, p = ""): Record<string, string> =>
      Object.entries(t).reduce<Record<string, string>>((acc, [k, v]) => {
        if (typeof v === "string") acc[p + k] = v;
        else Object.assign(acc, flat(v, `${p}${k}.`));
        return acc;
      }, {});
    const e = flat(en);
    const locale = flat(resources[lang].translation);
    for (const [k, v] of Object.entries(locale)) {
      expect(v.trim(), k).not.toBe("");
      const enValue = e[k] ?? e[k.replace(PLURAL, "_other")];
      if (enValue === undefined) continue;
      expect(vars(v), k).toEqual(vars(enValue));
    }
  });
});

describe("translation keys used in the code", () => {
  // Literal t("a.b") calls in the app (not mocks or tests): a key missing from
  // the locales renders as the raw key, and the parity test above cannot see it.
  const sources = import.meta.glob(["/src/**/*.{ts,tsx}", "!/src/**/*.test.{ts,tsx}", "!/src/mocks/**", "!/src/test/**"], {
    query: "?raw",
    import: "default",
    eager: true,
  }) as Record<string, string>;
  const known = new Set(baseKeys(en));

  it("every literal key exists in en", () => {
    const missing: string[] = [];
    for (const [file, src] of Object.entries(sources)) {
      for (const m of src.matchAll(/\bt\(\s*"([A-Za-z0-9_]+(?:\.[A-Za-z0-9_]+)+)"/g)) {
        if (m[1] && !known.has(m[1])) missing.push(`${m[1]} (${file})`);
      }
    }
    expect(Object.keys(sources).length).toBeGreaterThan(50);
    expect(missing).toEqual([]);
  });
});
