import { Timeline } from "@heroui-pro/react/timeline";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Clock } from "lucide-react";
import { useDeferredValue, useState, type FormEvent } from "react";

import type { ServerSummary } from "../api/portal";
import { maintenanceOverdue, maintenanceStateLabel, noticeKindLabel, type Maintenance, type MaintenanceDelivery, type MaintenancePreview, type MaintenanceRevision, type MaintenanceSpec } from "../api/maintenance";
import type { HostSummary, Principal } from "../api/types";
import { PageHeader } from "../components/app-shell";
import { Area, Field } from "../components/fields";
import { noticeRefreshMilliseconds } from "../components/maintenance-notices";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, Detail, DetailGrid, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, formatDate } from "../components/ui";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useRouteQuery } from "../hooks/use-route-query";
import { useI18n } from "../i18n";
import { formatLocalDateTime, parseLocalTimestamp } from "../lib/timezone";
import { adminPath, navigate } from "../routes";

export function MaintenanceView({ principal, selectedID }: { principal: Principal; selectedID?: string }) {
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  if (selectedID === "new") return canWrite ? <MaintenanceEditor /> : <StatePanel loading={false} error="无权限执行此操作" />;
  return selectedID ? <MaintenanceDetail id={selectedID} canWrite={canWrite} /> : <MaintenanceList canWrite={canWrite} />;
}

