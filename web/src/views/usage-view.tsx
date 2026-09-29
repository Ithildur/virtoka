import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { ProgressBar } from "@heroui/react/progress-bar";
import { SearchField } from "@heroui/react/search-field";
import { Surface } from "@heroui/react/surface";
import { Table } from "@heroui/react/table";
import { Label } from "@heroui/react/label";
import { AlertTriangle, ArrowLeft, ChevronRight, RefreshCw } from "lucide-react";
import { useDeferredValue, useEffect, useRef, useState } from "react";

import type { UsageCycle, UsageCycleDetail } from "../api/portal";
import { adminAPI, apiMessage } from "../api/client";
import { decimalFormatter, formatScaledInteger, formatTrafficBytes, percentage } from "../api/quantity";
import type { HostUsageSummary, Principal, UsageCycleEvidence, UsageEvidenceRecord } from "../api/types";
import { Field } from "../components/fields";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, Detail, DetailGrid, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, Status, formatDate } from "../components/ui";
import { useAPI, usePageAPI } from "../hooks/use-api";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { formatLocalDateTime, parseLocalTimestamp } from "../lib/timezone";

type CustomerCycle = UsageCycle["user"];
type CycleSummary = Pick<CustomerCycle, "id" | "started_at" | "ends_at" | "state" | "counted_bytes" | "included_bytes">;

export function UsageView({ selectedID }: { selectedID?: string }) {
  const area = useRouteArea();
  if (selectedID) return <UserUsageCycleView cycleID={selectedID} />;
  return area === "user" ? <UserUsageList /> : <ManagementUsageList />;
}

export function ServerUsage({ serverID, role, listHref }: { serverID: string; role: Principal["role"]; listHref: string }) {
  const area = useRouteArea();
  const cycleID = new URLSearchParams(window.location.search).get("cycle");
  if (area === "admin" && cycleID) {
    const showEvidence = role === "administrator" || role === "operator" || role === "support";
    return <ServerUsageCycleView key={cycleID} cycleID={cycleID} serverID={serverID} listHref={listHref} showEvidence={showEvidence} />;
  }
  return <ServerUsageCycles serverID={serverID} listHref={listHref} />;
}

function ServerUsageCycles({ serverID, listHref }: { serverID: string; listHref: string }) {
  const { t } = useI18n();
  const area = useRouteArea();
  const query = usePageAPI<CycleSummary>("/api/v1/usage/cycles?limit=50&server_id=" + encodeURIComponent(serverID), 30_000);
  const cycles = query.data?.items ?? [];
  return <>
    <SectionHeader title="用量周期" action={<Button size="sm" variant="ghost" onPress={query.reload}><RefreshCw aria-hidden="true" className="size-4" />{t("刷新")}</Button>} />
    <StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && !cycles.length ? "暂无用量周期" : undefined} onRetry={query.reload} />
    {cycles.length > 0 ? <Table className="management-table min-w-0" variant="secondary">
      <Table.ScrollContainer>
        <Table.Content aria-label={t("用量周期")} className="tabular-nums">
          <Table.Header>
            <Table.Column isRowHeader>{t("周期")}</Table.Column>
            <Table.Column>{t("计入量")}</Table.Column>
            <Table.Column>{t("结算状态")}</Table.Column>
          </Table.Header>
          <Table.Body>
            {cycles.map((cycle) => <Table.Row key={cycle.id} href={area === "admin" ? listHref + "&cycle=" + encodeURIComponent(cycle.id) : "/usage/cycles/" + encodeURIComponent(cycle.id)}>
              <Table.Cell><time dateTime={cycle.started_at} className="block whitespace-nowrap text-xs font-medium sm:text-sm">{formatDate(cycle.started_at)}</time><time dateTime={cycle.ends_at} className="block whitespace-nowrap text-xs text-muted">{formatDate(cycle.ends_at)}</time></Table.Cell>
              <Table.Cell className="whitespace-nowrap"><span className="block font-medium">{formatTrafficBytes(cycle.counted_bytes)}</span><span className="block text-xs text-muted">{cycle.included_bytes === "0" ? t("不限流量") : "/ " + formatTrafficBytes(cycle.included_bytes)}</span></Table.Cell>
              <Table.Cell><div className="flex items-center justify-between gap-1.5">
                <UsageCycleStatus state={cycle.state} />
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted" />
              </div></Table.Cell>
            </Table.Row>)}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table> : null}
    <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
  </>;
}

