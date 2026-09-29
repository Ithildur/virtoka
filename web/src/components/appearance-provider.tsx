import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";

import type { Principal } from "../api/types";
import { useAPI } from "../hooks/use-api";
import { applyAccentRGB, isRGB, type RGB } from "../theme";
import { setPanelTimeZone } from "../lib/timezone";

const AppearanceReload = createContext<(() => void) | null>(null);
const defaultBranding = { site_name: "Virtoka", logo_url: "", favicon_url: "" };
const BrandingContext = createContext(defaultBranding);

export const defaultIcon = "/virtoka.svg";

type Appearance = { accent_rgb: RGB; revision: number; site_name: string; logo_url: string; favicon_url: string; timezone: string };

export function readInitialAppearance(): Appearance | null {
  const content = document.querySelector<HTMLMetaElement>('meta[name="virtoka-appearance"]')?.content;
  if (!content) return null;
  try {
    const value = JSON.parse(content) as Partial<Appearance> | null;
    return value && isRGB(value.accent_rgb) && Number.isSafeInteger(value.revision) &&
      typeof value.site_name === "string" && typeof value.logo_url === "string" && typeof value.favicon_url === "string"
      ? value as Appearance : null;
  } catch {
    return null;
  }
}

export function AppearanceProvider({ children, initial }: { children: ReactNode; initial: Appearance | null }) {
  // Vite serves the unprocessed index; only that path needs an initial API read.
  const [requested, setRequested] = useState(initial === null);
  const query = useAPI<Appearance>(requested ? "/api/v1/system/appearance" : null);
  const reloadQuery = query.reload;
  const reload = useCallback(() => {
    setRequested(true);
    reloadQuery();
  }, [reloadQuery]);
  const appearance = query.data ?? initial;
  if (appearance?.timezone) setPanelTimeZone(appearance.timezone);
  useEffect(() => {
    if (appearance && isRGB(appearance.accent_rgb)) applyAccentRGB(appearance.accent_rgb);
  }, [appearance]);
  const branding = {
    site_name: appearance?.site_name ?? defaultBranding.site_name,
    logo_url: appearance?.logo_url ?? "",
    favicon_url: appearance?.favicon_url ?? "",
  };
  useEffect(() => {
    const icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (icon) icon.href = branding.favicon_url || defaultIcon;
  }, [branding.favicon_url]);
  return <AppearanceReload value={reload}><BrandingContext value={branding}>{children}</BrandingContext></AppearanceReload>;
}

export function useBranding() {
  return useContext(BrandingContext);
}

export function usePageTitle(title: string, principal?: Principal) {
  const { site_name } = useBranding();
  const account = principal?.impersonator_id ? principal.display_name : "";
  useEffect(() => {
    document.title = [account, title, site_name].filter(Boolean).join(" · ");
  }, [account, site_name, title]);
}

export function useReloadAppearance() {
  const reload = useContext(AppearanceReload);
  if (!reload) throw new Error("AppearanceProvider is required");
  return reload;
}
