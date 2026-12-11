import { describe, expect, it } from "vitest";

import i18n, { initI18n } from "@/i18n";
import { findLanguage, htmlLang, LANGUAGES, languageName, matchLanguage, SUPPORTED_LANGUAGES } from "@/i18n/languages";

type Tree = { [k: string]: string | Tree };

/** Every file in locales/, whole (the app itself loads them on demand). */
const files = import.meta.glob<Tree>("./locales/*.json", { eager: true, import: "default" });
const resources: Record<string, { translation: Tree }> = Object.fromEntries(
  Object.entries(files).map(([path, tree]) => [path.replace(/^.*\/|\.json$/g, ""), { translation: tree }]),
);
const en = resources.en!.translation;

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
    expect(baseKeys(resources[lang]!.translation)).toEqual(baseKeys(en));
  });

  it.each(SUPPORTED_LANGUAGES)("%s has every plural form it needs", (lang) => {
    const localeKeys = new Set(keys(resources[lang]!.translation));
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
    const locale = flat(resources[lang]!.translation);
    for (const [k, v] of Object.entries(locale)) {
      expect(v.trim(), k).not.toBe("");
      const enValue = e[k] ?? e[k.replace(PLURAL, "_other")];
      if (enValue === undefined) continue;
      expect(vars(v), k).toEqual(vars(enValue));
    }
  });
});

describe("language list", () => {
  it("is discovered from the locale files, English first", () => {
    expect(SUPPORTED_LANGUAGES).toEqual(Object.keys(resources).sort((a, b) => (a === "en" ? -1 : b === "en" ? 1 : a.localeCompare(b))));
    expect(SUPPORTED_LANGUAGES[0]).toBe("en");
    expect(SUPPORTED_LANGUAGES).toEqual(expect.arrayContaining(["en", "ru", "de", "es", "zh"]));
  });

  it.each(LANGUAGES.map((l) => l.code))("%s names itself and has a valid html lang", (code) => {
    const meta = resources[code]!.translation.meta as Tree;
    expect(meta.name).toBe(languageName(code));
    expect(languageName(code)).not.toBe(code);
    expect(() => new Intl.Locale(htmlLang(code))).not.toThrow();
  });

  it("maps browser tags to a file", () => {
    expect(findLanguage("zh-CN")).toBe("zh");
    expect(findLanguage("DE-at")).toBe("de");
    expect(findLanguage("es-ES")).toBe("es");
    expect(findLanguage("es-419")).toBe("es");
    expect(findLanguage("fr")).toBeUndefined();
    expect(matchLanguage(null, "fr-FR", "ru")).toBe("ru");
    expect(matchLanguage("xx")).toBe("en");
    expect(htmlLang("zh")).toBe("zh-Hans");
  });

  it("loads another language on demand", async () => {
    await initI18n();
    await i18n.changeLanguage("de");
    expect(i18n.resolvedLanguage).toBe("de");
    expect(i18n.t("nav.devices")).toBe((resources.de!.translation.nav as Tree).devices);
    expect(document.documentElement.lang).toBe("de");
    await i18n.changeLanguage("zh");
    expect(document.documentElement.lang).toBe("zh-Hans");
    await i18n.changeLanguage("en");
    expect(i18n.t("nav.devices")).toBe("Devices");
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
