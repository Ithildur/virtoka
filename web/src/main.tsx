import { createRoot } from "react-dom/client";

import { App } from "./App";
import { ApplicationErrorBoundary } from "./components/application-error-boundary";
import { AppearanceProvider, readInitialAppearance } from "./components/appearance-provider";
import { watchSessionChanges } from "./lib/session";
import { setPanelTimeZone } from "./lib/timezone";
import { ToastHost } from "./components/toast";
import { RecentAuthentication } from "./components/recent-authentication";
import { I18nProvider } from "./i18n";
import { applyAccentRGB, applyInitialTheme } from "./theme";
import "./styles/globals.css";

watchSessionChanges();
applyInitialTheme();
const appearance = readInitialAppearance();
if (appearance?.timezone) setPanelTimeZone(appearance.timezone);
if (appearance) applyAccentRGB(appearance.accent_rgb);

createRoot(document.getElementById("root")!).render(
  <I18nProvider>
    <ApplicationErrorBoundary>
      <AppearanceProvider initial={appearance}>
        <App />
        <RecentAuthentication />
        <ToastHost />
      </AppearanceProvider>
    </ApplicationErrorBoundary>
  </I18nProvider>,
);