function UsageCycleStatus({ state }: { state: CustomerCycle["state"] }) {
  return <Status value={state} label={state === "ready" ? "待结算" : undefined} />;
}

function UserUsageList() {
  const { t } = useI18n();
  const path = useAreaPath();
  const [params, updateQuery] = useRouteQuery(path("/usage"));
  const search = params.get("q") ?? "";
  const query = usePageAPI<CustomerCycle>("/api/v1/usage/cycles?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 30_000);
  const items = query.data?.items ?? [];
  const unsettled = items.filter((cycle) => cycle.state !== "finalized");
  const finalized = items.filter((cycle) => cycle.state === "finalized");
  const updateSearch = (value: string) => updateQuery({ q: value.trim() ? value : "" });

  return (
    <div className="grid min-w-0 gap-4">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
        <SearchField className="w-full sm:w-80" name="usage-search" value={search} onChange={updateSearch}>
          <Label className="sr-only">{t("搜索实例")}</Label>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input autoComplete="off" className="min-w-0" placeholder={t("搜索实例") + "…"} spellCheck={false} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        <Button size="sm" variant="ghost" onPress={query.reload}><RefreshCw aria-hidden="true" className="size-4" />{t("刷新")}</Button>
      </div>

      <StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && !query.error && items.length === 0 ? "暂无用量周期" : undefined} onRetry={query.reload} />
      {unsettled.length ? <UsageGroup items={unsettled} title={t("未结算")} /> : null}
      {finalized.length ? <UsageGroup items={finalized} title={t("已结算")} /> : null}
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    </div>
  );
}

function UsageGroup({ title, items }: { title: string; items: CustomerCycle[] }) {
  return (
    <section className="grid min-w-0 gap-2.5">
      <h2 className="px-1 text-sm font-semibold tracking-tight">{title}</h2>
      <Surface className="user-surface min-w-0 overflow-hidden rounded-2xl">
        <div className="divide-y divide-separator">
          {items.map((cycle) => <UserUsageRow cycle={cycle} key={cycle.id} />)}
        </div>
      </Surface>
    </section>
  );
}

function UserUsageRow({ cycle }: { cycle: CustomerCycle }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const used = percentage(cycle.counted_bytes, cycle.included_bytes);
  const period = `${formatDate(cycle.started_at)} – ${formatDate(cycle.ends_at)}`;
  return (
    <a aria-label={t("查看 {server} 的用量，周期 {period}", { server: cycle.server_name, period })} className="group grid min-w-0 gap-4 px-5 py-4 hover:bg-default focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-focus lg:grid-cols-[minmax(180px,.8fr)_minmax(0,1.4fr)_auto] lg:items-center" href={path("/usage/cycles/" + encodeURIComponent(cycle.id))}>
      <span className="min-w-0"><span className="block truncate text-sm font-semibold">{cycle.server_name}</span><span className="mt-1 block text-xs text-muted">{period}</span></span>
      <span className="min-w-0">
        <span className="flex min-w-0 items-center justify-between gap-3 text-xs"><span className="truncate font-medium tabular-nums">{formatTrafficBytes(cycle.counted_bytes)} / {cycle.included_bytes === "0" ? t("不限流量") : formatTrafficBytes(cycle.included_bytes)}</span><span className="shrink-0 tabular-nums text-muted">{cycle.included_bytes === "0" ? "-" : decimalFormatter(1).format(used) + "%"}</span></span>
        {cycle.included_bytes !== "0" ? <ProgressBar aria-label={t("流量额度使用率")} className="mt-2" maxValue={100} value={Math.min(100, used)}><ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track></ProgressBar> : null}
        <span className="mt-2 block"><UsageCycleStatus state={cycle.state} /></span>
      </span>
      <ChevronRight aria-hidden="true" className="hidden size-4 text-muted group-hover:text-foreground lg:block" />
    </a>
  );
}

function usageCycleInterval(response: { cycle: CustomerCycle } | null) {
  return response?.cycle.state === "finalized" ? 0 : 30_000;
}

