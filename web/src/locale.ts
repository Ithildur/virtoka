import { readStored, writeStored } from "./lib/browser-storage";

export type Locale = "zh" | "en";

const localeKey = "virtoka.locale";

export function storedLocale(): Locale {
  return readStored(localeKey) === "en" ? "en" : "zh";
}

export function saveLocale(locale: Locale) {
  writeStored(localeKey, locale);
}

export function localeTag() {
  return storedLocale() === "en" ? "en-US" : "zh-CN";
}
