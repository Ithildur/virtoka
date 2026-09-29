import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Archive, Check, Pencil } from "lucide-react";
import { useDeferredValue, useState, type FormEvent } from "react";

import { GiB, MiB, formatScaledInteger, scaleDecimal } from "../api/quantity";
import type { BackupPlan, BackupPlanDraft, BackupPlanRevision, BackupPolicy, HostSummary, Principal, StorageLocation, StoragePool } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, Detail, DetailGrid, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, Status, formatBytes, formatDate } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { listSearchParams, useI18n, type Translate } from "../i18n";
import { formatScheduleTime, parseScheduleTime } from "../lib/timezone";
import { adminPath } from "../routes";
import { RepositoryManagement } from "./repository-management";
import { RetainedBackups } from "./retained-backups";

const tabs = ["configuration", "revisions"] as const;
const workspaceTabs = ["plans", "repositories", "history"] as const;

export function BackupPlansView({ principal, selectedID }: { principal: Principal; selectedID?: string }) {
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  return selectedID ? <BackupPlanDetail planID={selectedID} canWrite={canWrite} /> : <BackupWorkspace principal={principal} canWrite={canWrite} />;
}

function BackupWorkspace({ principal, canWrite }: { principal: Principal; canWrite: boolean }) {
  const { t } = useI18n();
  const [tab, selectTab] = useWorkspaceTab("virtoka.backups.tab", workspaceTabs, "plans");
  const hosts = usePageAPI<HostSummary>(tab === "repositories" ? "/api/v1/hosts?limit=200" : null, 30_000);
  const pools = usePageAPI<StoragePool>(tab === "repositories" ? "/api/v1/storage-pools?limit=200" : null, 30_000);
  const locations = usePageAPI<StorageLocation>(tab === "repositories" ? "/api/v1/storage-locations?limit=200" : null, 30_000);
  return <WorkspaceTabs
    ariaLabel={t("备份")}
    items={[{ id: "plans", label: t("备份计划") }, { id: "repositories", label: t("备份空间") }, { id: "history", label: t("历史备份") }]}
    selectedKey={tab}
    onSelectionChange={selectTab}
  >
    {tab === "plans" ? <BackupPlanList canWrite={canWrite} /> : tab === "history" ? <RetainedBackups canDelete={canWrite} /> : <div className="grid gap-3">
      <StatePanel loading={hosts.loading || pools.loading || locations.loading} error={hosts.error || pools.error || locations.error} onRetry={() => { hosts.reload(); pools.reload(); locations.reload(); }} />
      <PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多宿主机" onLoad={hosts.loadMore} />
      <PageContinuation hasMore={Boolean(pools.data?.next_cursor)} loading={pools.loadingMore} label="加载更多 PVE 存储" onLoad={pools.loadMore} />
      <PageContinuation hasMore={Boolean(locations.data?.next_cursor)} loading={locations.loadingMore} label="加载更多 Native 存储" onLoad={locations.loadMore} />
      <RepositoryManagement principal={principal} hosts={hosts.data?.items ?? []} pools={pools.data?.items ?? []} locations={locations.data?.items ?? []} />
    </div>}
  </WorkspaceTabs>;
}

function BackupPlanList({ canWrite }: { canWrite: boolean }) {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const query = usePageAPI<BackupPlan>("/api/v1/backup-plans?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 30_000);
  const mutation = useMutation();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const items = query.data?.items ?? [];
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ plan: BackupPlan }>("/api/v1/backup-plans", { method: "POST", body: { name } });
    if (result) { setOpen(false); setName(""); query.reload(); }
  };
  return <PageCard><PageToolbar search={search} searchLabel="搜索备份计划" onSearch={setSearch} onRefresh={query.reload} onAction={canWrite ? () => setOpen(true) : undefined} actionLabel={canWrite ? "创建备份计划" : undefined} /><StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无备份计划" : undefined} onRetry={query.reload} />{items.length ? <DataTable label="备份计划"><Table.Header><Table.Column isRowHeader>{t("备份计划")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("更新时间")}</Table.Column></Table.Header><Table.Body>{items.map((plan) => <Table.Row key={plan.id} href={adminPath("/backup-plans/" + encodeURIComponent(plan.id))}><Table.Cell><span className="font-medium">{plan.name}</span></Table.Cell><Table.Cell><Status value={plan.lifecycle} /></Table.Cell><Table.Cell>{formatDate(plan.updated_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} /><ActionDialog open={open} title="创建备份计划" error={mutation.error} pending={mutation.pending} confirmDisabled={!name.trim()} confirmLabel="创建计划" onClose={() => { setOpen(false); setName(""); mutation.setError(null); }} onSubmit={create}><Field label="名称" value={name} required onChange={setName} /></ActionDialog></PageCard>;
}