function UserUsageCycleView({ cycleID }: { cycleID: string }) {
  const { t } = useI18n();
  const query = useAPI<UsageCycleDetail["user"]>("/api/v1/usage/cycles/" + encodeURIComponent(cycleID), usageCycleInterval);
  const cycle = query.data?.cycle;
  const used = cycle ? percentage(cycle.counted_bytes, cycle.included_bytes) : 0;

  return (
    <div className="grid min-w-0 gap-4">
      <StatePanel loading={query.loading} error={query.error} onRetry={query.reload} />
      {cycle ? (
        <Surface className="user-surface min-w-0 rounded-2xl p-5 sm:p-6">
          <div className="flex min-w-0 flex-wrap items-start justify-between gap-4">
            <div className="min-w-0">
              <div className="flex min-w-0 flex-wrap items-center gap-2"><h2 className="truncate text-lg font-semibold tracking-tight">{cycle.server_name}</h2><UsageCycleStatus state={cycle.state} /></div>
              <p className="mt-1 text-xs text-muted">{formatDate(cycle.started_at)} - {formatDate(cycle.ends_at)}</p>
            </div>
          </div>

          <div className="mt-7 max-w-3xl">
            <div className="flex min-w-0 items-end justify-between gap-4">
              <div className="min-w-0"><p className="text-xs text-muted">{t("套餐计入量")}</p><p className="mt-1 truncate text-3xl font-semibold tracking-tight tabular-nums">{formatTrafficBytes(cycle.counted_bytes)}</p></div>
              <p className="shrink-0 text-sm tabular-nums text-muted">{cycle.included_bytes === "0" ? t("不限流量") : formatTrafficBytes(cycle.included_bytes)}</p>
            </div>
            {cycle.included_bytes !== "0" ? <ProgressBar aria-label={t("流量额度使用率")} className="mt-4" color={used > 100 ? "danger" : "accent"} maxValue={100} value={Math.min(100, used)}><ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track></ProgressBar> : null}
            {cycle.included_bytes !== "0" ? <p className="mt-2 text-xs tabular-nums text-muted">{t("已使用 {percent}%", { percent: decimalFormatter(1).format(used) })}</p> : null}
            <UsageEnforcement cycle={cycle} />
          </div>

          <dl className="mt-7 grid min-w-0 grid-cols-2 gap-px overflow-hidden rounded-xl bg-separator sm:grid-cols-4">
            <UserUsageMetric label={t("入站")} value={formatTrafficBytes(cycle.ingress_bytes)} />
            <UserUsageMetric label={t("出站")} value={formatTrafficBytes(cycle.egress_bytes)} />
            <UserUsageMetric label={t("超出额度")} value={formatTrafficBytes(cycle.overage_bytes)} />
            <UserUsageMetric label={t("计入方向")} value={t(cycle.direction)} />
          </dl>
        </Surface>
      ) : null}
    </div>
  );
}

function UserUsageMetric({ label, value }: { label: string; value: string }) {
  return <div className="min-w-0 bg-surface-secondary px-4 py-3"><dt className="text-[11px] text-muted">{label}</dt><dd className="mt-1 truncate text-sm font-semibold tabular-nums">{value}</dd></div>;
}

function ManagementUsageList() {
  const { t } = useI18n();
  const path = useAreaPath();
  const [search, setSearch] = useState("");
  const query = usePageAPI<HostUsageSummary>("/api/v1/usage/hosts?limit=200&" + listSearchParams(search, t), 30_000);
  const items = query.data?.items ?? [];
  return <PageCard><PageToolbar search={search} searchLabel="搜索宿主机用量" onSearch={setSearch} onRefresh={query.reload} /><StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无宿主机用量" : undefined} onRetry={query.reload} />{items.length ? <DataTable label="宿主机用量" minWidth="min-w-[820px]"><Table.Header><Table.Column isRowHeader>{t("宿主机")}</Table.Column><Table.Column>{t("实例 / 计量源")}</Table.Column><Table.Column>{t("30 天入站")}</Table.Column><Table.Column>{t("30 天出站")}</Table.Column><Table.Column>{t("完整性")}</Table.Column><Table.Column>{t("最近采集")}</Table.Column></Table.Header><Table.Body>{items.map((host) => <Table.Row key={host.host_id} href={path("/hosts/" + host.host_id)}><Table.Cell><div className="font-medium">{host.host_name}</div><div className="text-xs text-muted">{t(host.profile)}</div></Table.Cell><Table.Cell>{host.active_servers} / {host.active_sources}</Table.Cell><Table.Cell>{formatTrafficBytes(host.ingress_bytes)}</Table.Cell><Table.Cell>{formatTrafficBytes(host.egress_bytes)}</Table.Cell><Table.Cell><div className="flex items-center gap-2"><Status value={host.completeness} />{host.open_gaps ? <span className="text-xs text-warning">{t("{count} 个缺口", { count: host.open_gaps })}</span> : null}</div></Table.Cell><Table.Cell>{host.last_observed_at ? formatDate(host.last_observed_at) : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} /></PageCard>;
}

