import { Meter } from "@heroui/react/meter";
import { Surface } from "@heroui/react/surface";
import { KPIContent, KPIHeader, KPIIcon, KPIRoot, KPITitle } from "@heroui-pro/react/kpi";
import { ArrowDownLeft, ArrowRight, ArrowUpRight, Boxes, ChevronRight, FileClock, Server, TriangleAlert, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

import type { Operation, ServerSummary } from "../api/portal";
import type { RouteArea } from "../routes";
import { formatTrafficBytes, percentage } from "../api/quantity";
import type { DashboardSummary, HostSummary, Page } from "../api/types";
import { OperationRow } from "../components/operation-row";
import { HostStatus, hostProviderLabel } from "../components/resource-status";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { StatePanel, formatDate } from "../components/ui";
import { UserServerRow } from "../components/user-server-row";
import { useAPI, type QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";

type ServerCounts = Pick<DashboardSummary, "servers" | "running_servers" | "active_operations">;
type ManagementSummary = ServerCounts & Pick<DashboardSummary, "hosts" | "unhealthy_hosts" | "pending_hosts" | "maintenance_hosts" | "attention_operations">;
type CustomerSummary = ServerCounts & Pick<DashboardSummary, "current_usage_cycles" | "current_counted_bytes" | "current_included_bytes" | "current_ingress_bytes" | "current_egress_bytes">;

export function DashboardView() {
  return useRouteArea() === "admin" ? <ManagementDashboard /> : <CustomerDashboard />;
}

function ManagementDashboard() {
  const { t } = useI18n();
  const path = useAreaPath();
  const summary = useAPI<ManagementSummary>("/api/v1/dashboard", 15_000);
  const tasks = useAPI<Page<Operation["admin"]>>("/api/v1/operations?limit=8", 10_000);
  const data = summary.data;
  const attention = data?.attention_operations;
  return (
    <div className="grid min-w-0 gap-4">
      {attention ? (
        <a className="flex items-center gap-3 rounded-xl border border-warning/30 bg-warning/10 px-4 py-3 text-sm" href={path("/tasks?tab=attention")}>
          <TriangleAlert aria-hidden="true" className="size-5 shrink-0 text-warning" />
          <span className="flex-1 font-medium">{t("有 {count} 个问题待处理", { count: attention })}</span>
          <ArrowRight aria-hidden="true" className="size-4" />
        </a>
      ) : null}
      {summary.error ? <StatePanel error={summary.error} loading={false} onRetry={summary.reload} /> : null}
      <div className="dashboard-summary" aria-busy={summary.loading}>
        <SummaryLink icon={Boxes} label={t("全部实例")} value={data?.servers} href={path("/servers")}>
          {data ? t("{count} 运行中", { count: data.running_servers }) : null}
        </SummaryLink>
        <SummaryLink icon={Server} label={t("已接入宿主机")} value={data && data.hosts - data.pending_hosts} href={path("/hosts")}>
          {data?.unhealthy_hosts ? <span className="text-danger">{t("{count} 异常", { count: data.unhealthy_hosts })}</span> : null}
          {data?.maintenance_hosts ? t("{count} 维护中", { count: data.maintenance_hosts }) : null}
          {data?.pending_hosts ? t("{count} 待接入", { count: data.pending_hosts }) : null}
        </SummaryLink>
        <SummaryLink icon={FileClock} label={t("运行任务")} value={data?.active_operations} href={path("/tasks?tab=active")} />
      </div>
      <div className="grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(0,1.7fr)_minmax(360px,1fr)]">
        <HostList />
        <RecentTasks tasks={tasks} href={path("/tasks?tab=all")} />
      </div>
    </div>
  );
}

function CustomerDashboard() {
  const { t } = useI18n();
  const summary = useAPI<CustomerSummary>("/api/v1/dashboard", 15_000);
  const tasks = useAPI<Page<Operation["user"]>>("/api/v1/operations?limit=6", 10_000);
  const data = summary.data;
  return (
    <div className="grid min-w-0 gap-4">
      {summary.error ? <StatePanel error={summary.error} loading={false} onRetry={summary.reload} /> : null}
      <div className="dashboard-summary" aria-busy={summary.loading}>
        <SummaryLink icon={Boxes} label={t("全部实例")} value={data?.servers} href="/servers" />
        <SummaryLink icon={Server} label={t("运行实例")} value={data?.running_servers} href={"/servers?q=" + encodeURIComponent(t("running"))} />
        <SummaryLink icon={FileClock} label={t("运行任务")} value={data?.active_operations} href="/tasks" />
      </div>
      <div className="grid min-w-0 items-start gap-4 xl:grid-cols-[minmax(0,1.7fr)_minmax(360px,1fr)]">
        <ServerList />
        <div className="grid min-w-0 gap-4">
          {data ? <CycleUsage summary={data} /> : null}
          <RecentTasks tasks={tasks} href="/tasks" />
        </div>
      </div>
    </div>
  );
}

function SummaryLink({ icon: Icon, label, value, href, children }: {
  icon: LucideIcon;
  label: string;
  value?: number | null;
  href: string;
  children?: ReactNode;
}) {
  return (
    <a className="dashboard-summary-link" href={href}>
      <KPIRoot className="dashboard-kpi">
        <KPIHeader>
          <KPIIcon><Icon aria-hidden="true" /></KPIIcon>
          <KPITitle>{label}</KPITitle>
          <ChevronRight aria-hidden="true" className="ml-auto size-4 text-muted" />
        </KPIHeader>
        <KPIContent>
          <span className="text-3xl leading-none font-semibold tabular-nums">{value ?? "—"}</span>
          <span className="flex flex-wrap gap-x-3 text-xs text-muted empty:hidden">{children}</span>
        </KPIContent>
      </KPIRoot>
    </a>
  );
}

function OverviewSection({ title, href, action, children }: { title: string; href: string; action: string; children: ReactNode }) {
  return (
    <Surface className="dashboard-section min-w-0">
      <div className="flex items-center justify-between gap-3 px-4 py-4 sm:px-5">
        <h2 className="text-base font-semibold">{title}</h2>
        <a className="inline-flex items-center gap-1 text-sm font-medium text-accent hover:underline" href={href}>
          {action}<ArrowRight aria-hidden="true" className="size-4" />
        </a>
      </div>
      {children}
    </Surface>
  );
}

function OverviewList<T>({ query, empty, children }: {
  query: QueryState<Page<T>>;
  empty: string;
  children: (item: T) => ReactNode;
}) {
  const items = query.data?.items ?? [];
  return (
    <div className="@container divide-y divide-separator border-t border-separator">
      <StatePanel error={query.error} loading={query.loading && !query.data} onRetry={query.reload} />
      {items.map(children)}
      {!query.error && !query.loading && !items.length ? <p className="px-5 py-7 text-center text-sm text-muted">{empty}</p> : null}
    </div>
  );
}

function HostList() {
  const { t } = useI18n();
  const path = useAreaPath();
  const hosts = useAPI<Page<HostSummary>>("/api/v1/hosts?limit=8", 15_000);
  return (
    <OverviewSection title={t("nav.hosts")} href={path("/hosts")} action={t("全部宿主机")}>
      <OverviewList query={hosts} empty={t("暂无宿主机")}>
        {(host) => (
          <div key={host.id} className="flex min-w-0 items-center gap-2 px-4 py-3.5 sm:gap-4 sm:px-5">
            <a className="group flex min-w-0 flex-1 items-center gap-3" href={path("/hosts/" + host.id)}>
              <Server aria-hidden="true" className="hidden size-5 shrink-0 text-muted @lg:block" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-semibold group-hover:text-accent" title={host.name}>{host.name}</span>
                <span className="mt-1 block truncate text-xs text-muted">
                  {t(hostProviderLabel(host.provider_profile))} · {host.availability_zone_id === "availability_zone_default" ? t("默认可用区") : host.availability_zone_name}
                </span>
              </span>
              <span className="hidden w-40 text-xs text-muted @2xl:block">
                {t("最近在线")}
                <span className="mt-1 block text-foreground tabular-nums">{formatDate(host.last_heartbeat_at)}</span>
              </span>
              <HostStatus host={host} />
            </a>
            <a className="inline-flex min-h-9 shrink-0 items-center gap-1 rounded-lg px-2 text-sm text-accent hover:bg-default"
              href={path("/servers?host=" + host.id)} aria-label={t("查看 {name} 的实例", { name: host.name })}>
              {t("nav.servers")}<ChevronRight aria-hidden="true" className="size-4" />
            </a>
          </div>
        )}
      </OverviewList>
    </OverviewSection>
  );
}

function ServerList() {
  const { t } = useI18n();
  const servers = useAPI<Page<ServerSummary["user"]>>("/api/v1/servers?limit=6", 15_000);
  return (
    <OverviewSection title={t("我的实例")} href="/servers" action={t("查看全部")}>
      <OverviewList query={servers} empty={t("暂无实例")}>
        {(item) => <UserServerRow item={item} key={item.server.id} />}
      </OverviewList>
    </OverviewSection>
  );
}

function RecentTasks({ tasks, href }: { tasks: QueryState<Page<Operation[RouteArea]>>; href: string }) {
  const { t } = useI18n();
  return (
    <OverviewSection title={t("最近任务")} href={href} action={t("全部任务")}>
      <OverviewList query={tasks} empty={t("暂无任务")}>
        {(task) => <OperationRow key={task.id} operation={task} />}
      </OverviewList>
    </OverviewSection>
  );
}

function CycleUsage({ summary }: { summary: CustomerSummary }) {
  const { t } = useI18n();
  const included = summary.current_included_bytes;
  const used = percentage(summary.current_counted_bytes, included);
  return (
    <OverviewSection title={t("当前用量")} href="/usage" action={t("用量明细")}>
      {summary.current_usage_cycles ? (
        <div className="grid gap-4 border-t border-separator px-5 py-4">
          <div>
            <p className="text-xs text-muted">{t("套餐计入量")}</p>
            <p className="mt-1 text-2xl font-semibold tabular-nums">
              {formatTrafficBytes(summary.current_counted_bytes)}
              {included !== "0" ? <span className="text-sm font-normal text-muted"> / {formatTrafficBytes(included)}</span> : null}
            </p>
          </div>
          {included !== "0" ? (
            <Meter aria-label={t("流量额度使用率")} value={Math.min(100, used)} valueLabel={used + "%"}>
              <Meter.Track><Meter.Fill /></Meter.Track>
            </Meter>
          ) : null}
          <dl className="grid grid-cols-2 gap-3 text-sm tabular-nums">
            <div><dt className="flex items-center gap-1 text-muted"><ArrowDownLeft aria-hidden="true" className="size-4" />{t("入站")}</dt><dd>{formatTrafficBytes(summary.current_ingress_bytes)}</dd></div>
            <div><dt className="flex items-center gap-1 text-muted"><ArrowUpRight aria-hidden="true" className="size-4" />{t("出站")}</dt><dd>{formatTrafficBytes(summary.current_egress_bytes)}</dd></div>
          </dl>
        </div>
      ) : <p className="border-t border-separator px-5 py-5 text-center text-sm text-muted">{t("暂无用量周期")}</p>}
    </OverviewSection>
  );
}