function BackupPlanDetail({ planID, canWrite }: { planID: string; canWrite: boolean }) {
  const { t } = useI18n();
  const [tab, selectTab] = useWorkspaceTab("virtoka.backup-plan.tab", tabs, "configuration");
  const planPath = "/api/v1/backup-plans/" + encodeURIComponent(planID);
  const plan = useAPI<BackupPlan>(planPath);

  return (
    <div className="grid min-w-0 gap-3">
      <PageCard>
        <SectionHeader title={plan.data?.name ?? "备份计划"} action={plan.data ? <Status value={plan.data.lifecycle} /> : undefined} />
        <StatePanel loading={plan.loading} error={plan.error} onRetry={plan.reload} />
        {plan.data ? <div className="px-4 pb-4 text-xs text-muted">{t("更新于 {date}", { date: formatDate(plan.data.updated_at) })}</div> : null}
      </PageCard>
      <WorkspaceTabs ariaLabel={t("备份计划")} items={[{ id: "configuration", label: t("策略") }, { id: "revisions", label: t("已发布版本") }]} selectedKey={tab} onSelectionChange={selectTab}>
        {tab === "configuration"
          ? <BackupPlanConfiguration key={planID} planPath={planPath} canWrite={canWrite} />
          : <BackupPlanRevisions key={planID} planPath={planPath} canWrite={canWrite} />}
      </WorkspaceTabs>
    </div>
  );
}

function BackupPlanConfiguration({ planPath, canWrite }: { planPath: string; canWrite: boolean }) {
  const { t } = useI18n();
  const draft = useAPI<BackupPlanDraft>(planPath + "/draft");
  const mutation = useMutation();
  const [editing, setEditing] = useState<BackupPlanDraft | null>(null);
  const [publishRevision, setPublishRevision] = useState<number | null>(null);
  const [windowError, setWindowError] = useState(false);
  const current = draft.data;

  const openEditor = (current: BackupPlanDraft) => {
    setWindowError(false);
    setEditing(current);
  };
  const update = async (event: FormEvent) => {
    event.preventDefault();
    if (!editing || windowError) return;
    const result = await mutation.run<{ draft: BackupPlanDraft }>(planPath + "/draft", {
      method: "PATCH", body: { expected_revision: editing.revision, policy: editing.policy },
    });
    if (result) {
      draft.replaceData(result.draft);
      setEditing(null);
    }
  };
  const publish = async (event: FormEvent) => {
    event.preventDefault();
    if (publishRevision === null) return;
    if (await mutation.run<{ revision: BackupPlanRevision }>(planPath + "/publish", {
      method: "POST", body: { expected_revision: publishRevision },
    })) {
      setPublishRevision(null);
    }
  };

  return (
    <>
      <PageCard>
        <SectionHeader title="备份策略" action={canWrite && current ? <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" onPress={() => openEditor(current)}><Pencil className="size-4" />{t("编辑")}</Button>
          <Button size="sm" onPress={() => setPublishRevision(current.revision)}><Check className="size-4" />{t("发布")}</Button>
        </div> : undefined} />
        <StatePanel loading={draft.loading} error={draft.error} onRetry={draft.reload} />
        {current ? <PolicySummary policy={current.policy} /> : null}
      </PageCard>
      <ActionDialog open={editing !== null} title="编辑备份计划" error={mutation.error} pending={mutation.pending} confirmLabel="保存草稿" confirmDisabled={windowError} onClose={() => { setEditing(null); mutation.setError(null); }} onSubmit={update}>
        {editing ? <PolicyEditor value={editing.policy} onChange={(policy) => setEditing({ ...editing, policy })} onWindowError={setWindowError} /> : null}
      </ActionDialog>
      <ActionDialog open={publishRevision !== null} title="发布备份计划" description="发布后该版本不可修改。" error={mutation.error} pending={mutation.pending} confirmLabel="发布版本" onClose={() => { setPublishRevision(null); mutation.setError(null); }} onSubmit={publish} />
    </>
  );
}

