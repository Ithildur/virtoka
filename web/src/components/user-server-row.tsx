import { ChevronRight } from "lucide-react";

import type { ServerSummary } from "../api/portal";
import type { Notice } from "../api/maintenance";
import { formatBitsPerSecond } from "../api/quantity";

import { useI18n } from "../i18n";
import { serverPath } from "../routes";
import { MaintenanceMark } from "./maintenance-notices";
import { ServerPowerStatus } from "./resource-status";
import { useAreaPath } from "./route-area";
import { formatBytes } from "./ui";

export function UserServerRow({ item, notices }: { item: ServerSummary["user"]; notices?: Notice[] }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const metrics = item.stale ? undefined : item.metrics;
  const delegated = item.access?.find((access) => access.kind === "delegated" && access.group_id);
  return (
    <a aria-label={t("打开实例 {name}", { name: item.server.name })} className="group grid min-w-0 gap-4 px-4 sm:px-5 py-4 hover:bg-default focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-focus @3xl:grid-cols-[minmax(180px,1fr)_minmax(0,2fr)_auto] @3xl:items-center" href={path(serverPath(item.server.id))}>
      <span className="min-w-0">
        <span className="flex min-w-0 flex-wrap items-center gap-2"><span className="truncate text-sm font-semibold sm:text-base">{item.server.name}</span><ServerPowerStatus server={item} /><MaintenanceMark notices={notices} /></span>
        <span className="mt-1 block truncate text-xs text-muted">{item.primary_ip || t("暂无地址")}</span>
        {delegated ? <span className="mt-1 block truncate text-xs text-muted">{t("来自 {group} 的协作权限", { group: delegated.group_name || delegated.group_id || "-" })}</span> : null}
      </span>
      <span className="grid min-w-0 grid-cols-2 gap-x-4 gap-y-3 @xl:grid-cols-4">
        <UserServerMetric label="CPU" value={metrics ? metrics.cpu_basis_points / 100 + "%" : "—"} />
        <UserServerMetric label={t("内存")} value={metrics ? formatBytes(metrics.memory_used_bytes) : "—"} />
        <UserServerMetric label={t("磁盘")} value={metrics ? formatBytes(metrics.disk_used_bytes) : "—"} />
        <UserServerMetric label={t("实时网速")} value={metrics ? formatBitsPerSecond(metrics.rx_bits_per_second + metrics.tx_bits_per_second) : "—"} />
      </span>
      <ChevronRight aria-hidden="true" className="hidden size-4 text-muted group-hover:text-foreground @3xl:block" />
    </a>
  );
}

function UserServerMetric({ label, value }: { label: string; value: string }) {
  return <span className="min-w-0"><span className="block text-[11px] text-muted">{label}</span><span className="mt-1 block truncate text-sm font-medium tabular-nums">{value}</span></span>;
}
