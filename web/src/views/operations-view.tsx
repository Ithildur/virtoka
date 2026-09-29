import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Label } from "@heroui/react/label";
import { SearchField } from "@heroui/react/search-field";
import { Surface } from "@heroui/react/surface";
import { Table } from "@heroui/react/table";
import { AlertTriangle, Ban, KeyRound, RefreshCw, RotateCcw } from "lucide-react";
import { useDeferredValue, useState, type FormEvent } from "react";

import type { Operation, OperationStep } from "../api/portal";
import type { Principal } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { OperationRow } from "../components/operation-row";
import { DeletionRecovery } from "../components/lifecycle-recovery";
import { VolumeRetention } from "../components/volume-retention";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { DataTable, Detail, DetailGrid, IconButton, JsonBlock, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, Status, formatDate } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { isTerminalOperation, operationError, operationPhase, operationTarget } from "../lib/operation-display";
import { navigate, type RouteArea } from "../routes";

type OperationAction = "cancel" | "retry" | "resolve-not-executed" | "keep-source" | "keep-destination";
const managementOperationTabs = ["all", "active", "attention", "completed"] as const;
type ManagementOperationTab = typeof managementOperationTabs[number];

export function OperationsView({ principal, selectedID }: { principal: Principal; selectedID?: string }) {
  const area = useRouteArea();
  if (area === "user") return selectedID ? <UserOperationDetail operationID={selectedID} /> : <UserOperationsList />;
  return selectedID ? <ManagementOperationDetail principal={principal} operationID={selectedID} /> : <ManagementOperationsList />;
}

function UserOperationsList() {
  const { t } = useI18n();
  const path = useAreaPath();
  const [params, updateQuery] = useRouteQuery(path("/tasks"));
  const search = params.get("q") ?? "";
  const term = useDeferredValue(search.trim());
  const query = usePageAPI<Operation["user"]>("/api/v1/operations?limit=200&" + listSearchParams(term, t), 10_000);
  const items = query.data?.items ?? [];
  const updateSearch = (value: string) => updateQuery({ q: value.trim() ? value : "" });

  return (
    <div className="grid min-w-0 gap-4">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
        <SearchField className="w-full sm:w-80" name="task-search" value={search} onChange={updateSearch}>
          <Label className="sr-only">{t("搜索任务")}</Label>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input autoComplete="off" className="min-w-0" placeholder={t("搜索任务") + "…"} spellCheck={false} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        <Button size="sm" variant="ghost" onPress={query.reload}><RefreshCw aria-hidden="true" className="size-4" />{t("刷新")}</Button>
      </div>

      <StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && !query.error && items.length === 0 ? "暂无任务" : undefined} onRetry={query.reload} />
      {items.length ? (
        <Surface className="user-surface min-w-0 overflow-hidden rounded-2xl">
          <div className="divide-y divide-separator">
            {items.map((operation) => <OperationRow key={operation.id} operation={operation} />)}
          </div>
        </Surface>
      ) : null}
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    </div>
  );
}