function BackupPlanRevisions({ planPath, canWrite }: { planPath: string; canWrite: boolean }) {
  const { t } = useI18n();
  const revisions = usePageAPI<BackupPlanRevision>(planPath + "/revisions?limit=200");
  const mutation = useMutation();
  const [retiring, setRetiring] = useState<BackupPlanRevision | null>(null);
  const [reason, setReason] = useState("");
  const close = () => { setRetiring(null); setReason(""); mutation.setError(null); };

  const retire = async (event: FormEvent) => {
    event.preventDefault();
    if (!retiring) return;
    if (await mutation.run("/api/v1/backup-plan-revisions/" + encodeURIComponent(retiring.id) + "/retire", {
      method: "POST", body: { reason },
    })) {
      close();
      revisions.reload();
    }
  };

  return (
    <PageCard>
      <SectionHeader title="已发布版本" />
      <StatePanel loading={revisions.loading} error={revisions.error} empty={!revisions.loading && !revisions.data?.items.length ? "暂无已发布版本" : undefined} onRetry={revisions.reload} />
      {revisions.data?.items.length ? <DataTable label="备份计划版本">
        <Table.Header>
          <Table.Column isRowHeader>{t("版本")}</Table.Column>
          <Table.Column>{t("默认周期")}</Table.Column>
          <Table.Column>{t("保留")}</Table.Column>
          <Table.Column>{t("容量上限")}</Table.Column>
          <Table.Column>{t("状态")}</Table.Column>
          <Table.Column>{t("操作")}</Table.Column>
        </Table.Header>
        <Table.Body>{revisions.data.items.map((revision) => <Table.Row key={revision.id}>
          <Table.Cell>{t("版本 {number}", { number: revision.number })}</Table.Cell>
          <Table.Cell>{formatHours(revision.policy.schedule.default_interval_hours, t)}</Table.Cell>
          <Table.Cell>{t("最近 {count} 份", { count: revision.policy.retention.keep_last })}</Table.Cell>
          <Table.Cell>{formatBytes(revision.policy.retention.max_bytes)}</Table.Cell>
          <Table.Cell><Status value={revision.retired_at ? "retired" : "active"} /></Table.Cell>
          <Table.Cell>{canWrite && !revision.retired_at ? <Button size="sm" variant="ghost" onPress={() => setRetiring(revision)}><Archive className="size-4" />{t("停用")}</Button> : "-"}</Table.Cell>
        </Table.Row>)}</Table.Body>
      </DataTable> : null}
      <PageContinuation hasMore={Boolean(revisions.data?.next_cursor)} loading={revisions.loadingMore} onLoad={revisions.loadMore} />
      <ActionDialog open={retiring !== null} title="停用备份计划版本" description="已分配实例继续使用该版本。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="停用版本" onClose={close} onSubmit={retire}>
        <Field label="原因" value={reason} required onChange={setReason} />
      </ActionDialog>
    </PageCard>
  );
}

