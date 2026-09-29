import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Label } from "@heroui/react/label";
import { ProgressBar } from "@heroui/react/progress-bar";
import { SearchField } from "@heroui/react/search-field";
import { Surface } from "@heroui/react/surface";
import { Table } from "@heroui/react/table";
import { ActionBar } from "@heroui-pro/react/action-bar";
import { ArrowDown, ArrowUp, Infinity as InfinityIcon, Play, Plus, Power, RefreshCw, RotateCw, X } from "lucide-react";
import { useDeferredValue, useState, type FormEvent } from "react";
import type { Selection } from "@heroui/react";

import type { Operation, ServerSummary } from "../api/portal";
import { requestRecentAuthentication } from "../api/client";
import { composeNoticePath } from "../api/maintenance";
import { formatBitsPerSecond, formatTrafficBytes, percentage } from "../api/quantity";
import type { AvailabilityZone, HostSummary, InstallImageOption, Principal } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { CreateServerDialog } from "../components/create-server-dialog";
import { Field } from "../components/fields";
import { MaintenanceMark, useMaintenanceNotices } from "../components/maintenance-notices";
import { OperationReceipt } from "../components/operation-receipt";
import { ServerPowerStatus } from "../components/resource-status";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { GuestTimezoneField, ReinstallDiskFields } from "../components/server-install-fields";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, IconButton, PageCard, PageContinuation, StatePanel, formatBytes, formatDate } from "../components/ui";
import { UserServerRow } from "../components/user-server-row";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { operationError } from "../lib/operation-display";
import { validGuestTimeZone } from "../lib/timezone";
import { navigate, serverPath } from "../routes";

export function ServersView({ principal }: { principal: Principal }) {
  const area = useRouteArea();
  return area === "user" ? <UserServersView /> : <ManagementServersView principal={principal} />;
}

function UserServersView() {
  const { t } = useI18n();
  const path = useAreaPath();
  const [params, updateQuery] = useRouteQuery(path("/servers"));
  const search = params.get("q") ?? "";
  const query = usePageAPI<ServerSummary["user"]>("/api/v1/servers?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 15_000);
  const items = query.data?.items ?? [];
  const maintenance = useMaintenanceNotices(items.map((item) => item.server.id));
  const setSearch = (value: string) => updateQuery({ q: value });

  return (
    <div className="grid min-w-0 gap-4">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
        <SearchField className="min-w-0 flex-1 sm:max-w-96" name="server-search" value={search} onChange={setSearch}>
          <Label className="sr-only">{t("搜索实例")}</Label>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input autoComplete="off" className="min-w-0" placeholder={t("搜索实例") + "…"} spellCheck={false} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        <IconButton label={t("刷新")} isPending={query.loading} variant="secondary" onPress={query.reload}>
          <RefreshCw aria-hidden="true" className="size-4" />
        </IconButton>
      </div>

      <Surface className="user-surface min-w-0 overflow-hidden rounded-2xl">
        <StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && !query.error && items.length === 0 ? (search ? "没有匹配的实例" : "暂无实例") : undefined} onRetry={query.reload} />
        {items.length ? (
          <div className="@container divide-y divide-separator">
            {items.map((item) => <UserServerRow item={item} key={item.server.id} notices={maintenance.data?.servers[item.server.id]} />)}
          </div>
        ) : null}
      </Surface>
      <StatePanel loading={false} error={maintenance.error} onRetry={maintenance.reload} />
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    </div>
  );
}

