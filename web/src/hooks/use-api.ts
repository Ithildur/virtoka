import { useCallback, useEffect, useRef, useState } from "react";

import { usePortalClient } from "../components/route-area";
import { ApiError, apiMessage, type ApiInit } from "../api/client";
import type { Page } from "../api/types";

export interface QueryState<T> {
  data: T | null;
  error: string | null;
  errorCode?: string | null;
  loading: boolean;
  reload: () => void;
}

export interface PageQueryState<T> extends QueryState<Page<T>> {
  loadingMore: boolean;
  loadMore: () => void;
}

// Defer a due poll until the tab is visible. Navigation cancels the wait.
export function scheduleRefresh(signal: AbortSignal, delay: number, refresh: () => void) {
  if (signal.aborted || delay <= 0) return 0;
  const whenVisible = () => {
    if (document.hidden) {
      document.addEventListener("visibilitychange", whenVisible, { once: true, signal });
    } else if (!signal.aborted) {
      refresh();
    }
  };
  return window.setTimeout(whenVisible, delay);
}

function resourceUnavailable(error: unknown) {
  return error instanceof ApiError && (error.status === 403 || error.status === 404);
}

export function useAPI<T>(
  resourceKey: string | null,
  refreshMilliseconds: number | ((value: T | null) => number) = 0,
  path: string | (() => string) | null = resourceKey,
) {
  const api = usePortalClient();
  const [result, setResult] = useState<{ resourceKey: string; data: T | null; error: string | null; errorCode: string | null } | null>(null);
  const [loading, setLoading] = useState(path !== null);
  const [revision, setRevision] = useState(0);
  const latestResult = useRef(result);
  const dataVersion = useRef(0);

  const reload = useCallback(() => setRevision((value) => value + 1), []);
  const replaceData = useCallback((data: T) => {
    if (!resourceKey) return;
    dataVersion.current += 1;
    const next = { resourceKey, data, error: null, errorCode: null };
    latestResult.current = next;
    setResult(next);
    setLoading(false);
  }, [resourceKey]);
  const updateData = useCallback((update: (current: T) => T) => {
    const current = latestResult.current;
    if (!current || current.resourceKey !== resourceKey || current.data === null) return;
    replaceData(update(current.data));
  }, [resourceKey, replaceData]);
  useEffect(() => {
    if (!path || !resourceKey) {
      latestResult.current = null;
      setResult(null);
      setLoading(false);
      return;
    }
    if (latestResult.current?.resourceKey !== resourceKey) latestResult.current = null;
    setResult((current) => current?.resourceKey === resourceKey ? { ...current, error: null, errorCode: null } : null);
    const controller = new AbortController();
    let first = true;
    let timer = 0;
    const load = async () => {
      // A read started before a write must not overwrite the committed response.
      const version = dataVersion.current;
      const isCurrent = () => !controller.signal.aborted && version === dataVersion.current;
      if (first) setLoading(true);
      try {
        const value = await api<T>(typeof path === "function" ? path() : path, { signal: controller.signal });
        if (isCurrent()) replaceData(value);
      } catch (cause) {
        if (isCurrent()) {
          const next = {
            resourceKey,
            data: resourceUnavailable(cause) ? null : latestResult.current?.data ?? null,
            error: apiMessage(cause),
            errorCode: cause instanceof ApiError ? cause.code : null,
          };
          latestResult.current = next;
          setResult(next);
          setLoading(false);
        }
      } finally {
        first = false;
        const currentValue = latestResult.current?.resourceKey === resourceKey ? latestResult.current.data : null;
        const delay = typeof refreshMilliseconds === "function"
          ? refreshMilliseconds(currentValue)
          : refreshMilliseconds;
        timer = scheduleRefresh(controller.signal, delay, load);
      }
    };
    void load();
    return () => {
      controller.abort();
      if (timer) window.clearTimeout(timer);
    };
  }, [api, path, refreshMilliseconds, resourceKey, revision, replaceData]);

  const current = result?.resourceKey === resourceKey ? result : null;
  return {
    data: current?.data ?? null,
    error: current?.error ?? null,
    errorCode: current?.errorCode ?? null,
    loading: path !== null && resourceKey !== null && (loading || current === null),
    reload,
    replaceData,
    updateData,
  };
}

export function useMutation() {
  const api = usePortalClient();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const active = useRef(0);
  const latest = useRef(0);

  const begin = useCallback(() => {
    active.current += 1;
    latest.current += 1;
    setPending(true);
    setError(null);
    return latest.current;
  }, []);

  const finish = useCallback(() => {
    active.current -= 1;
    if (active.current === 0) setPending(false);
  }, []);

  const run = useCallback(async <T,>(path: string, init: ApiInit, handleError?: (error: ApiError) => boolean): Promise<T | null> => {
    const request = begin();
    try {
      return await api<T>(path, init);
    } catch (cause) {
      if (request === latest.current && !(cause instanceof ApiError && handleError?.(cause))) {
        setError(apiMessage(cause));
      }
      return null;
    } finally {
      finish();
    }
  }, [api, begin, finish]);

  const runVoid = useCallback(async (path: string, init: ApiInit): Promise<boolean> => {
    const request = begin();
    try {
      await api<void>(path, init);
      return true;
    } catch (cause) {
      if (request === latest.current) setError(apiMessage(cause));
      return false;
    } finally {
      finish();
    }
  }, [api, begin, finish]);

  return { pending, error, setError, run, runVoid };
}

