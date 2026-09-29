import { useCallback, useSyncExternalStore } from "react";

import { navigate } from "../routes";

function subscribe(onChange: () => void) {
  window.addEventListener("popstate", onChange);
  return () => window.removeEventListener("popstate", onChange);
}

function currentSearch() {
  return window.location.search;
}

// The URL owns list filters. Updates preserve unrelated query parameters and
// replace the current history entry, just like typing into the existing lists.
export function useRouteQuery(path: string) {
  const search = useSyncExternalStore(subscribe, currentSearch);
  const update = useCallback((values: Record<string, string>) => {
    const params = new URLSearchParams(window.location.search);
    for (const [key, value] of Object.entries(values)) {
      if (value) params.set(key, value);
      else params.delete(key);
    }
    navigate(path + (params.size ? "?" + params : ""), true);
  }, [path]);

  return [new URLSearchParams(search), update] as const;
}
