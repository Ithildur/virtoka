import { LineChart } from "@heroui-pro/react/line-chart";
import { useMemo } from "react";
import { ReferenceArea } from "recharts";

import { decimalFormatter } from "../api/quantity";

import { useI18n } from "../i18n";
import { panelTimeZone } from "../lib/timezone";
import { localeTag } from "../locale";
import { formatDate } from "./ui";

type MetricKey = "cpu" | "memory" | "disk" | "rx" | "tx";
export type ChartRow = { time: number } | ({ time: number } & Record<MetricKey, number>);
type ChartLine = { key: MetricKey; name: string; color: string };
export type MetricChartData = { data: ChartRow[]; gaps: Array<{ from: number; to: number }>; domain: [number, number] };

export default function MetricPlots({ chart }: { chart: MetricChartData }) {
  const { t } = useI18n();
  return (
    <div className="grid gap-3 p-4 pt-0 xl:grid-cols-2">
      <MetricChart title="CPU" unit="%" chart={chart} lines={[{ key: "cpu", name: "CPU", color: "var(--accent)" }]} />
      <MetricChart title={t("内存")} unit="GiB" chart={chart} lines={[{ key: "memory", name: t("内存"), color: "var(--success)" }]} />
      <MetricChart title={t("磁盘")} unit="GiB" chart={chart} lines={[{ key: "disk", name: t("磁盘"), color: "var(--warning)" }]} />
      <MetricChart title={t("网络")} unit="Mbps" chart={chart} lines={[{ key: "rx", name: t("接收"), color: "var(--accent)" }, { key: "tx", name: t("发送"), color: "var(--danger)" }]} />
    </div>
  );
}

function MetricChart({ title, unit, chart: { data, gaps, domain }, lines }: { title: string; unit: string; chart: MetricChartData; lines: ChartLine[] }) {
  const { t } = useI18n();
  const locale = localeTag();
  const timeZone = panelTimeZone();
  const dates = useMemo(() => new Intl.DateTimeFormat(locale, {
    month: "short", day: "numeric", hour: "2-digit", timeZone,
  }), [locale, timeZone]);
  const tenths = decimalFormatter(1);
  const hundredths = decimalFormatter(2);
  function shortDate(value: number) {
    const date = new Date(value);
    return Number.isNaN(date.valueOf()) ? String(value) : dates.format(date);
  }
  function shortNumber(value: number) {
    return (value < 10 ? hundredths : tenths).format(value);
  }

  return <section className="min-w-0 rounded-xl border border-border bg-surface-secondary p-3">
    <div className="mb-2 flex flex-wrap items-center justify-between gap-3"><h3 className="text-xs font-semibold">{title}</h3><div className="flex flex-wrap items-center gap-3 text-xs text-muted">{lines.length > 1 ? lines.map((line) => <span key={line.key} className="inline-flex items-center gap-1.5"><span className="size-2 rounded-full" style={{ backgroundColor: line.color }} />{line.name}</span>) : null}{gaps.length ? <span className="inline-flex items-center gap-1.5"><span className="size-2 bg-muted/40" />{t("无采样")}</span> : null}<span>{unit}</span></div></div>
    <LineChart data={data} height={220} margin={{ top: 8, right: 8, bottom: 0, left: -18 }}>
      <LineChart.Grid stroke="var(--border)" strokeDasharray="3 3" vertical={false} />
      <LineChart.XAxis dataKey="time" type="number" domain={domain} scale="time" minTickGap={56} tick={{ fill: "var(--muted)", fontSize: 11 }} tickFormatter={(value) => shortDate(Number(value))} tickLine={false} axisLine={false} />
      <LineChart.YAxis domain={[0, "auto"]} tick={{ fill: "var(--muted)", fontSize: 11 }} tickFormatter={shortNumber} tickLine={false} axisLine={false} width={54} />
      {gaps.map((gap) => <ReferenceArea key={gap.from} x1={gap.from} x2={gap.to} fill="var(--muted)" fillOpacity={0.15} strokeOpacity={0} />)}
      <LineChart.Tooltip filterNull={false} content={({ active, label, payload }) => active && payload?.length ? <div className="rounded-lg border border-border bg-surface p-2 text-xs shadow-sm"><p className="text-muted">{formatDate(new Date(Number(label)).toISOString())}</p>{payload[0].value === undefined ? <p>{t("无采样")}</p> : payload.map((entry) => <p key={String(entry.dataKey)}>{entry.name}: {shortNumber(Number(entry.value))} {unit}</p>)}</div> : null} />
      {lines.map((line) => <LineChart.Line key={line.key} dataKey={line.key} name={line.name} stroke={line.color} strokeWidth={2} strokeLinecap="round" dot={false} isAnimationActive={false} type="monotone" />)}
    </LineChart>
  </section>;
}