function PolicySummary({ policy }: { policy: BackupPolicy }) {
  const { t } = useI18n();
  const access = Object.entries(policy.access).filter(([, enabled]) => enabled).map(([key]) => t(backupAccessLabel(key)));
  return <div className="grid gap-5 px-4 pb-4"><section><h3 className="mb-2 text-sm font-semibold">{t("权限")}</h3><p className="text-sm leading-6 text-muted">{access.join(" · ")}</p></section><section><h3 className="mb-2 text-sm font-semibold">{t("计划")}</h3><DetailGrid><Detail label="默认周期">{formatHours(policy.schedule.default_interval_hours, t)}</Detail><Detail label="执行窗口">{formatWindow(policy.schedule.window_start_minute_utc, policy.schedule.window_duration_minutes, t)}</Detail><Detail label="完整备份周期">{formatHours(policy.schedule.forced_full_interval_hours, t)}</Detail><Detail label="健康检查">{formatHours(policy.schedule.health_check_interval_hours, t)}</Detail></DetailGrid></section><section><h3 className="mb-2 text-sm font-semibold">{t("保留")}</h3><DetailGrid><Detail label="备份上限">{policy.retention.max_objects}</Detail><Detail label="容量上限">{formatBytes(policy.retention.max_bytes)}</Detail><Detail label="最近保留">{policy.retention.keep_last}</Detail><Detail label="最长保留">{formatHours(policy.retention.max_age_hours, t)}</Detail></DetailGrid></section><section><h3 className="mb-2 text-sm font-semibold">{t("执行")}</h3><DetailGrid><Detail label="一致性">{t(policy.consistency ?? "crash_consistent")}</Detail><Detail label="单宿主机并发">{policy.execution.max_concurrent_per_host}</Detail><Detail label="磁盘上限">{rate(policy.execution.io_limit_bps)}</Detail><Detail label="网络上限">{rate(policy.execution.bandwidth_limit_bps)}</Detail></DetailGrid></section></div>;
}

