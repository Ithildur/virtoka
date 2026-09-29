import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Bell, Clock } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import { maintenanceOverdue, maintenanceStateLabel, noticeKindLabel, type Notice } from "../api/maintenance";
import { usePortalClient } from "./route-area";
import { apiMessage } from "../api/client";
import { useI18n } from "../i18n";
import { scheduleRefresh } from "../hooks/use-api";
import { useNoticeReader } from "../hooks/use-notice-reader";
import { PageCard, SectionHeader, StatePanel, formatDate } from "./ui";

export const noticeRefreshMilliseconds = 15_000;

export function useMaintenanceNotices(ids: string[]) {
  const api = usePortalClient();
  const key = JSON.stringify([...new Set(ids)].sort());
  const [result, setResult] = useState<{ key: string; servers: Record<string, Notice[]>; error: string | null } | null>(null);
  const [revision, setRevision] = useState(0);
  const reload = useCallback(() => setRevision((value) => value + 1), []);
  useEffect(() => {
    const selected: string[] = JSON.parse(key);
    const controller = new AbortController();
    let timer = 0;
    const load = async () => {
      try {
        const servers: Record<string, Notice[]> = {};
        for (let offset = 0; offset < selected.length; offset += 200) {
          const params = new URLSearchParams(selected.slice(offset, offset + 200).map((id) => ["server_id", id]));
          const response = await api<{ servers: Record<string, Notice[]> }>("/api/v1/server-notices?" + params, { signal: controller.signal });
          Object.assign(servers, response.servers);
        }
        if (!controller.signal.aborted) setResult({ key, servers, error: null });
      } catch (cause) {
        if (!controller.signal.aborted) setResult({ key, servers: {}, error: apiMessage(cause) });
      } finally {
        timer = scheduleRefresh(controller.signal, noticeRefreshMilliseconds, load);
      }
    };
    void load();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [api, key, revision]);
  const current = result?.key === key ? result : null;
  return { data: current ? { servers: current.servers } : null, error: current?.error ?? null, reload };
}

export function MaintenanceMark({ notices }: { notices?: Notice[] }) {
  const { t } = useI18n();
  const reader = useNoticeReader();
  if (!notices?.length) return null;
  const unread = notices.some((notice) => !reader?.isRead(notice));
  const label = notices.every((notice) => notice.kind === "maintenance") ? "计划维护" : "服务通知";
  return <span className={`inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-2 text-xs font-medium ${unread ? "bg-warning/10 text-warning" : "bg-default text-muted"}`}><Bell aria-hidden="true" className="size-3" />{t(label)}{notices.length > 1 ? ` · ${notices.length}` : ""}{reader && !unread ? <span>{t("已读")}</span> : null}</span>;
}

export function NoticeContent({ notice }: { notice: Notice }) {
  const { t } = useI18n();
  return <div className="grid min-w-0 gap-2 text-sm">
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted"><span>{t(maintenanceStateLabel(notice.state, notice.kind))}</span>{(notice.kind === "maintenance") ? <span>{formatDate(notice.starts_at)} — {formatDate(notice.ends_at)}</span> : null}{maintenanceOverdue(notice) ? <span className="inline-flex items-center gap-1 font-medium text-warning"><Clock aria-hidden="true" className="size-3" />{t("维护超时，等待完成确认")}</span> : null}</div>
    <p className="whitespace-pre-wrap break-words">{notice.content}</p>
    {notice.impact ? <p className="break-words">{t("预期影响")}：{notice.impact}</p> : null}
  </div>;
}

export function MaintenanceNotices({ serverID }: { serverID: string }) {
  const query = useMaintenanceNotices([serverID]);
  return <><StatePanel loading={false} error={query.error} onRetry={query.reload} /><NoticeCards notices={query.data?.servers[serverID] ?? []} /></>;
}

export function UserNoticeList() {
  const reader = useNoticeReader();
  if (!reader) return null;
  return <PageCard>
    <SectionHeader title="服务通知" />
    <StatePanel loading={reader.loading} error={reader.error} onRetry={reader.reload} empty={!reader.loading && !reader.error && !reader.notices.length ? "暂无服务通知" : undefined} />
    {reader.notices.length ? <div className="p-3"><NoticeCards notices={reader.notices} /></div> : null}
  </PageCard>;
}

function NoticeCards({ notices }: { notices: Notice[] }) {
  const { t } = useI18n();
  const reader = useNoticeReader();
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  return <div className="grid min-w-0 gap-2">
    {notices.map((notice) => <Alert key={notice.id} className="min-w-0" status={notice.kind === "abuse" ? "danger" : notice.kind === "general" ? "accent" : "warning"}>
      <Alert.Indicator><Bell aria-hidden="true" className="size-4" /></Alert.Indicator>
      <Alert.Content className="min-w-0">
        <Alert.Title className="break-words">{notice.title}</Alert.Title><span className="text-xs text-muted">{t(noticeKindLabel(notice.kind))}{reader?.isRead(notice) ? " · " + t("已读") : ""}</span>
        {!reader?.isRead(notice) || expanded.has(notice.id) ? <NoticeContent notice={notice} /> : null}
        {reader ? <div className="mt-2 flex gap-2">{reader.isRead(notice) ? <Button size="sm" variant="ghost" onPress={() => setExpanded((previous) => { const next = new Set(previous); if (next.has(notice.id)) next.delete(notice.id); else next.add(notice.id); return next; })}>{t(expanded.has(notice.id) ? "收起" : "查看通知")}</Button> : notice.read_policy !== "always" ? <Button size="sm" variant="secondary" onPress={() => reader.markRead(notice)}>{t("标为已读")}</Button> : null}</div> : null}
      </Alert.Content>
    </Alert>)}
  </div>;
}
