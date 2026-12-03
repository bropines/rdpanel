import i18n, { type BackendModule, type ResourceLanguage } from "i18next";
import LanguageDetector from "i18next-browser-languagedetector";
import { initReactI18next } from "react-i18next";

import { DEFAULT_LANGUAGE, findLanguage, htmlLang, SUPPORTED_LANGUAGES } from "@/i18n/languages";
import en from "@/i18n/locales/en.json";

export { DEFAULT_LANGUAGE, LANGUAGES, languageName, matchLanguage, SUPPORTED_LANGUAGES } from "@/i18n/languages";
export type { Language } from "@/i18n/languages";

/**
 * Every other locale is its own chunk, fetched when it is picked. The "?lang"
 * query keeps these modules apart from the meta-only imports in ./languages,
 * so the main bundle does not pull in whole translations.
 */
const loaders = import.meta.glob<ResourceLanguage>(["./locales/*.json", "!./locales/en.json"], {
  query: "?lang",
  import: "default",
});

const localeBackend: BackendModule = {
  type: "backend",
  init() {},
  read(lng, _ns, callback) {
    const load = loaders[`./locales/${lng}.json`];
    if (!load) {
      callback(new Error(`no locale ${lng}`), false);
      return;
    }
    load().then(
      (data) => callback(null, data),
      (err: unknown) => callback(err instanceof Error ? err : new Error(String(err)), false),
    );
  },
};

let ready: Promise<unknown> | undefined;

/**
 * Initialises i18next: stored choice first, then the browser language, with
 * English as fallback. Resolves once the chosen language has loaded; render
 * after it to avoid a flash of English.
 */
export function initI18n(): Promise<unknown> {
  if (ready) return ready;
  i18n.on("languageChanged", (lng) => {
    document.documentElement.lang = htmlLang(i18n.resolvedLanguage ?? lng);
  });
  ready = i18n
    .use(localeBackend)
    .use(LanguageDetector)
    .use(initReactI18next)
    .init({
      resources: { [DEFAULT_LANGUAGE]: { translation: en } },
      partialBundledLanguages: true,
      fallbackLng: DEFAULT_LANGUAGE,
      supportedLngs: [...SUPPORTED_LANGUAGES],
      load: "currentOnly",
      interpolation: { escapeValue: false },
      detection: {
        order: ["localStorage", "navigator"],
        lookupLocalStorage: "rdpanel-lang",
        caches: ["localStorage"],
        // "zh-CN" → "zh": the file name; unknown tags pass through so the next one is tried.
        convertDetectedLanguage: (lng: string) => findLanguage(lng) ?? lng,
      },
    });
  return ready;
}

export default i18n;