function PolicyEditor({ value, onChange, onWindowError }: { value: BackupPolicy; onChange: (value: BackupPolicy) => void; onWindowError: (invalid: boolean) => void }) {
  const { t } = useI18n();
  const [windowDraft, setWindowDraft] = useState<string | null>(null);
  const windowStart = windowDraft ?? formatScheduleTime(value.schedule.window_start_minute_utc);
  const windowMinute = windowDraft === null ? value.schedule.window_start_minute_utc : parseScheduleTime(windowDraft);
  const setAccess = <K extends keyof BackupPolicy["access"]>(key: K, next: boolean) => onChange({ ...value, access: { ...value.access, [key]: next } });
  const setSchedule = <K extends keyof BackupPolicy["schedule"]>(key: K, next: number) => onChange({ ...value, schedule: { ...value.schedule, [key]: next } });
  const setRetention = <K extends keyof BackupPolicy["retention"]>(key: K, next: BackupPolicy["retention"][K]) => onChange({ ...value, retention: { ...value.retention, [key]: next } });
  const setExecution = <K extends keyof BackupPolicy["execution"]>(key: K, next: BackupPolicy["execution"][K]) => onChange({ ...value, execution: { ...value.execution, [key]: next } });
  const changeWindowStart = (next: string) => {
    setWindowDraft(next);
    const minute = parseScheduleTime(next);
    onWindowError(minute === null);
    if (minute !== null) setSchedule("window_start_minute_utc", minute);
  };
  return <div className="grid gap-6"><section><h3 className="mb-3 text-sm font-semibold">{t("权限")}</h3><div className="grid gap-2 sm:grid-cols-2">{(Object.keys(value.access) as Array<keyof BackupPolicy["access"]>).map((key) => <CheckField key={key} label={t(backupAccessLabel(key))} checked={value.access[key]} onChange={(next) => setAccess(key, next)} />)}</div></section><section className="grid gap-3"><h3 className="text-sm font-semibold">{t("计划")}</h3><div className="grid gap-3 sm:grid-cols-2"><Field label="默认周期（小时）" type="number" value={String(value.schedule.default_interval_hours)} onChange={(next) => setSchedule("default_interval_hours", Number(next))} /><Field label="最短备份周期（小时）" type="number" value={String(value.schedule.minimum_interval_hours)} onChange={(next) => setSchedule("minimum_interval_hours", Number(next))} /><Field label="最长备份周期（小时）" type="number" value={String(value.schedule.maximum_interval_hours)} onChange={(next) => setSchedule("maximum_interval_hours", Number(next))} /><Field label="窗口起始时间" type="time" value={windowStart} error={windowMinute === null ? "请输入有效的开始时间。" : undefined} required onChange={changeWindowStart} /><Field label="窗口长度（分钟）" type="number" value={String(value.schedule.window_duration_minutes)} onChange={(next) => setSchedule("window_duration_minutes", Number(next))} /><Field label="完整备份周期（小时）" type="number" value={String(value.schedule.forced_full_interval_hours)} onChange={(next) => setSchedule("forced_full_interval_hours", Number(next))} /><Field label="健康检查周期（小时）" type="number" value={String(value.schedule.health_check_interval_hours)} onChange={(next) => setSchedule("health_check_interval_hours", Number(next))} /></div></section><section className="grid gap-3"><h3 className="text-sm font-semibold">{t("保留")}</h3><div className="grid gap-3 sm:grid-cols-2"><Field label="备份上限" type="number" value={String(value.retention.max_objects)} onChange={(next) => setRetention("max_objects", Number(next))} /><Field label="容量上限 GiB" type="number" value={formatScaledInteger(value.retention.max_bytes, GiB)} onChange={(next) => { const bytes = scaleDecimal(next, GiB); if (bytes !== null) setRetention("max_bytes", bytes); }} /><Field label="最近保留" type="number" value={String(value.retention.keep_last)} onChange={(next) => setRetention("keep_last", Number(next))} /><Field label="最长保留（小时）" type="number" value={String(value.retention.max_age_hours)} onChange={(next) => setRetention("max_age_hours", Number(next))} /><Field label="每日保留" type="number" value={String(value.retention.keep_daily)} onChange={(next) => setRetention("keep_daily", Number(next))} /><Field label="每周保留" type="number" value={String(value.retention.keep_weekly)} onChange={(next) => setRetention("keep_weekly", Number(next))} /><Field label="每月保留" type="number" value={String(value.retention.keep_monthly)} onChange={(next) => setRetention("keep_monthly", Number(next))} /><Field label="每年保留" type="number" value={String(value.retention.keep_yearly)} onChange={(next) => setRetention("keep_yearly", Number(next))} /></div></section><section className="grid gap-3"><h3 className="text-sm font-semibold">{t("执行")}</h3><div className="grid gap-3 sm:grid-cols-2"><Field label="单宿主机并发" type="number" value={String(value.execution.max_concurrent_per_host)} onChange={(next) => setExecution("max_concurrent_per_host", Number(next))} /><Field label="磁盘上限 MiB/s" type="number" value={formatScaledInteger(value.execution.io_limit_bps, MiB)} onChange={(next) => { const bytes = scaleDecimal(next, MiB); if (bytes !== null) setExecution("io_limit_bps", bytes); }} /><Field label="网络上限 MiB/s" type="number" value={formatScaledInteger(value.execution.bandwidth_limit_bps, MiB)} onChange={(next) => { const bytes = scaleDecimal(next, MiB); if (bytes !== null) setExecution("bandwidth_limit_bps", bytes); }} /><SelectField aria-label="备份一致性" value={value.consistency ?? "crash_consistent"} onValueChange={(next) => onChange({ ...value, consistency: next as BackupPolicy["consistency"], consistency_failure: next === "crash_consistent" ? "fail" : value.consistency_failure ?? "fail" })}><SelectOption value="crash_consistent">{t("崩溃一致性")}</SelectOption><SelectOption value="guest_frozen">{t("Guest 冻结一致性")}</SelectOption></SelectField>{value.consistency === "guest_frozen" ? <SelectField aria-label="冻结失败" value={value.consistency_failure ?? "fail"} onValueChange={(next) => onChange({ ...value, consistency_failure: next as BackupPolicy["consistency_failure"] })}><SelectOption value="fail">{t("备份失败")}</SelectOption><SelectOption value="allow_crash_consistent">{t("降级为崩溃一致性")}</SelectOption></SelectField> : null}</div></section></div>;
}

function CheckField({ label, checked, onChange }: { label: string; checked: boolean; onChange: (value: boolean) => void }) {
  return <Checkbox isSelected={checked} onChange={onChange}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{label}</Checkbox.Content></Checkbox>;
}

function backupAccessLabel(key: string) { return ({ view: "查看备份", create: "创建备份", delete: "删除备份", schedule: "客户自助排程" } as Record<string, string>)[key] ?? key; }
function formatHours(hours: number, t: Translate) { return hours > 0 ? t("{hours} 小时", { hours }) : t("关闭"); }
function formatWindow(start: number, duration: number, t: Translate) { return t("{time} · {minutes} 分钟", { time: formatScheduleTime(start), minutes: duration }); }
function rate(bytes: string) { return bytes === "0" ? "不限" : `${formatScaledInteger(bytes, MiB)} MiB/s`; }
