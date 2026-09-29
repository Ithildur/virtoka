import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
import { useEffect, useState, type ReactNode } from "react";

import { noticeKindLabel, type Notice } from "../api/maintenance";
import { useAPI } from "../hooks/use-api";
import { NoticeReadContext } from "../hooks/use-notice-reader";
import { useI18n } from "../i18n";
import { readStored, writeStored } from "../lib/browser-storage";
import { NoticeContent, noticeRefreshMilliseconds } from "./maintenance-notices";

type Reads = Record<string, number>;

function readVersions(key: string): Reads {
  try {
    const value: unknown = JSON.parse(readStored(key) ?? "{}");
    if (!value || typeof value !== "object" || Array.isArray(value)) return {};
    return Object.fromEntries(Object.entries(value).filter(([id, revision]) => id.length <= 128 && Number.isSafeInteger(revision) && revision > 0).slice(-1000));
  } catch { return {}; }
}

// One mounted user visit owns temporary dismissal; only explicit reads survive a visit.
export function UserNotices({ accountID, children }: { accountID: string; children: ReactNode }) {
  const { t } = useI18n();
  const storageKey = "virtoka.notice-reads.v1:" + encodeURIComponent(accountID);
  const [reads, setReads] = useState<Reads>(() => readVersions(storageKey));
  const [dismissed, setDismissed] = useState<Set<string>>(() => new Set());
  const query = useAPI<{ items: Notice[] }>("/api/v1/notices/inbox", noticeRefreshMilliseconds);
  useEffect(() => {
    const change = (event: StorageEvent) => { if (event.key === storageKey || event.key === null) setReads(readVersions(storageKey)); };
    window.addEventListener("storage", change);
    return () => window.removeEventListener("storage", change);
  }, [storageKey]);
  const isRead = (notice: Notice) => notice.read_policy !== "always" && reads[notice.id] === notice.revision;
  const markRead = (notice: Notice) => {
    if (notice.read_policy === "always") return;
    const next = Object.fromEntries(Object.entries({ ...reads, ...readVersions(storageKey), [notice.id]: notice.revision }).slice(-1000));
    writeStored(storageKey, JSON.stringify(next));
    setReads(next);
  };
  const current = query.data?.items?.find((notice) => !isRead(notice) && !dismissed.has(notice.id + ":" + notice.revision));
  const dismiss = () => { if (current) setDismissed((previous) => new Set(previous).add(current.id + ":" + current.revision)); };
  return <NoticeReadContext.Provider value={{ isRead, markRead, notices: query.data?.items ?? [], loading: query.loading && !query.data, error: query.error, reload: query.reload }}>
    {children}
    <Modal.Backdrop isOpen={Boolean(current)} onOpenChange={(open) => { if (!open) dismiss(); }}>
      <Modal.Container size="md" placement="center" scroll="inside">
        <Modal.Dialog>
          <Modal.CloseTrigger aria-label={t("关闭")} />
          <Modal.Header><span className="text-xs text-muted">{current ? t(noticeKindLabel(current.kind)) : ""}</span><Modal.Heading className="break-words pr-6">{current?.title}</Modal.Heading></Modal.Header>
          <Modal.Body>{current ? <NoticeContent notice={current} /> : null}</Modal.Body>
          <Modal.Footer><Button size="sm" variant="secondary" onPress={dismiss}>{t(current?.read_policy === "always" ? "知道了" : "稍后提醒")}</Button>{current && current.read_policy !== "always" ? <Button size="sm" onPress={() => markRead(current)}>{t("标为已读")}</Button> : null}</Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  </NoticeReadContext.Provider>;
}