function MaintenanceList({ canWrite }: { canWrite: boolean }) {
  const { t } = useI18n();
  const [params, updateQuery] = useRouteQuery(adminPath("/notices"));
  const state = params.get("state") ?? "";
  const query = usePageAPI<Maintenance>("/api/v1/notices?limit=50&state=" + encodeURIComponent(state), noticeRefreshMilliseconds);
  const items = query.data?.items ?? [];
  return <PageCard>
    <PageToolbar onAction={canWrite ? () => navigate(adminPath("/notices/new")) : undefined} actionLabel="新建通知" onRefresh={query.reload} action={
      <SelectField className="w-40" aria-label={t("通知状态")} value={state} onValueChange={(state) => updateQuery({ state })}>
        <SelectOption value="">{t("全部状态")}</SelectOption>
        {(["draft", "published", "in_progress", "completed", "cancelled"] as const).map((status) => <SelectOption key={status} value={status}>{t(maintenanceStateLabel(status))}</SelectOption>)}
      </SelectField>
    } />
    <StatePanel loading={query.loading} error={query.error} empty={!query.loading && !items.length ? "暂无服务通知" : undefined} onRetry={query.reload} />
    {items.length ? <DataTable label="服务通知管理" minWidth="min-w-[760px]"><Table.Header><Table.Column isRowHeader>{t("标题")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("预计开始")}</Table.Column><Table.Column>{t("预计结束")}</Table.Column><Table.Column>{t("预期影响")}</Table.Column></Table.Header><Table.Body>{items.map((notice) => <Table.Row key={notice.id} href={adminPath("/notices/" + notice.id)}><Table.Cell><span className="block max-w-80 truncate font-medium">{notice.title}</span></Table.Cell><Table.Cell>{t(noticeKindLabel(notice.kind))}</Table.Cell><Table.Cell><MaintenanceState notice={notice} /></Table.Cell><Table.Cell>{formatDate(notice.starts_at)}</Table.Cell><Table.Cell>{formatDate(notice.ends_at)}</Table.Cell><Table.Cell><span className="block max-w-64 truncate">{notice.impact}</span></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
    <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
  </PageCard>;
}

function MaintenanceState({ notice }: { notice: Maintenance }) {
  const { t } = useI18n();
  return <span className="inline-flex min-h-6 items-center gap-1.5 text-xs"><span>{t(maintenanceStateLabel(notice.state, notice.kind))}</span>{maintenanceOverdue(notice) ? <span className="inline-flex items-center gap-1 text-warning"><Clock className="size-3" />{t("已超时")}</span> : null}</span>;
}

function noticeEnded(notice: Maintenance | undefined) {
  return notice?.state === "completed" || notice?.state === "cancelled";
}

type NoticeDetail = { notice: Maintenance; delivery_pending: boolean };

function detailInterval(response: NoticeDetail | null) {
  return noticeEnded(response?.notice) && !response?.delivery_pending ? 0 : noticeRefreshMilliseconds;
}

function MaintenanceDetail({ id, canWrite }: { id: string; canWrite: boolean }) {
  const { t } = useI18n();
  const query = useAPI<NoticeDetail>("/api/v1/notices/" + id, detailInterval);
  const notice = query.data?.notice;
  const terminal = noticeEnded(notice);
  const history = usePageAPI<MaintenanceRevision>("/api/v1/notices/" + id + "/revisions?limit=50", terminal ? 0 : noticeRefreshMilliseconds);
  const deliveries = usePageAPI<MaintenanceDelivery>(
    notice ? "/api/v1/notices/" + id + "/deliveries?limit=50" : null,
    detailInterval(query.data),
  );
  const mutation = useMutation();
  const previewMutation = useMutation();
  const [editing, setEditing] = useState<Maintenance | null>(null);
  const [preview, setPreview] = useState<{ revision: number; scope: MaintenancePreview } | null>(null);
  const acceptNotice = (response: { notice: Maintenance }) => {
    query.updateData((current) => ({ ...current, notice: response.notice }));
    if (noticeEnded(response.notice)) query.reload();
    history.reload();
    deliveries.reload();
    setPreview(null);
  };
  const change = async (action: string) => {
    if (!notice) return;
    const response = await mutation.run<{ notice: Maintenance }>("/api/v1/notices/" + id + "/" + action, { method: "POST", body: { expected_revision: notice.revision } });
    if (response) acceptNotice(response);
  };
  const loadPreview = async () => {
    if (!notice) return;
    const response = await previewMutation.run<MaintenancePreview>("/api/v1/notices/" + id + "/audience", { method: "GET" });
    if (response) setPreview({ revision: notice.revision, scope: response });
  };
  if (editing) return <MaintenanceEditor notice={editing} onClose={() => setEditing(null)} onSaved={(response) => {
    acceptNotice(response);
    setEditing(null);
  }} />;
  return <div className="grid min-w-0 gap-4">
    <PageHeader title={notice?.title ?? t("服务通知管理")} action={canWrite && notice && !terminal ? <div className="flex flex-wrap gap-2"><Button size="sm" variant="secondary" onPress={() => setEditing(notice)}>{t("编辑")}</Button>{notice.state === "draft" ? <Button size="sm" isDisabled={mutation.pending || preview?.revision !== notice.revision} onPress={() => void change("publish")}>{t("发布通知")}</Button> : null}{(notice.kind === "maintenance") && notice.state === "published" ? <Button size="sm" isDisabled={mutation.pending} onPress={() => void change("start")}>{t("开始维护")}</Button> : null}{(notice.state === "in_progress" || notice.kind !== "maintenance" && notice.state === "published") ? <Button size="sm" isDisabled={mutation.pending} onPress={() => void change("complete")}>{t(notice.kind !== "maintenance" ? "结束通知" : "完成维护")}</Button> : null}<Button size="sm" variant="danger-soft" isDisabled={mutation.pending} onPress={() => void change("cancel")}>{t("撤回通知")}</Button></div> : null} />
    <StatePanel loading={query.loading} error={query.error || mutation.error} onRetry={query.reload} />
    {notice ? <PageCard><SectionHeader title="通知内容" /><div className="grid gap-4 p-4"><MaintenanceState notice={notice} /><p className="whitespace-pre-wrap break-words text-sm">{notice.content}</p><DetailGrid><Detail label="类型">{t(noticeKindLabel(notice.kind))}</Detail><Detail label="提醒方式">{t(notice.read_policy === "always" ? "每次访问提醒" : "允许本地已读")}</Detail>{(notice.kind === "maintenance") ? <><Detail label="预期影响">{notice.impact}</Detail><Detail label="预计开始">{formatDate(notice.starts_at)}</Detail><Detail label="预计结束">{formatDate(notice.ends_at)}</Detail><Detail label="实际开始">{formatDate(notice.started_at)}</Detail></> : null}<Detail label="实际结束">{formatDate(notice.finished_at)}</Detail></DetailGrid></div></PageCard> : null}
    {notice && !terminal ? <PageCard><SectionHeader title="影响范围" action={<Button size="sm" variant="secondary" isDisabled={previewMutation.pending} onPress={() => void loadPreview()}>{t("预览影响范围")}</Button>} /><StatePanel loading={previewMutation.pending} error={previewMutation.error} />{preview?.revision === notice.revision ? <MaintenanceScope preview={preview.scope} /> : null}</PageCard> : null}
    <PageCard><SectionHeader title="通知记录" /><StatePanel loading={history.loading} error={history.error} onRetry={history.reload} /><Timeline className="p-4" density="compact" size="sm">{history.data?.items.map((entry) => <Timeline.Item key={entry.revision}><Timeline.Marker aria-hidden="true"><Clock className="size-3" /></Timeline.Marker><Timeline.Content><div className="flex flex-wrap justify-between gap-2 text-sm"><span>{t(actionLabel(entry.action, entry.kind))}</span><time className="text-xs text-muted">{formatDate(entry.updated_at)}</time></div><p className="whitespace-pre-wrap break-words text-xs text-muted">{entry.content}</p>{entry.starts_at ? <p className="text-xs text-muted">{formatDate(entry.starts_at)} — {formatDate(entry.ends_at)}</p> : null}</Timeline.Content></Timeline.Item>)}</Timeline><PageContinuation hasMore={Boolean(history.data?.next_cursor)} loading={history.loadingMore} onLoad={history.loadMore} /></PageCard>
    <PageCard><SectionHeader title="邮件投递" /><StatePanel loading={deliveries.loading} error={deliveries.error} empty={!deliveries.loading && !deliveries.data?.items.length ? "暂无邮件投递" : undefined} onRetry={deliveries.reload} />{deliveries.data?.items.length ? <DataTable label="邮件投递" minWidth="min-w-[620px]"><Table.Header><Table.Column isRowHeader>{t("用户")}</Table.Column><Table.Column>{t("通知")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column></Table.Header><Table.Body>{deliveries.data.items.map((delivery) => <Table.Row key={delivery.id}><Table.Cell><a className="text-accent" href={adminPath("/users/" + delivery.user_id)}>{delivery.user_name || delivery.user_id}</a></Table.Cell><Table.Cell>{t(deliveryLabel(delivery.kind))}</Table.Cell><Table.Cell>{t(delivery.state === "not_sent" ? "未发送" : delivery.state)}{delivery.error_code ? <span className="block text-xs text-muted">{t(delivery.error_code === "superseded" ? "通知已被后续变更替代" : delivery.error_code)}</span> : null}</Table.Cell><Table.Cell>{formatDate(delivery.created_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(deliveries.data?.next_cursor)} loading={deliveries.loadingMore} onLoad={deliveries.loadMore} /></PageCard>
  </div>;
}

function MaintenanceEditor({ notice, onClose, onSaved }: {
  notice?: Maintenance;
  onClose?: () => void;
  onSaved?: (response: { notice: Maintenance }) => void;
}) {
  const { t } = useI18n();
  const seedIDs = [...new Set(new URLSearchParams(window.location.search).getAll("server_id"))].slice(0, 200);
  const [kind, setKind] = useState<Maintenance["kind"]>(notice ? notice.kind : "general");
  const [readPolicy, setReadPolicy] = useState<Maintenance["read_policy"]>(notice ? notice.read_policy : "remember");
  const fixedAudience = notice?.kind === "abuse" && notice.state !== "draft";
  const [title, setTitle] = useState(notice?.title ?? "");
  const [content, setContent] = useState(notice?.content ?? "");
  const [impact, setImpact] = useState(notice?.impact ?? "");
  const [start, setStart] = useState(() => localTime(notice?.starts_at ?? new Date(Date.now() + 3600_000).toISOString()));
  const [end, setEnd] = useState(() => localTime(notice?.ends_at ?? new Date(Date.now() + 7200_000).toISOString()));
  const [scope, setScope] = useState(notice?.server_ids?.length || seedIDs.length ? "servers" : "hosts");
  const [selected, setSelected] = useState<string[]>(notice?.server_ids ?? notice?.host_ids?.map(String) ?? seedIDs);
  const [search, setSearch] = useState("");
  const term = useDeferredValue(search.trim());
  const hosts = usePageAPI<HostSummary>(scope === "hosts" ? "/api/v1/hosts?limit=200&q=" + encodeURIComponent(term) : null);
  const servers = usePageAPI<ServerSummary["admin"]>(scope === "servers" ? "/api/v1/servers?limit=200&q=" + encodeURIComponent(term) : null);
  const mutation = useMutation();
  const previewMutation = useMutation();
  const [preview, setPreview] = useState<{ key: string; scope: MaintenancePreview } | null>(null);
  const startsAt = parseLocalTimestamp(start, notice?.starts_at), endsAt = parseLocalTimestamp(end, notice?.ends_at);
  const scopeIDs = scope === "hosts" ? { host_ids: selected.map(Number) } : { server_ids: selected };
  const fields = { kind, read_policy: readPolicy, title, content, ...scopeIDs };
  const spec: MaintenanceSpec | null = kind !== "maintenance" ? { ...fields, impact: "" }
    : startsAt && endsAt ? { ...fields, impact, starts_at: startsAt, ends_at: endsAt } : null;
  const key = JSON.stringify(spec);
  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!spec) { mutation.setError(t("维护时间无效")); return; }
    const response = await mutation.run<{ notice: Maintenance }>(notice ? "/api/v1/notices/" + notice.id + "/update" : "/api/v1/notices", { method: "POST", body: notice ? { expected_revision: notice.revision, spec } : spec });
    if (!response) return;
    if (onSaved) onSaved(response);
    else navigate(adminPath("/notices/" + response.notice.id));
  };
  const loadPreview = async () => {
    if (!spec) return;
    const response = await previewMutation.run<MaintenancePreview>(fixedAudience ? "/api/v1/notices/" + notice.id + "/audience" : "/api/v1/notices/preview", fixedAudience ? { method: "GET" } : { method: "POST", body: spec });
    if (response) setPreview({ key, scope: response });
  };
  const filtered = (scope === "hosts" ? hosts.data?.items.map((host) => ({ id: String(host.id), name: host.name })) : servers.data?.items.map((server) => ({ id: server.server.id, name: server.server.name }))) ?? [];
  const close = () => { if (onClose) onClose(); else navigate(adminPath("/notices")); };
  return <form id="maintenance-editor" className="grid min-w-0 gap-4" onSubmit={(event) => void save(event)}>
    <PageHeader title={notice ? t("编辑通知") : t("新建通知")} action={<div className="flex gap-2"><Button size="sm" variant="secondary" onPress={close}>{t("取消")}</Button><Button size="sm" type="submit" form="maintenance-editor" isDisabled={mutation.pending || selected.length === 0}>{t(notice ? "保存" : "保存草稿")}</Button></div>} />
    <StatePanel loading={false} error={mutation.error} />
    <PageCard><SectionHeader title="通知内容" /><div className="grid gap-4 p-4"><div className="grid gap-4 sm:grid-cols-2"><SelectField label="通知类型" aria-label={t("通知类型")} value={kind} isDisabled={Boolean(notice && notice.state !== "draft")} onValueChange={(value) => setKind(value as Maintenance["kind"])}>{(["general", "maintenance", "abuse"] as const).map((value) => <SelectOption key={value} value={value}>{t(noticeKindLabel(value))}</SelectOption>)}</SelectField><SelectField label="提醒方式" aria-label={t("提醒方式")} value={readPolicy} onValueChange={(value) => setReadPolicy(value as Maintenance["read_policy"])}><SelectOption value="remember">{t("允许本地已读")}</SelectOption><SelectOption value="always">{t("每次访问提醒")}</SelectOption></SelectField></div><Field label="标题" value={title} onChange={setTitle} required /><Area label="通知内容" value={content} onChange={setContent} required />{kind === "maintenance" ? <><Field label="预期影响" value={impact} onChange={setImpact} required /><div className="grid gap-4 sm:grid-cols-2"><Field label="预计开始" type="datetime-local" value={start} onChange={setStart} required /><Field label="预计结束" type="datetime-local" value={end} onChange={setEnd} required /></div></> : null}</div></PageCard>
    <PageCard><SectionHeader title="影响范围" action={<span className="text-xs text-muted">{t("已选择 {count} 项", { count: selected.length })}</span>} /><div className="grid gap-3 p-4"><div className="grid gap-3 sm:grid-cols-2"><SelectField label="范围类型" aria-label={t("范围类型")} value={scope} isDisabled={fixedAudience} onValueChange={(next) => { setScope(next); setSelected([]); }}><SelectOption value="hosts">{t("宿主机")}</SelectOption><SelectOption value="servers">{t("指定实例")}</SelectOption></SelectField><Field label="搜索" value={search} onChange={setSearch} /></div><StatePanel loading={hosts.loading || servers.loading} error={hosts.error || servers.error} /><div className="grid max-h-72 gap-2 overflow-y-auto rounded-lg border border-separator p-3 sm:grid-cols-2">{filtered.map((option) => <Checkbox key={option.id} isSelected={selected.includes(option.id)} isDisabled={fixedAudience || !selected.includes(option.id) && selected.length >= 200} onChange={(checked) => setSelected((previous) => checked ? [...previous, option.id] : previous.filter((id) => id !== option.id))}><Checkbox.Content className="flex min-w-0 items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span className="truncate">{option.name}</span></Checkbox.Content></Checkbox>)}</div><PageContinuation hasMore={Boolean(scope === "hosts" ? hosts.data?.next_cursor : servers.data?.next_cursor)} loading={scope === "hosts" ? hosts.loadingMore : servers.loadingMore} onLoad={scope === "hosts" ? hosts.loadMore : servers.loadMore} /><Button className="justify-self-start" size="sm" variant="secondary" isDisabled={!spec || !selected.length || previewMutation.pending} onPress={() => void loadPreview()}>{t("预览影响范围")}</Button><StatePanel loading={previewMutation.pending} error={previewMutation.error} /></div>{preview?.key === key ? <MaintenanceScope preview={preview.scope} /> : null}</PageCard>
  </form>;
}

function MaintenanceScope({ preview }: { preview: MaintenancePreview }) {
  const { t } = useI18n();
  const [visible, setVisible] = useState(50);
  return <div className="grid min-w-0 gap-3"><p className="px-4 text-sm">{t("影响 {servers} 台实例、{users} 位用户", { servers: preview.server_count, users: preview.user_count })}</p>{preview.servers.length ? <DataTable label="受影响实例" minWidth="min-w-[480px]"><Table.Header><Table.Column isRowHeader>{t("实例")}</Table.Column><Table.Column>{t("所有者")}</Table.Column></Table.Header><Table.Body>{preview.servers.slice(0, visible).map((server) => <Table.Row key={server.server_id}><Table.Cell><a href={adminPath("/servers/" + server.server_id)} className="text-accent">{server.name}</a></Table.Cell><Table.Cell><a href={adminPath("/users/" + server.owner_id)} className="text-accent">{server.owner_name || server.owner_id}</a></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={visible < preview.servers.length} loading={false} onLoad={() => setVisible((count) => count + 50)} /></div>;
}

function localTime(value: string) { return formatLocalDateTime(new Date(value)); }
function actionLabel(action: string, kind: Maintenance["kind"]) { if (action === "complete" && kind !== "maintenance") return "结束通知"; return ({ create: "创建草稿", update: "更新通知", publish: "发布通知", start: "开始维护", complete: "完成维护", cancel: "撤回通知" } as Record<string, string>)[action] ?? action; }
function deliveryLabel(kind: string) { return ({ "maintenance.published": "发布通知", "maintenance.updated": "更新通知", "maintenance.completed": "完成维护", "maintenance.cancelled": "撤回通知", "maintenance.released": "影响解除", "notice.published": "发布通知", "notice.updated": "更新通知", "notice.completed": "结束通知", "notice.cancelled": "撤回通知", "notice.released": "关联解除" } as Record<string, string>)[kind] ?? kind; }
