import { useEffect, type Key } from "react";

import { readStored, writeStored } from "../lib/browser-storage";
import { navigate } from "../routes";

export function useWorkspaceTab<T extends string>(storageKey: string, tabs: readonly T[], fallback: T) {
  const search = window.location.search;
  const requested = new URLSearchParams(search).get("tab");
  const stored = readStored(storageKey);
  const active = isTab(requested, tabs) ? requested : isTab(stored, tabs) ? stored : fallback;

  useEffect(() => {
    writeStored(storageKey, active);
    if (requested === active) return;
    navigate(workspacePath(active), true);
  }, [active, requested, storageKey]);

  const select = (key: Key) => {
    const next = String(key);
    if (!isTab(next, tabs) || next === active) return;
    writeStored(storageKey, next);
    navigate(workspacePath(next));
  };

  return [active, select] as const;
}

function isTab<T extends string>(value: string | null, tabs: readonly T[]): value is T {
  return value !== null && tabs.includes(value as T);
}

function workspacePath(tab: string) {
  const params = new URLSearchParams(window.location.search);
  params.set("tab", tab);
  return window.location.pathname + "?" + params;
}