export function usePageAPI<T>(path: string | null, refreshMilliseconds = 0): PageQueryState<T> & {
  updateData: (update: (current: Page<T>) => Page<T>) => void;
} {
  const api = usePortalClient();
  const [result, setResult] = useState<{ path: string; page: Page<T>; error: string | null } | null>(null);
  const [loading, setLoading] = useState(path !== null);
  const [loadingMore, setLoadingMore] = useState(false);
  const [revision, setRevision] = useState(0);
  const loaded = useRef({ path, revision, count: 1 });
  const moreController = useRef<AbortController | null>(null);
  const pageGeneration = useRef(0);

  const reload = useCallback(() => setRevision((value) => value + 1), []);
  const updateData = useCallback((update: (current: Page<T>) => Page<T>) => {
    pageGeneration.current += 1;
    setResult((current) => current?.path === path ? { ...current, page: update(current.page) } : current);
  }, [path]);

  useEffect(() => {
    pageGeneration.current += 1;
    if (loaded.current.path !== path) loaded.current = { path, revision, count: 1 };
    setLoadingMore(false);
    if (!path) {
      setResult(null);
      setLoading(false);
      return;
    }
    const controller = new AbortController();
    let timer = 0;
    const schedule = () => {
      timer = scheduleRefresh(controller.signal, refreshMilliseconds, () => void loadSnapshot(false));
    };
    const loadSnapshot = async (initial: boolean) => {
      if (!initial && moreController.current) {
        schedule();
        return;
      }
      const generation = pageGeneration.current;
      if (initial) {
        setLoading(true);
        setResult((current) => current?.path === path ? { ...current, error: null } : null);
      }
      try {
        // A cadence change refreshes the visible pages. An explicit reload starts from page one.
        const requestedPages = !initial || loaded.current.revision === revision ? loaded.current.count : 1;
        const items: T[] = [];
        let nextPath = path;
        let nextCursor = "";
        let loadedPages = 0;
        while (loadedPages < requestedPages) {
          const page = await api<Page<T>>(nextPath, { signal: controller.signal });
          if (generation !== pageGeneration.current) return;
          items.push(...page.items);
          loadedPages += 1;
          nextCursor = page.next_cursor ?? "";
          if (!nextCursor) break;
          nextPath = withCursor(path, nextCursor);
        }
        if (!controller.signal.aborted && generation === pageGeneration.current) {
          pageGeneration.current += 1;
          loaded.current = { path, revision, count: loadedPages };
          setResult({ path, page: { items, next_cursor: nextCursor || undefined }, error: null });
        }
      } catch (cause) {
        if (!controller.signal.aborted && generation === pageGeneration.current) {
          setResult((current) => ({
            path,
            page: current?.path === path && !resourceUnavailable(cause) ? current.page : { items: [] },
            error: apiMessage(cause),
          }));
        }
      } finally {
        if (!controller.signal.aborted) {
          setLoading(false);
          schedule();
        }
      }
    };
    void loadSnapshot(true);
    return () => {
      controller.abort();
      moreController.current?.abort();
      moreController.current = null;
      if (timer) window.clearTimeout(timer);
    };
  }, [api, path, refreshMilliseconds, revision]);

  const current = result?.path === path ? result : null;
  const cursor = current?.page.next_cursor;
  const loadMore = useCallback(() => {
    if (!path || !cursor || moreController.current) return;
    const controller = new AbortController();
    moreController.current = controller;
    setLoadingMore(true);
    const generation = pageGeneration.current + 1;
    pageGeneration.current = generation;
    void api<Page<T>>(withCursor(path, cursor), { signal: controller.signal })
      .then((page) => {
        if (controller.signal.aborted || generation !== pageGeneration.current) return;
        pageGeneration.current += 1;
        loaded.current.count += 1;
        setResult((current) => current?.path === path ? {
          path,
          page: { items: [...current.page.items, ...page.items], next_cursor: page.next_cursor },
          error: null,
        } : current);
      })
      .catch((cause) => {
        if (!controller.signal.aborted && generation === pageGeneration.current) {
          setResult((current) => current?.path === path ? {
            path,
            page: resourceUnavailable(cause) ? { items: [] } : current.page,
            error: apiMessage(cause),
          } : current);
        }
      })
      .finally(() => {
        if (moreController.current === controller) moreController.current = null;
        if (!controller.signal.aborted) setLoadingMore(false);
      });
  }, [api, cursor, path]);
  return {
    data: current?.page ?? null,
    error: current?.error ?? null,
    loading: path !== null && (loading || current === null),
    loadingMore,
    loadMore,
    reload,
    updateData,
  };
}

function withCursor(path: string, cursor: string) {
  const url = new URL(path, window.location.origin);
  url.searchParams.set("cursor", cursor);
  return url.pathname + url.search;
}