function ManagementOperationsList() {
  const { t } = useI18n();
  const path = useAreaPath();
  const [tab, selectTab] = useWorkspaceTab("virtoka.tasks.tab", managementOperationTabs, "all");
  const [search, setSearch] = useState("");
  const term = useDeferredValue(search.trim());
  const filter = tab === "attention" ? "&needs_attention=true" : tab === "all" ? "" : "&state_group=" + tab;
  const query = usePageAPI<Operation["admin"]>("/api/v1/operations?limit=200" + filter + "&" + listSearchParams(term, t), 10_000);
  const items = query.data?.items ?? [];

  return (
    <WorkspaceTabs
      ariaLabel={t("任务状态")}
      items={managementOperationTabs.map((id) => ({ id, label: t(operationTabLabel(id)) }))}
      selectedKey={tab}
      onSelectionChange={selectTab}
    >
      <PageCard>
        <PageToolbar search={search} searchLabel="搜索任务" onSearch={setSearch} onRefresh={query.reload} />
        <StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? operationTabEmpty(tab) : undefined} onRetry={query.reload} />
        {items.length ? (
          <DataTable label="任务列表" minWidth="min-w-[940px]">
            <Table.Header>
              <Table.Column isRowHeader>{t("任务")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("阶段")}</Table.Column><Table.Column>{t("资源")}</Table.Column><Table.Column>{t("发起人")}</Table.Column><Table.Column>{t("耗时")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column>
            </Table.Header>
            <Table.Body>
              {items.map((operation) => (
                <Table.Row key={operation.id} href={path("/tasks/" + encodeURIComponent(operation.id))}>
                  <Table.Cell><div className="font-medium">{t(operation.type)}</div></Table.Cell>
                  <Table.Cell><div className="flex flex-wrap items-center gap-2"><Status value={operation.state} />{operation.attention ? <Status label="待处理" value="pending" /> : null}</div></Table.Cell>
                  <Table.Cell>{operationPhase(operation.phase, t) || "—"}</Table.Cell>
                  <Table.Cell>{operationTarget(operation, t) || "—"}</Table.Cell>
                  <Table.Cell>{t(operation.actor.kind)}</Table.Cell>
                  <Table.Cell>{formatOperationDuration(operation, t)}</Table.Cell>
                  <Table.Cell>{formatDate(operation.created_at)}</Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </DataTable>
        ) : null}
        <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
      </PageCard>
    </WorkspaceTabs>
  );
}

function operationTabLabel(tab: ManagementOperationTab) {
  return ({ all: "全部", active: "进行中", attention: "待处理", completed: "已完成" } as const)[tab];
}

function operationTabEmpty(tab: ManagementOperationTab) {
  return ({ all: "暂无任务", active: "暂无进行中任务", attention: "暂无需处理任务", completed: "暂无已完成任务" } as const)[tab];
}

function formatOperationDuration(operation: Operation["admin"], t: ReturnType<typeof useI18n>["t"]) {
  if (!operation.started_at) return "-";
  const start = Date.parse(operation.started_at);
  const end = operation.finished_at ? Date.parse(operation.finished_at) : Date.now();
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return "-";
  const seconds = Math.floor((end - start) / 1000);
  if (seconds < 60) return t("{count} 秒", { count: seconds });
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return t("{count} 分钟", { count: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t("{count} 小时", { count: hours });
  return t("{count} 天", { count: Math.floor(hours / 24) });
}

const operationRefreshMilliseconds = 5_000;

function taskRefreshMilliseconds(operation: Operation[RouteArea] | null) {
  return isTerminalOperation(operation?.state) ? 0 : operationRefreshMilliseconds;
}

function useOperationSecret(operationPath: string, mutation: ReturnType<typeof useMutation>) {
  const [claimedSecret, setClaimedSecret] = useState("");
  const claimSecret = async (purpose: "initial_credential" | "rescue_credential") => {
    const result = await mutation.run<{ secret: string }>(operationPath + "/secret-claims", {
      method: "POST", body: { purpose },
    });
    if (result) setClaimedSecret(result.secret);
  };
  return { claimedSecret, claimSecret };
}

function OperationSecret({ secret, rescue }: { secret: string; rescue: boolean }) {
  const { t } = useI18n();
  return <div className="px-4"><Alert status="warning"><Alert.Indicator><KeyRound className="size-4" /></Alert.Indicator><Alert.Content><Alert.Title>{t(rescue ? "救援密码仅显示这一次" : "初始密码")}</Alert.Title><Alert.Description><code className="select-all break-all font-mono">{secret}</code>{!rescue ? <span className="mt-1 block text-xs text-muted">{t("仅显示初始密码。")}</span> : null}</Alert.Description></Alert.Content></Alert></div>;
}

function OperationContext({ current }: { current: Operation[RouteArea] }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const target = operationTarget(current, t);
  const serverID = "resources" in current ? current.resources.find((resource) => resource.kind === "server")?.id : current.server_id;
  return <>
    {target ? <Detail label="操作对象">{serverID ? <a className="break-all text-accent hover:underline" href={path("/servers/" + encodeURIComponent(serverID))}>{target}</a> : target}</Detail> : null}
    {current.retry_of ? <Detail label="前序任务"><a className="break-all text-accent hover:underline" href={path("/tasks/" + encodeURIComponent(current.retry_of))}>{current.retry_of}</a></Detail> : null}
  </>;
}

function UserOperationDetail({ operationID }: { operationID: string }) {
  const { t } = useI18n();
  const operationPath = "/api/v1/operations/" + encodeURIComponent(operationID);
  const operation = useAPI<Operation["user"]>(operationPath, taskRefreshMilliseconds);
  const current = operation.data;
  const steps = usePageAPI<OperationStep["user"]>(operationPath + "/steps?limit=500", current ? taskRefreshMilliseconds(current) : 0);
  const mutation = useMutation();
  const { claimedSecret, claimSecret } = useOperationSecret(operationPath, mutation);

  const phase = current ? operationPhase(current.phase, t) : "";
  const initialCredential = current?.secret_purpose === "initial_credential";
  const rescueCredential = current?.secret_purpose === "rescue_credential";
  return (
    <PageCard>
      <SectionHeader title={current?.type ?? "任务详情"} action={<div className="flex flex-wrap gap-2">
        <IconButton label={t("刷新任务")} size="sm" variant="secondary" onPress={() => { operation.reload(); steps.reload(); }}><RefreshCw className="size-4" /></IconButton>
        {initialCredential && current?.state === "succeeded" && !claimedSecret ? <Button size="sm" variant="secondary" onPress={() => claimSecret("initial_credential")}><KeyRound className="size-4" />{t("查看初始密码")}</Button> : null}
        {rescueCredential && current?.state === "succeeded" && !claimedSecret ? <Button size="sm" variant="secondary" onPress={() => claimSecret("rescue_credential")}><KeyRound className="size-4" />{t("领取救援密码")}</Button> : null}
      </div>} />
      <StatePanel loading={operation.loading} error={operation.error} onRetry={operation.reload} />
      {current ? (
        <>
          {mutation.error ? <div className="px-4"><Alert status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content className="min-w-0 [overflow-wrap:anywhere]"><Alert.Description>{mutation.error}</Alert.Description></Alert.Content></Alert></div> : null}
          {claimedSecret ? <OperationSecret secret={claimedSecret} rescue={rescueCredential} /> : null}
          {current.error_code ? <div className="px-4"><Alert status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content className="min-w-0 [overflow-wrap:anywhere]"><Alert.Title>{operationError(current.error_code, t)}</Alert.Title></Alert.Content></Alert></div> : null}
          <DetailGrid>
            <Detail label="状态"><div className="flex flex-wrap items-center gap-2"><Status value={current.state} />{current.attention ? <Status label="待处理" value="pending" /> : null}</div></Detail>
            {phase ? <Detail label="阶段">{phase}</Detail> : null}
            <OperationContext current={current} />
            {current.started_at ? <Detail label="开始">{formatDate(current.started_at)}</Detail> : null}
            {current.finished_at ? <Detail label="结束">{formatDate(current.finished_at)}</Detail> : null}
            <Detail label="创建时间">{formatDate(current.created_at)}</Detail>
          </DetailGrid>
        </>
      ) : null}
      {steps.error ? <StatePanel loading={false} error={steps.error} onRetry={steps.reload} /> : null}
      {(steps.data?.items.length ?? 0) > 0 ? <><SectionHeader title="执行步骤" /><div className="divide-y divide-separator border-t border-separator">{steps.data!.items.map((step) => <div className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 px-4 py-3" key={step.sequence}><span className="text-xs tabular-nums text-muted">{step.sequence}</span><span className="min-w-0"><span className="block truncate text-sm font-medium">{operationPhase(step.phase, t) || t("任务状态")}</span><span className="mt-1 block text-xs text-muted">{formatDate(step.created_at)}</span></span><Status value={step.state} /></div>)}</div></> : null}
      <PageContinuation hasMore={Boolean(steps.data?.next_cursor)} loading={steps.loadingMore} onLoad={steps.loadMore} />
    </PageCard>
  );
}

function ManagementOperationDetail({ principal, operationID }: { principal: Principal; operationID: string }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const operationPath = "/api/v1/operations/" + encodeURIComponent(operationID);
  const operation = useAPI<Operation["admin"]>(operationPath, taskRefreshMilliseconds);
  const current = operation.data;
  const steps = usePageAPI<OperationStep["admin"]>(operationPath + "/steps?limit=500", current ? taskRefreshMilliseconds(current) : 0);
  const mutation = useMutation();
  const [action, setAction] = useState<OperationAction | null>(null);
  const { claimedSecret, claimSecret } = useOperationSecret(operationPath, mutation);
  const canControl = principal.role === "administrator" || principal.role === "operator";

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!action) return;
    const migrationDecision = action === "keep-source" ? "keep_source" : action === "keep-destination" ? "keep_destination" : null;
    const response = await mutation.run<Operation["admin"] | { operation: Operation["admin"] }>(
      operationPath + "/" + (migrationDecision ? "resolve-migration" : action),
      { method: "POST", body: migrationDecision ? { decision: migrationDecision } : {} },
    );
    if (!response) return;
    const changed = "operation" in response ? response.operation : response;
    setAction(null);
    if (changed.id !== operationID) {
      navigate(path("/tasks/" + encodeURIComponent(changed.id)));
      return;
    }
    operation.replaceData(changed);
    steps.reload();
  };

  const phase = current ? operationPhase(current.phase, t) : "";

  const review = async () => {
    const reviewed = await mutation.run<Operation["admin"]>("/api/v1/operations/" + encodeURIComponent(operationID) + "/review", {
      method: "POST", body: {},
    });
    if (reviewed) operation.replaceData(reviewed);
  };
  const resolvableMigration = current?.type === "server.migrate" && typeof current.input === "object" && current.input !== null && "mode" in current.input && ["cold", "hybrid"].includes(String(current.input.mode));
  const rescueCredential = current?.type === "server.rescue.enter";
  const allowResolve = canControl && current?.state === "uncertain";
  const retainableVolume = current?.type === "server.volume.change" && typeof current.input === "object" && current.input !== null &&
    "change" in current.input && ["create_attach", "delete"].includes(String(current.input.change)) &&
    "storage" in current.input && typeof current.input.storage === "object" && current.input.storage !== null && "storage_location_id" in current.input.storage;
  return (
    <PageCard>
      <SectionHeader title="任务详情" action={<div className="flex flex-wrap gap-2">
        <IconButton label={t("刷新任务")} size="sm" variant="secondary" onPress={() => { operation.reload(); steps.reload(); }}><RefreshCw className="size-4" /></IconButton>
        {canControl && current?.attention === "operation_failed" ? <Button isDisabled={mutation.pending} size="sm" variant="secondary" onPress={() => void review()}>{t("标记已处理")}</Button> : null}
        {canControl && current?.cancellation_allowed && ["queued", "running"].includes(current.state) ? <Button size="sm" variant="secondary" onPress={() => setAction("cancel")}><Ban className="size-4" />{t("取消")}</Button> : null}
        {canControl && current?.retry_allowed && ["failed", "cancelled"].includes(current.state) ? <Button size="sm" onPress={() => setAction("retry")}><RotateCcw className="size-4" />{t("重试")}</Button> : null}
        {allowResolve && resolvableMigration ? <><Button size="sm" variant="danger-soft" onPress={() => setAction("keep-source")}>{t("保留源端")}</Button><Button size="sm" variant="danger-soft" onPress={() => setAction("keep-destination")}>{t("保留目标端")}</Button></> : null}
        {allowResolve && current.error_code === "node_operation_absent" ? <Button size="sm" variant="danger-soft" onPress={() => setAction("resolve-not-executed")}>{t("确认未执行")}</Button> : null}
        {allowResolve && ["server.destroy", "backup.delete"].includes(current.type) && current.error_code?.startsWith("deletion_") ? <DeletionRecovery key={operationID} operationID={operationID} onSubmitted={() => { operation.reload(); steps.reload(); }} /> : null}
        {allowResolve && retainableVolume ? <VolumeRetention key={operationID} operationID={operationID} onSubmitted={() => { operation.reload(); steps.reload(); }} /> : null}
        {rescueCredential && current?.state === "succeeded" && !claimedSecret ? <Button size="sm" variant="secondary" onPress={() => claimSecret("rescue_credential")}><KeyRound className="size-4" />{t("领取救援密码")}</Button> : null}
      </div>} />
      <StatePanel loading={operation.loading} error={operation.error} onRetry={operation.reload} />
      {current ? (
        <>
          {mutation.error && action === null ? <div className="px-4"><Alert status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content className="min-w-0 [overflow-wrap:anywhere]"><Alert.Description>{mutation.error}</Alert.Description></Alert.Content></Alert></div> : null}
          {claimedSecret ? <OperationSecret secret={claimedSecret} rescue={rescueCredential} /> : null}
          {current.error_code || current.error_message ? <div className="px-4"><Alert status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content className="min-w-0 [overflow-wrap:anywhere]"><Alert.Title>{operationError(current.error_code, t)}</Alert.Title></Alert.Content></Alert></div> : null}
          <DetailGrid>
            <Detail label="类型">{t(current.type)}</Detail><Detail label="状态"><div className="flex flex-wrap items-center gap-2"><Status value={current.state} />{current.attention ? <Status label="待处理" value="pending" /> : null}</div></Detail>
            {phase ? <Detail label="阶段">{phase}</Detail> : null}
            <OperationContext current={current} />
            {current.attention ? <Detail label="待处理事项">{operationError(current.type === "host.remove" ? current.error_code || current.attention : current.attention, t)}</Detail> : null}
            <Detail label="调度次数">{current.dispatch_count}</Detail>
            <Detail label="开始">{formatDate(current.started_at)}</Detail><Detail label="结束">{formatDate(current.finished_at)}</Detail>
            <Detail label="发起人">{t(current.actor.kind)}</Detail>
            <Detail label="绑定代次">{current.binding_generation || "-"}</Detail>
            <Detail label="创建时间">{formatDate(current.created_at)}</Detail>
          </DetailGrid>
          <JsonBlock value={{ resources: current.resources, input: current.input }} label="任务输入与资源" />
        </>
      ) : null}
      <SectionHeader title="执行步骤" />
      <StatePanel loading={steps.loading} error={steps.error} empty={!steps.loading && (steps.data?.items.length ?? 0) === 0 ? "暂无执行步骤" : undefined} onRetry={steps.reload} />
      {(steps.data?.items.length ?? 0) > 0 ? <DataTable label="执行步骤" minWidth="min-w-[720px]"><Table.Header><Table.Column isRowHeader>#</Table.Column><Table.Column>{t("阶段")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("详情")}</Table.Column><Table.Column>{t("时间")}</Table.Column></Table.Header><Table.Body>{steps.data!.items.map((step) => <Table.Row key={step.sequence}><Table.Cell>{step.sequence}</Table.Cell><Table.Cell>{operationPhase(step.phase, t) || "—"}</Table.Cell><Table.Cell><Status value={step.state} /></Table.Cell><Table.Cell>{current?.type === "host.remove" && typeof step.detail === "object" && step.detail !== null && "reason" in step.detail && typeof step.detail.reason === "string" ? operationError(step.detail.reason, t) : <JsonBlock compact label="查看详情" value={step.detail} />}</Table.Cell><Table.Cell>{formatDate(step.created_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
      <PageContinuation hasMore={Boolean(steps.data?.next_cursor)} loading={steps.loadingMore} onLoad={steps.loadMore} />
      <ActionDialog open={action !== null} title={actionTitle(action)} description={actionDescription(action)} error={mutation.error} pending={mutation.pending} destructive={["resolve-not-executed", "keep-source", "keep-destination"].includes(action ?? "")} compact={action === "keep-source" || action === "keep-destination"} confirmLabel={actionConfirmLabel(action)} onClose={() => { setAction(null); mutation.setError(null); }} onSubmit={submit} />
    </PageCard>
  );
}

function actionTitle(action: OperationAction | null) {
  if (action === "retry") return "重试任务";
  if (action === "cancel") return "取消任务";
  if (action === "keep-source") return "保留迁移源端";
  if (action === "keep-destination") return "保留迁移目标端";
  return "确认任务未执行";
}

function actionDescription(action: OperationAction | null) {
  if (action === "retry") return "创建新任务；保留原失败记录。";
  if (action === "keep-source") return "目标实例须关机。确认后删除目标副本。";
  if (action === "keep-destination") return "确认目标实例及网络可用后，删除源端副本。";
  if (action === "resolve-not-executed") return "确认宿主机未执行变更后再解除锁定。";
  return "宿主机已开始执行的操作可能无法中止。";
}

function actionConfirmLabel(action: OperationAction | null) {
  if (action === "retry") return "重试任务";
  if (action === "cancel") return "取消任务";
  if (action === "keep-source") return "保留源端";
  if (action === "keep-destination") return "保留目标端";
  return "确认未执行";
}
