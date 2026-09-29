import { useEffect, useState } from "react";

type Draft<T> = {
  base: T;
  draft: T;
  revision: number;
  sourceKey: string;
};

export function useVersionedDraft<T>(
  sourceKey: string,
  value: T | null,
  revision: number | null,
  equal: (left: T, right: T) => boolean,
) {
  const [state, setState] = useState<Draft<T> | null>(null);

  useEffect(() => {
    if (value === null || revision === null) return;
    setState((current) => {
      if (!current || current.sourceKey !== sourceKey) return createDraft(sourceKey, value, revision);
      if (current.revision >= revision || !equal(current.base, current.draft)) return current;
      return createDraft(sourceKey, value, revision);
    });
  }, [equal, revision, sourceKey, value]);

  return {
    commit: (saved: T, savedRevision: number) => setState(createDraft(sourceKey, saved, savedRevision)),
    dirty: Boolean(state && !equal(state.base, state.draft)),
    draft: state?.draft ?? null,
    expectedRevision: state?.revision ?? null,
    reset: () => {
      if (value !== null && revision !== null) setState(createDraft(sourceKey, value, revision));
    },
    setDraft: (draft: T) => setState((current) => current ? { ...current, draft } : current),
    stale: Boolean(state && revision !== null && revision > state.revision),
  };
}

function createDraft<T>(sourceKey: string, value: T, revision: number): Draft<T> {
  return { base: structuredClone(value), draft: structuredClone(value), revision, sourceKey };
}