function ServerUsageCycleView({ cycleID, serverID, listHref, showEvidence }: { cycleID: string; serverID: string; listHref: string; showEvidence: boolean }) {
  const { t } = useI18n();
  const query = useAPI<UsageCycleDetail["admin"]>("/api/v1/usage/cycles/" + encodeURIComponent(cycleID), usageCycleInterval);
  const detail = query.data?.cycle.server_id === serverID ? query.data : null;
  const cycle = detail?.cycle;
  const usagePercent = cycle ? percentage(cycle.counted_bytes, cycle.included_bytes) : 0;
  const percentFormat = decimalFormatter(1);
  const header = useRef<HTMLDivElement>(null);
  useEffect(() => {
    header.current?.focus({ preventScroll: true });
    header.current?.scrollIntoView({ block: "nearest" });
  }, []);
  return <>
    <div aria-label={t("周期详情")} className="scroll-mt-24 focus:outline-none" ref={header} role="group" tabIndex={-1}><SectionHeader
      title="周期详情"
      description={cycle ? t("{start} 至 {end}", { start: formatDate(cycle.started_at), end: formatDate(cycle.ends_at) }) : undefined}
      action={<div className="flex flex-wrap items-center gap-3">
        <a className="inline-flex min-h-8 items-center gap-1.5 rounded-sm px-1 text-sm text-accent hover:underline focus-visible:outline-2 focus-visible:outline-focus" href={listHref}><ArrowLeft aria-hidden="true" className="size-4" />{t("返回周期列表")}</a>
      </div>}
    /></div>
    <StatePanel loading={query.loading && !query.data} error={query.error} empty={query.data && !cycle ? "当前实例没有此用量周期" : undefined} onRetry={query.reload} />
    {cycle ? <>
      <DetailGrid>
        <Detail label="结算状态"><UsageCycleStatus state={cycle.state} /></Detail>
        <Detail label="所有者">{cycle.owner_name}</Detail><Detail label="套餐">{cycle.plan_name} · r{cycle.plan_revision_number}</Detail>
        <Detail label="套餐计入量">{formatTrafficBytes(cycle.counted_bytes)}</Detail><Detail label="流量额度">{cycle.included_bytes === "0" ? t("不限流量") : formatTrafficBytes(cycle.included_bytes)}</Detail>
        <Detail label="超出额度">{formatTrafficBytes(cycle.overage_bytes)}</Detail><Detail label="计入方向">{t(cycle.direction)}</Detail>
        <Detail label="入站">{formatTrafficBytes(cycle.ingress_bytes)}</Detail><Detail label="出站">{formatTrafficBytes(cycle.egress_bytes)}</Detail>
      </DetailGrid>
      {cycle.included_bytes !== "0" ? <div className="max-w-3xl px-4 pt-3">
        <ProgressBar aria-label={t("流量额度使用率")} color={usagePercent > 100 ? "danger" : "accent"} maxValue={100} value={Math.min(100, usagePercent)}><ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track></ProgressBar>
        <p className="mt-2 text-sm text-muted">{t("已使用 {percent}%", { percent: percentFormat.format(usagePercent) })}{usagePercent > 100 ? <strong className="ml-2 font-semibold text-foreground">{t("已超出额度 {percent}%", { percent: percentFormat.format(usagePercent - 100) })}</strong> : null}</p>
      </div> : null}
      <UsageEnforcement cycle={cycle} admin />
    </> : null}
    {detail && detail.line_items.length > 0 ? <>
      <SectionHeader title="用量明细" />
      <Table className="management-table min-w-0" variant="secondary">
        <Table.ScrollContainer><Table.Content aria-label={t("用量明细")} className="tabular-nums">
          <Table.Header><Table.Column isRowHeader>{t("类型")}</Table.Column><Table.Column>{t("用量")}</Table.Column><Table.Column>{t("时间")}</Table.Column></Table.Header>
          <Table.Body>{detail.line_items.map((item) => <Table.Row key={item.id}>
            <Table.Cell>{t(item.kind)}</Table.Cell>
            <Table.Cell>{item.kind === "adjustment" ? formatSignedQuantity(item.quantity) : formatTrafficBytes(item.quantity.magnitude)}</Table.Cell>
            <Table.Cell><time dateTime={item.created_at} className="whitespace-nowrap text-xs sm:text-sm">{formatDate(item.created_at)}</time></Table.Cell>
          </Table.Row>)}</Table.Body>
        </Table.Content></Table.ScrollContainer>
      </Table>
    </> : null}
    {detail && detail.adjustments.length > 0 ? <><SectionHeader title="调整记录" /><DataTable label="调整记录" minWidth="min-w-[620px]"><Table.Header><Table.Column isRowHeader>{t("原因")}</Table.Column><Table.Column>{t("入站")}</Table.Column><Table.Column>{t("出站")}</Table.Column><Table.Column>{t("时间")}</Table.Column></Table.Header><Table.Body>{detail.adjustments.map((item) => <Table.Row key={item.id}><Table.Cell>{item.reason}</Table.Cell><Table.Cell>{formatSignedQuantity(item.ingress_bytes_delta)}</Table.Cell><Table.Cell>{formatSignedQuantity(item.egress_bytes_delta)}</Table.Cell><Table.Cell>{formatDate(item.created_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable></> : null}
    {cycle && showEvidence ? <UsageEvidencePanel cycle={cycle} /> : null}
  </>;
}

function UsageEnforcement({ cycle, admin }: { cycle: CustomerCycle; admin?: false } | { cycle: UsageCycle["admin"]; admin: true }) {
  const { t } = useI18n();
  if (cycle.state !== "open") return null;
  const reached = cycle.included_bytes !== "0" && BigInt(cycle.quota_counted_bytes) >= BigInt(cycle.included_bytes);
  if (!cycle.quota_enforced && !reached && cycle.overage_bytes === "0") return null;
  const observedAt = Date.parse(cycle.quota_observed_at ?? "");
  let label: string;
  if (cycle.enforcement === "none") label = t("超额不限制网络");
  else if (!Number.isFinite(observedAt) || Date.now() - observedAt > 5 * 60_000) label = t("网络限制待核对");
  else if (admin && cycle.quota_error_code === "quota_base_unavailable") label = t("网络限制缺少生效条件");
  else if (admin && cycle.quota_error_code === "quota_enforcement_failed") label = t("网络限制应用失败");
  else if (!cycle.quota_enforced) label = t("网络限制尚未生效");
  else if (cycle.enforcement === "rate_limit") label = t("因流量额度限制，已限速至 {rate} Mbps", { rate: formatScaledInteger(cycle.enforcement_rate_kbps, 1_000n) });
  else label = t("因流量额度限制，网络已断开");
  return <p className={`mt-2 text-sm font-medium text-foreground${admin ? " px-4" : ""}`}>{label}</p>;
}

function UsageEvidencePanel({ cycle }: { cycle: UsageCycle["admin"] }) {
  const { t } = useI18n();
  const [range, setRange] = useState(() => defaultEvidenceRange(cycle, "raw"));
  const [fromInput, setFromInput] = useState<string | null>(null);
  const [throughInput, setThroughInput] = useState<string | null>(null);
  const from = fromInput ?? formatLocalDateTime(new Date(range.from));
  const through = throughInput ?? formatLocalDateTime(new Date(range.through));
  const { resolution } = range;
  const [evidence, setEvidence] = useState<UsageCycleEvidence | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const evidenceController = useRef<AbortController | null>(null);

  const loadEvidence = async () => {
    evidenceController.current?.abort();
    evidenceController.current = null;
    const start = parseLocalTimestamp(from, range.from);
    const end = parseLocalTimestamp(through, range.through);
    const duration = start && end ? Date.parse(end) - Date.parse(start) : 0;
    const tooLong = resolution === "raw" && duration > dayMilliseconds;
    if (!start || !end || duration <= 0 || tooLong) {
      setLoading(false);
      setError(t(tooLong ? "原始记录范围不能超过 24 小时" : "时间范围无效"));
      return;
    }
    const controller = new AbortController();
    evidenceController.current = controller;
    setLoading(true);
    setError(null);
    try {
      const next = await adminAPI<UsageCycleEvidence>(usageEvidencePath(cycle.id, resolution, start, end), {
        signal: controller.signal,
      });
      if (!controller.signal.aborted) setEvidence(next);
    } catch (nextError) {
      if (!controller.signal.aborted) setError(apiMessage(nextError));
    } finally {
      if (evidenceController.current === controller) {
        evidenceController.current = null;
        setLoading(false);
      }
    }
  };

  useEffect(() => {
    void loadEvidence();
    return () => {
      evidenceController.current?.abort();
      evidenceController.current = null;
    };
    // The cycle detail is keyed by ID. Refreshes preserve the selected range.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cycle.id]);

  const changeResolution = (next: string) => {
    setRange(defaultEvidenceRange(cycle, next as "raw" | "day"));
    setFromInput(null);
    setThroughInput(null);
    setEvidence(null);
    setError(null);
  };

  const raw = evidence?.raw ?? [];
  const rollups = evidence?.rollups ?? [];
  const intervals = evidence?.intervals ?? [];
  const boundaries = evidence?.boundaries ?? [];
  const visibleRaw = raw.slice(-200).reverse();
  const visibleRollups = rollups.slice(-200).reverse();
  const visibleIntervals = intervals.slice(-200).reverse();
  const visibleBoundaries = boundaries.slice(-200).reverse();
  const total = evidence?.resolution === "raw" ? raw.length : rollups.length + intervals.length + boundaries.length;

  return <>
    <SectionHeader title="计量证据" />
    <div className="grid gap-4 px-4 pb-4">
      <div className="grid items-end gap-3 md:grid-cols-2 xl:grid-cols-[minmax(10rem,.65fr)_minmax(13rem,1fr)_minmax(13rem,1fr)_auto]">
        <SelectField isDisabled={loading} label="记录粒度" value={resolution} onValueChange={changeResolution}>
          <SelectOption value="raw">{t("原始记录")}</SelectOption>
          <SelectOption value="day">{t("按日压缩")}</SelectOption>
        </SelectField>
        <Field disabled={loading} label="起始时间" type="datetime-local" value={from} onChange={setFromInput} />
        <Field disabled={loading} label="结束时间" type="datetime-local" value={through} onChange={setThroughInput} />
        <Button isPending={loading} variant="secondary" onPress={() => void loadEvidence()}>{t("查询")}</Button>
      </div>
      {error ? <Alert status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content><Alert.Description>{error}</Alert.Description></Alert.Content></Alert> : null}
      <StatePanel loading={loading && !evidence} error={null} empty={!loading && evidence && total === 0 ? t("所选范围暂无计量证据") : undefined} />
      {evidence && total > 0 ? <div className="grid gap-2.5">
        <p className="text-xs tabular-nums text-muted">{t(total > 200 ? "显示最近 200 条，共 {count} 条" : "共 {count} 条", { count: total })}</p>
        {evidence.resolution === "raw" ? <RawEvidenceTable records={visibleRaw} /> : <div className="grid gap-4">
          {visibleIntervals.length ? <DataTable label="周期计量区间" minWidth="min-w-[780px]"><Table.Header><Table.Column isRowHeader>{t("时间范围")}</Table.Column><Table.Column>{t("宿主机")}</Table.Column><Table.Column>{t("网卡")}</Table.Column><Table.Column>{t("入站")}</Table.Column><Table.Column>{t("出站")}</Table.Column><Table.Column>{t("完整性")}</Table.Column></Table.Header><Table.Body>{visibleIntervals.map((item, index) => <Table.Row key={`${item.started_at}:${item.host_name}:${item.nic_index}:${index}`}><Table.Cell><span className="block">{formatDate(item.started_at)}</span><span className="block text-xs text-muted">{formatDate(item.ended_at)}</span></Table.Cell><Table.Cell>{item.host_name}</Table.Cell><Table.Cell>{t("网卡 {index}", { index: item.nic_index + 1 })}</Table.Cell><Table.Cell>{formatTrafficBytes(item.ingress_bytes)}</Table.Cell><Table.Cell>{formatTrafficBytes(item.egress_bytes)}</Table.Cell><Table.Cell><Status value={item.completeness} /></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
          {visibleRollups.length ? <DataTable label="来源日汇总" minWidth="min-w-[720px]"><Table.Header><Table.Column isRowHeader>{t("日期")}</Table.Column><Table.Column>{t("宿主机")}</Table.Column><Table.Column>{t("网卡")}</Table.Column><Table.Column>{t("入站")}</Table.Column><Table.Column>{t("出站")}</Table.Column><Table.Column>{t("完整性")}</Table.Column></Table.Header><Table.Body>{visibleRollups.map((item, index) => <Table.Row key={`${item.bucket_at}:${item.host_name}:${item.nic_index}:${index}`}><Table.Cell>{formatDate(item.bucket_at)}</Table.Cell><Table.Cell>{item.host_name}</Table.Cell><Table.Cell>{t("网卡 {index}", { index: item.nic_index + 1 })}</Table.Cell><Table.Cell>{formatTrafficBytes(item.ingress_bytes)}</Table.Cell><Table.Cell>{formatTrafficBytes(item.egress_bytes)}</Table.Cell><Table.Cell><Status value={item.completeness} /></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
          {visibleBoundaries.length ? <RawEvidenceTable label="精确边界" records={visibleBoundaries} /> : null}
        </div>}
      </div> : null}
    </div>
  </>;
}

function RawEvidenceTable({ records, label = "原始计量证据" }: { records: UsageEvidenceRecord[]; label?: string }) {
  const { t } = useI18n();
  return <DataTable label={label} minWidth="min-w-[860px]"><Table.Header><Table.Column isRowHeader>{t("时间")}</Table.Column><Table.Column>{t("宿主机")}</Table.Column><Table.Column>{t("网卡")}</Table.Column><Table.Column>{t("记录类型")}</Table.Column><Table.Column>{t("累计入站")}</Table.Column><Table.Column>{t("累计出站")}</Table.Column></Table.Header><Table.Body>{records.map((record, index) => <Table.Row key={`${record.observed_at}:${record.host_name}:${record.nic_index}:${index}`}><Table.Cell>{formatDate(record.observed_at)}</Table.Cell><Table.Cell>{record.host_name}</Table.Cell><Table.Cell>{t("网卡 {index}", { index: record.nic_index + 1 })}</Table.Cell><Table.Cell>{t(evidenceBoundaryLabel(record.boundary))}</Table.Cell><Table.Cell>{formatTrafficBytes(record.ingress_bytes)}</Table.Cell><Table.Cell>{formatTrafficBytes(record.egress_bytes)}</Table.Cell></Table.Row>)}</Table.Body></DataTable>;
}

const dayMilliseconds = 24 * 60 * 60 * 1000;

function defaultEvidenceRange(cycle: UsageCycle["admin"], resolution: "raw" | "day") {
  const through = Math.min(Date.parse(cycle.ends_at) + 2 * 60_000, Date.now());
  const oneDayAgo = through - dayMilliseconds;
  const from = resolution === "raw" && oneDayAgo > Date.parse(cycle.started_at)
    ? new Date(oneDayAgo).toISOString() : cycle.started_at;
  return { resolution, from, through: new Date(through).toISOString() };
}

function usageEvidencePath(cycleID: string, resolution: "raw" | "day", from: string, through: string) {
  const query = new URLSearchParams({ resolution, from, through });
  return `/api/v1/usage/cycles/${encodeURIComponent(cycleID)}/evidence?${query}`;
}

function evidenceBoundaryLabel(boundary?: UsageEvidenceRecord["boundary"]) {
  if (!boundary) return "常规采样";
  return ({ source_start: "来源开始", cycle: "周期边界", interface: "网卡变更", server_stop: "实例关机", migration: "实例迁移", host_restart: "宿主机重启", node_update: "Node 更新" } as const)[boundary];
}

function formatSignedQuantity(value: { negative: boolean; magnitude: string }) {
  if (value.magnitude === "0") return formatTrafficBytes(value.magnitude);
  return (value.negative ? "−" : "+") + formatTrafficBytes(value.magnitude);
}
