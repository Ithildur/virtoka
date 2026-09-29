import { RefreshCw } from "lucide-react";
import { lazy, Suspense, useCallback, useMemo, useState } from "react";

import { GiB, addIntegers, formatBitsPerSecond } from "../api/quantity";
import type { MetricSeries, MetricValues } from "../api/types";
import { useAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";
import type { ChartRow, MetricChartData } from "./metric-plots";
import { SelectField, SelectOption } from "./select-field";
import { Detail, DetailGrid, IconButton, SectionHeader, StatePanel, formatBytes } from "./ui";

const MetricPlots = lazy(() => import("./metric-plots"));

type MetricRange = "24h" | "7d" | "30d" | "1y";

const ranges: Record<MetricRange, { milliseconds: number; resolution: "hour" | "day"; maximum: number }> = {
  "24h": { milliseconds: 24 * 60 * 60 * 1000, resolution: "hour", maximum: 32 },
  "7d": { milliseconds: 7 * 24 * 60 * 60 * 1000, resolution: "hour", maximum: 176 },
  "30d": { milliseconds: 30 * 24 * 60 * 60 * 1000, resolution: "hour", maximum: 744 },
  "1y": { milliseconds: 366 * 24 * 60 * 60 * 1000, resolution: "day", maximum: 368 },
};

export function MetricCharts({ endpoint, title = "资源指标" }: { endpoint: string; title?: string }) {
  const { t } = useI18n();
  const [range, setRange] = useState<MetricRange>("24h");
  const selected = ranges[range];
  const path = useCallback(() => {
    const to = new Date();
    const from = new Date(to.valueOf() - selected.milliseconds);
    const query = new URLSearchParams({
      from: from.toISOString(),
      to: to.toISOString(),
      resolution: selected.resolution,
      max_points: String(selected.maximum),
    });
    return endpoint + "?" + query;
  }, [endpoint, selected]);
  const query = useAPI<MetricSeries>(endpoint + ":" + range, 60_000, path);
  const series = query.data;
  const latest = series?.points.at(-1)?.average;
  const chart = useMemo<MetricChartData | null>(() => {
    if (!series?.points.length) return null;
    const from = Date.parse(series.from);
    const to = Date.parse(series.to);
    const step = series.resolution === "day" ? 86_400_000 : 3_600_000;
    const data: ChartRow[] = [];
    const gaps: MetricChartData["gaps"] = [];
    const appendMissing = (from: number, to: number) => {
      if (from >= to) return;
      gaps.push({ from, to });
      for (let time = from; time < to; time += step) data.push({ time });
    };
    // Rollups are queried by bucket start. The partial bucket at the left edge is outside that query.
    let nextBucket = Math.ceil(from / step) * step;
    for (const point of series.points) {
      const time = Date.parse(point.observed_at);
      appendMissing(nextBucket, time);
      data.push({ time, cpu: point.average.cpu_basis_points / 100, memory: gibibytes(point.average.memory_used_bytes), disk: gibibytes(point.average.disk_used_bytes), rx: megabits(point.average.rx_bits_per_second), tx: megabits(point.average.tx_bits_per_second) });
      nextBucket = time + step;
    }
    appendMissing(nextBucket, Math.floor(to / step) * step);
    return { data, gaps, domain: [from, to] };
  }, [series]);
  const refresh = query.reload;

  return <>
    <SectionHeader
      title={title}
      action={<div className="flex items-center gap-2"><SelectField aria-label="指标范围" className="w-32" value={range} onValueChange={(value) => setRange(value as MetricRange)}><SelectOption value="24h">{t("24 小时")}</SelectOption><SelectOption value="7d">{t("7 天")}</SelectOption><SelectOption value="30d">{t("30 天")}</SelectOption><SelectOption value="1y">{t("1 年")}</SelectOption></SelectField><IconButton label={t("刷新指标")} size="sm" variant="secondary" onPress={refresh}><RefreshCw className="size-4" /></IconButton></div>}
    />
    <StatePanel loading={query.loading && !series} error={query.error} empty={!query.loading && !chart ? "所选时段暂无指标" : undefined} onRetry={refresh} />
    {latest ? <DetailGrid><Detail label="CPU">{latest.cpu_basis_points / 100 + "%"}</Detail><Detail label="内存">{formatBytes(latest.memory_used_bytes)}</Detail><Detail label="磁盘">{formatBytes(latest.disk_used_bytes)}</Detail><Detail label="网速">{formatBitsPerSecond(addIntegers(latest.rx_bits_per_second, latest.tx_bits_per_second))}</Detail></DetailGrid> : null}
    {chart ? (
      <Suspense fallback={<StatePanel loading error={null} />}>
        <MetricPlots chart={chart} />
      </Suspense>
    ) : null}
  </>;
}

function gibibytes(value: MetricValues["memory_used_bytes"]) {
  return Number(value) / Number(GiB);
}

function megabits(value: MetricValues["rx_bits_per_second"]) {
  return Number(value) / 1_000_000;
}
