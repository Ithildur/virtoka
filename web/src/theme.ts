import { readStored, writeStored } from "./lib/browser-storage";
import { accentForeground, darkAccentText, type RGB } from "./lib/accent-color";

export type { RGB } from "./lib/accent-color";

export type ThemeMode = "light" | "dark";

export const defaultAccentRGB: RGB = [0, 107, 234];

export function isRGB(value: unknown): value is RGB {
  return Array.isArray(value) && value.length === 3 &&
    value.every(channel => typeof channel === "number" && Number.isInteger(channel) && channel >= 0 && channel <= 255);
}

export function applyAccentRGB(color: RGB) {
  document.documentElement.style.setProperty("--accent", `rgb(${color.join(", ")})`);
  document.documentElement.style.setProperty("--accent-foreground", accentForeground(color));
  document.documentElement.style.setProperty("--accent-text-dark", `rgb(${darkAccentText(color).join(", ")})`);
}

const themeStorageKey = "virtoka-theme";

export function applyInitialTheme() {
  applyTheme(initialTheme());
}

export function initialTheme(): ThemeMode {
  return storedTheme() ?? systemTheme();
}

export function persistTheme(theme: ThemeMode) {
  writeStored(themeStorageKey, theme);
  applyTheme(theme);
}

function applyTheme(theme: ThemeMode) {
  if (typeof document === "undefined") {
    return;
  }
  const root = document.documentElement;
  root.dataset.theme = theme;
  root.classList.toggle("dark", theme === "dark");
  root.style.colorScheme = theme;
  document.querySelector('meta[name="theme-color"]')?.setAttribute("content", theme === "dark" ? "#11151c" : "#f5f7fa");
}

function storedTheme(): ThemeMode | null {
  const value = readStored(themeStorageKey);
  if (value === "light" || value === "dark") {
    return value;
  }
  return null;
}

function systemTheme(): ThemeMode {
  if (typeof window === "undefined") {
    return "light";
  }
  return window.matchMedia("(prefers-color-scheme: dark)").matches
    ? "dark"
    : "light";
}