function ManagementServersView({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const [params, updateQuery] = useRouteQuery(path("/servers"));
  const search = params.get("q") ?? "";
  const hostFilter = params.get("host") ?? "";
  const groupFilter = params.get("group") ?? "";
  const filters = JSON.stringify([search, hostFilter, groupFilter]);
  const listQuery = listSearchParams(useDeferredValue(search.trim()), t);
  listQuery.set("limit", "200");
  if (hostFilter) listQuery.set("host_id", hostFilter);
  if (groupFilter) listQuery.set("availability_zone_id", groupFilter);
  const query = usePageAPI<ServerSummary["admin"]>("/api/v1/servers?" + listQuery.toString(), 15000);
  const hostParams = new URLSearchParams({ limit: "200" });
  if (groupFilter) hostParams.set("availability_zone_id", groupFilter);
  const hosts = usePageAPI<HostSummary>("/api/v1/hosts?" + hostParams);
  const groups = usePageAPI<AvailabilityZone>("/api/v1/availability-zones?limit=200");
  const [open, setOpen] = useState(false);
  const [submitted, setSubmitted] = useState<Operation["admin"] | null>(null);
  const [selection, setSelection] = useState({ filters, ids: new Set<string>() });
  const selected = selection.filters === filters ? selection.ids : new Set<string>();
  if (selection.filters !== filters) setSelection({ filters, ids: selected });
  const setSelected = (ids: Set<string>) => setSelection({ filters, ids });
  const [batch, setBatch] = useState<{ action: ServerBatchAction; targets: ServerSummary["admin"]["server"][] } | null>(null);
  const canProvision = principal.role === "administrator" || principal.role === "operator";
  const items = query.data?.items ?? [];
  const maintenance = useMaintenanceNotices(items.map((item) => item.server.id));

  const setSearch = (value: string) => updateQuery({ q: value });
  const setHostFilter = (value: string) => updateQuery({ host: value });
  const setGroupFilter = (value: string) => updateQuery({ group: value, host: "" });
  const reloadPlacementOptions = () => {
    hosts.reload();
    groups.reload();
  };
  const refresh = () => {
    query.reload();
    reloadPlacementOptions();
  };
  const openCreate = () => {
    groups.reload();
    setOpen(true);
  };
  const selectedTargets = items.filter((item) => !item.installation_pending && selected.has(item.server.id)).map((item) => item.server);
  const openBatch = (action: ServerBatchAction) => setBatch({ action, targets: selectedTargets });
  const changeSelection = (keys: Selection) => {
    const next = keys === "all"
      ? items.filter((item) => !item.installation_pending).slice(0, 50).map((item) => item.server.id)
      : [...keys].map(String).slice(0, 50);
    setSelected(new Set(next));
  };
  const disabledSelection = items.filter((item) => item.installation_pending || selected.size >= 50 && !selected.has(item.server.id)).map((item) => item.server.id);
  return (
    <PageCard className="server-list">
      <div className="server-list-toolbar">
        <SearchField aria-label={t("搜索实例")} className="server-list-search" name="search" value={search} onChange={setSearch}>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input autoComplete="off" placeholder={t("搜索实例") + "…"} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        <IconButton label={t("刷新")} isPending={query.loading || hosts.loading || groups.loading} variant="secondary" onPress={refresh}><RefreshCw className="size-4" /></IconButton>
        <div className="server-list-filters">
          <SelectField aria-label="可用区筛选" placeholder="全部可用区" value={groupFilter} onValueChange={setGroupFilter}>
            <SelectOption value="">{t("全部可用区")}</SelectOption>
            {(groups.data?.items ?? []).map((group) => <SelectOption key={group.id} value={group.id}>{group.default ? t("默认可用区") : group.name}</SelectOption>)}
          </SelectField>
          <SelectField aria-label="宿主机筛选" placeholder="全部宿主机" value={hostFilter} onValueChange={setHostFilter}>
            <SelectOption value="">{t("全部宿主机")}</SelectOption>
            {(hosts.data?.items ?? []).map((item) => <SelectOption key={item.id} value={String(item.id)}>{item.name}</SelectOption>)}
          </SelectField>
        </div>
        {search || hostFilter || groupFilter ? (
          <Button size="sm" variant="ghost" onPress={() => updateQuery({ q: "", host: "", group: "" })}>
            <X aria-hidden="true" className="size-4" />{t("清除筛选")}
          </Button>
        ) : null}
        {canProvision ? <Button className="server-create" onPress={openCreate}><Plus aria-hidden="true" className="size-4" />{t("创建实例")}</Button> : null}
      </div>
      <PageContinuation hasMore={Boolean(groups.data?.next_cursor)} loading={groups.loadingMore} label="加载更多可用区筛选" onLoad={groups.loadMore} />
      <PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多宿主机筛选" onLoad={hosts.loadMore} />
      <StatePanel loading={false} error={groups.error || hosts.error} onRetry={reloadPlacementOptions} />
      {canProvision ? <ActionBar aria-label={t("实例批量操作")} className="server-list-actions" isOpen={selectedTargets.length > 0}>
        <ActionBar.Prefix>
          <span className="whitespace-nowrap text-sm tabular-nums" role="status">{t("已选择 {count} 台实例", { count: selectedTargets.length })}</span>
          <IconButton label={t("清除选择")} size="sm" variant="ghost" onPress={() => setSelected(new Set())}><X className="size-4" /></IconButton>
        </ActionBar.Prefix>
        <ActionBar.Content>
          <Button size="sm" variant="ghost" onPress={() => navigate(composeNoticePath(selectedTargets.map((target) => target.id)))}>{t("发布通知")}</Button>
          <Button size="sm" variant="ghost" onPress={() => openBatch("start")}><Play className="size-4" />{t("批量启动")}</Button>
          <Button size="sm" variant="ghost" onPress={() => openBatch("shutdown")}><Power className="size-4" />{t("批量关机")}</Button>
          <Button size="sm" variant="danger-soft" onPress={() => openBatch("reinstall")}><RotateCw className="size-4" />{t("批量重装")}</Button>
        </ActionBar.Content>
      </ActionBar> : null}
      {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} /> : null}
      <StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && !query.error && items.length === 0 ? (search || hostFilter || groupFilter ? "没有匹配的实例" : "暂无实例") : undefined} onRetry={query.reload} />
      {items.length > 0 ? <DataTable label="实例清单" minWidth="server-list-table min-w-[1568px]" selectedKeys={canProvision ? selected : undefined} disabledKeys={disabledSelection} onSelectionChange={canProvision ? changeSelection : undefined}>
        <Table.Header>
          {canProvision ? <Table.Column className="w-12"><Checkbox aria-label={t("选择当前列表")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}
          <Table.Column className="w-14 sm:w-16">ID</Table.Column>
          <Table.Column className="max-sm:w-32" isRowHeader>{t("名称")}</Table.Column>
          <Table.Column className="w-[88px]">{t("状态")}</Table.Column>
          <Table.Column className="w-40">{t("IP 地址")}</Table.Column>
          <Table.Column>{t("宿主机与可用区")}</Table.Column>
          <Table.Column className="w-16">vCPU</Table.Column>
          <Table.Column className="w-[88px]">{t("Mem")}</Table.Column>
          <Table.Column className="w-24">{t("磁盘")}</Table.Column>
          <Table.Column className="w-32">{t("带宽")}</Table.Column>
          <Table.Column className="w-36">{t("流量")}</Table.Column>
          <Table.Column className="w-28">{t("所有者")}</Table.Column>
          <Table.Column className="w-[184px]">{t("创建时间")}</Table.Column>
        </Table.Header>
        <Table.Body>
          {items.map((item) => <Table.Row key={item.server.id} id={item.server.id} href={path(serverPath(item.server.id))}>
            {canProvision ? <Table.Cell><Checkbox aria-label={t("选择 {name}", { name: item.server.name })} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
            <Table.Cell><span className="select-text break-all text-muted">{item.server.number ?? "—"}</span></Table.Cell>
            <Table.Cell>
              <span className="flex items-center gap-2"><span className="server-list-name">{item.server.name}</span><MaintenanceMark notices={maintenance.data?.servers[item.server.id]} /></span>
            </Table.Cell>
            <Table.Cell><div className="flex flex-wrap gap-1">
              <ServerPowerStatus server={item} />
            </div></Table.Cell>
            <Table.Cell><span className="server-list-address">{item.primary_ip || "—"}</span></Table.Cell>
            <Table.Cell>
              {item.host_id ? <a className="server-list-host" href={path("/hosts/" + item.host_id)}>{item.host_name || t("宿主机")}</a> : "—"}
              <span className="mt-1 block text-xs text-muted">{item.server.availability_zone_id === "availability_zone_default" ? t("默认可用区") : item.availability_zone_name || "—"}</span>
            </Table.Cell>
            <Table.Cell>{item.allocation?.vcpus ?? "—"}</Table.Cell>
            <Table.Cell>{item.allocation?.memory_bytes !== undefined ? formatBytes(item.allocation.memory_bytes) : "—"}</Table.Cell>
            <Table.Cell>{item.allocation?.disk_bytes !== undefined ? formatBytes(item.allocation.disk_bytes) : "—"}</Table.Cell>
            <Table.Cell><ServerBandwidthCell bandwidth={item.allocation?.bandwidth} /></Table.Cell>
            <Table.Cell><ServerTrafficCell traffic={item.traffic} /></Table.Cell>
            <Table.Cell><span className="server-list-owner">{item.owner_name || "—"}</span></Table.Cell>
            <Table.Cell><time className="whitespace-nowrap text-sm text-muted" dateTime={item.server.created_at}>{formatDate(item.server.created_at)}</time></Table.Cell>
          </Table.Row>)}
        </Table.Body>
      </DataTable> : null}
      <StatePanel loading={false} error={maintenance.error} onRetry={maintenance.reload} />
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
      {open ? <CreateServerDialog zones={groups} initialZone={groupFilter} onClose={() => setOpen(false)} onCreated={({ server, operation }) => { setOpen(false); if (operation) { setSubmitted(operation); query.reload(); } else navigate(path(serverPath(server.id))); }} /> : null}
      {batch ? <ServerBatchDialog {...batch} onClose={() => setBatch(null)} onSubmitted={(failed) => { setSelected(failed); query.reload(); }} /> : null}
    </PageCard>
  );
}

type ServerBatchAction = "start" | "shutdown" | "reinstall";
type ServerBatchResult = { server_id: string; operation?: Operation["admin"]; error_code?: string };

function ServerBatchDialog({ action, targets, onClose, onSubmitted }: {
  action: ServerBatchAction;
  targets: ServerSummary["admin"]["server"][];
  onClose: () => void;
  onSubmitted: (failed: Set<string>) => void;
}) {
  const { t } = useI18n();
  const path = useAreaPath();
  const mutation = useMutation();
  const [imageID, setImageID] = useState("");
  const [timezone, setTimezone] = useState("");
  const [password, setPassword] = useState("");
  const [formatAllDisks, setFormatAllDisks] = useState(false);
  const [results, setResults] = useState<ServerBatchResult[] | null>(null);
  const [itemKeys] = useState(() => targets.map(() => crypto.randomUUID()));
  const reinstall = action === "reinstall";
  const images = useAPI<{ items: InstallImageOption[] }>(reinstall ? "/api/v1/server-batches/reinstall-images?" + new URLSearchParams(targets.map((target) => ["server_id", target.id])) : null);
  const image = images.data?.items.find((item) => item.id === imageID);
  const ready = !reinstall || Boolean(image && (!image.timezone_supported || validGuestTimeZone(timezone)));
  const awaitingAuthentication = results?.some((result) => result.error_code === "recent_authentication_required") ?? false;
  const finished = Boolean(results) && !awaitingAuthentication;
  const label = action === "start" ? "启动所选实例" : action === "shutdown" ? "关闭所选实例" : "重装所选实例";
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready || finished || !targets.length) return;
    const items = targets.flatMap((target, index) => {
      const previous = results?.find((result) => result.server_id === target.id);
      if (previous && previous.error_code !== "recent_authentication_required") return [];
      return [{ server_id: target.id, idempotency_key: itemKeys[index],
        ...(image ? { image_id: image.id, timezone: image.timezone_supported ? timezone.trim() || undefined : undefined, format_all_disks: formatAllDisks, password: password || undefined } : {}),
      }];
    });
    const response = await mutation.run<{ items: ServerBatchResult[] }>("/api/v1/server-batches/" + action, {
      method: "POST",
      body: { items },
    });
    if (!response) return;
    const next = [...(results ?? []).filter((result) => result.error_code !== "recent_authentication_required"), ...response.items];
    setResults(next);
    onSubmitted(new Set(next.filter((result) => !result.operation).map((result) => result.server_id)));
    if (next.some((result) => result.error_code === "recent_authentication_required")) requestRecentAuthentication();
    else setPassword("");
  };
  const shutdown = action === "shutdown";
  const title = action === "start" ? "批量启动实例" : shutdown ? "批量关机" : "批量重装实例";
  return <ActionDialog open title={title} description={shutdown ? "正常关机超时 180 秒后将强制停止。" : undefined} error={mutation.error} pending={mutation.pending} destructive={(reinstall || shutdown) && !finished} confirmDisabled={!ready} confirmLabel={label} dismissOnly={finished} onClose={onClose} onSubmit={submit}>
    <div className="grid gap-2">
      <p className="text-sm font-medium">{t("{count} 台实例", { count: targets.length })}</p>
      <ul aria-label={t("操作对象")} className="max-h-40 min-w-0 divide-y divide-separator overflow-y-auto rounded-lg border border-separator">
        {targets.map((target) => {
          const result = results?.find((item) => item.server_id === target.id);
          return <li className="flex items-center justify-between gap-3 px-3 py-2 text-sm" key={target.id}>
            <span className="min-w-0 [overflow-wrap:anywhere]"><span className="mr-2 font-mono text-muted">{target.number ? `#${target.number}` : target.id}</span>{target.name}</span>
            {result?.operation ? <a className="shrink-0 text-accent hover:underline" href={path("/tasks/" + encodeURIComponent(result.operation.id))}>{t("查看任务")}</a> : result ? <span className="min-w-0 text-right text-danger [overflow-wrap:anywhere]">{operationError(result.error_code, t)}</span> : null}
          </li>;
        })}
      </ul>
    </div>
    {reinstall && !finished ? <>
      <StatePanel loading={images.loading} error={images.error} onRetry={images.reload} />
      {images.data ? <SelectField label="系统镜像" isRequired isDisabled={!images.data.items.length} placeholder={images.data.items.length ? "选择系统镜像" : "无共同可用镜像"} value={imageID} onValueChange={(id) => { setImageID(id); setTimezone(""); }}>
        {images.data.items.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}
      </SelectField> : null}
      {image?.timezone_supported ? <GuestTimezoneField value={timezone} onChange={setTimezone} /> : null}
      <Field label="初始密码" type="password" value={password} onChange={setPassword} placeholder="留空自动生成" autoComplete="new-password" />
      <ReinstallDiskFields formatAllDisks={formatAllDisks} onChange={setFormatAllDisks} />
    </> : null}
  </ActionDialog>;
}

function ServerBandwidthCell({ bandwidth }: { bandwidth: NonNullable<ServerSummary["admin"]["allocation"]>["bandwidth"] }) {
  const { t } = useI18n();
  if (!bandwidth) return "—";
  const ingress = bandwidth.ingress_bps === "0" ? t("不限速") : formatBitsPerSecond(bandwidth.ingress_bps);
  const egress = bandwidth.egress_bps === "0" ? t("不限速") : formatBitsPerSecond(bandwidth.egress_bps);
  const unlimited = <InfinityIcon role="img" aria-label={t("不限速")} className="size-4 shrink-0" />;
  const ingressValue = bandwidth.ingress_bps === "0" ? unlimited : ingress;
  const egressValue = bandwidth.egress_bps === "0" ? unlimited : egress;
  if (bandwidth.ingress_bps === bandwidth.egress_bps) return <span className="inline-flex items-center whitespace-nowrap" title={ingress}>{ingressValue}</span>;
  return <span className="flex flex-col gap-1 text-xs leading-4">
    <span className="grid grid-cols-[minmax(0,1fr)_1rem] items-center gap-1.5 whitespace-nowrap" title={t("入站") + " " + ingress}>
      <span className="min-w-0 truncate">{ingressValue}</span><ArrowDown role="img" aria-label={t("入站")} className="size-4 shrink-0 text-green-600 dark:text-green-400" />
    </span>
    <span className="grid grid-cols-[minmax(0,1fr)_1rem] items-center gap-1.5 whitespace-nowrap" title={t("出站") + " " + egress}>
      <span className="min-w-0 truncate">{egressValue}</span><ArrowUp role="img" aria-label={t("出站")} className="size-4 shrink-0 text-yellow-600 dark:text-yellow-400" />
    </span>
  </span>;
}

function ServerTrafficCell({ traffic }: { traffic: ServerSummary["admin"]["traffic"] }) {
  const { t } = useI18n();
  if (!traffic) return <span className="text-muted">—</span>;
  const days = Math.ceil((Date.parse(traffic.ends_at) - Date.now()) / 86_400_000);
  const reset = days > 0 ? t("{days}天后", { days }) : t("等待周期更新");
  if (traffic.included_bytes === "0") return <span className="text-xs">{t("不限流量")}</span>;
  const used = percentage(traffic.counted_bytes, traffic.included_bytes);
  const percent = used > 0 && used < 1 ? "<1%" : Math.floor(used) + "%";
  return <div className="server-list-traffic" title={formatTrafficBytes(traffic.counted_bytes) + " / " + formatTrafficBytes(traffic.included_bytes)}>
    <span className="flex justify-between gap-2 text-xs"><span className="text-muted">{reset}</span><span>{percent}</span></span>
    <ProgressBar aria-label={t("流量额度使用率")} value={Math.min(100, used)} valueLabel={percent} size="sm" color={used >= 100 ? "danger" : "accent"}>
      <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
    </ProgressBar>
  </div>;
}
