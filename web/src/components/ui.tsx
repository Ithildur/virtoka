import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import type { ButtonProps } from "@heroui/react/button";
import { Card } from "@heroui/react/card";
import { Chip } from "@heroui/react/chip";
import { Disclosure } from "@heroui/react/disclosure";
import { ScrollShadow } from "@heroui/react/scroll-shadow";
import { SearchField } from "@heroui/react/search-field";
import { Table } from "@heroui/react/table";
import { Tooltip } from "@heroui/react/tooltip";
import { EmptyState } from "@heroui-pro/react/empty-state";
import { AlertTriangle, CircleHelp, Inbox, MoveHorizontal, Plus, RefreshCw } from "lucide-react";
import type { Selection } from "@heroui/react";
import type { ReactNode } from "react";

import { formatByteQuantity } from "../api/quantity";
import { useI18n } from "../i18n";
import { localeTag } from "../locale";
import { panelTimeZone } from "../lib/timezone";

export function PageCard({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <Card className={"page-card min-w-0 gap-0 border border-separator bg-surface p-0 " + className}><Card.Content className="min-w-0 gap-0 p-0">{children}</Card.Content></Card>;
}

export function IconButton({ children, label, ...props }: Omit<ButtonProps, "aria-label" | "children" | "isIconOnly"> & { children: ReactNode; label: string }) {
  return (
    <Tooltip delay={350}>
      <Button {...props} aria-label={label} isIconOnly>{children}</Button>
      <Tooltip.Content placement="top">{label}</Tooltip.Content>
    </Tooltip>
  );
}

export function HelpTip({ label, description }: { label: string; description: string }) {
  const { t } = useI18n();
  return (
    <Tooltip delay={250}>
      <Button
        aria-label={t("{label}说明", { label: t(label) })}
        className="!size-6 !min-w-6 shrink-0 text-muted"
        isIconOnly
        size="sm"
        type="button"
        variant="ghost"
      >
        <CircleHelp aria-hidden="true" />
      </Button>
      <Tooltip.Content className="max-w-72 break-words text-foreground leading-5" placement="top" showArrow>
        <Tooltip.Arrow />
        <span>{t(description)}</span>
      </Tooltip.Content>
    </Tooltip>
  );
}

export function PageToolbar({
  className = "",
  search,
  searchLabel = "搜索",
  action,
  actionLabel,
  pending = false,
  refreshPending = pending,
  onSearch,
  onAction,
  onRefresh,
}: {
  className?: string;
  search?: string;
  searchLabel?: string;
  action?: ReactNode;
  actionLabel?: string;
  pending?: boolean;
  refreshPending?: boolean;
  onSearch?: (value: string) => void;
  onAction?: () => void;
  onRefresh?: () => void;
}) {
  const { t } = useI18n();
  const label = t(searchLabel);
  return (
    <div className={"flex min-w-0 flex-wrap items-center gap-2 border-b border-separator px-3 py-2.5 " + className}>
      {onSearch ? (
        <SearchField aria-label={label} className="min-w-[220px] flex-1 sm:max-w-sm" fullWidth name="search" value={search ?? ""} onChange={onSearch}>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input placeholder={`${label}…`} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
      ) : <div className="flex-1" />}
      {onRefresh ? (
        <IconButton label={t("刷新")} isPending={refreshPending} size="sm" variant="secondary" onPress={onRefresh}>
          <RefreshCw className="size-4" />
        </IconButton>
      ) : null}
      {action}
      {onAction && actionLabel ? (
        <Button isDisabled={pending} size="sm" onPress={onAction}><Plus className="size-4" />{t(actionLabel)}</Button>
      ) : null}
    </div>
  );
}

export function DataTable({
  children,
  label,
  minWidth = "min-w-[760px]",
  selectedKeys,
  disabledKeys,
  onSelectionChange,
}: {
  children: ReactNode;
  label: string;
  minWidth?: string;
  selectedKeys?: Selection;
  disabledKeys?: Iterable<string>;
  onSelectionChange?: (keys: Selection) => void;
}) {
  const { t } = useI18n();
  return (
    <div className="min-w-0">
      <div aria-hidden="true" className="flex items-center gap-1.5 border-t border-separator px-4 py-2 text-xs text-muted sm:hidden">
        <MoveHorizontal className="size-3.5" />
        <span>{t("左右滑动")}</span>
      </div>
      <Table className="management-table min-w-0" variant="secondary">
        <Table.ScrollContainer render={(props) => <ScrollShadow {...props} aria-label={t(label)} className="data-table-scroll" orientation="horizontal" role="region" size={48} style={{ ...props.style, containerType: "inline-size" }} tabIndex={0} />}>
          <Table.Content
            aria-label={t(label)}
            className={`${minWidth} tabular-nums`}
            disabledBehavior="selection"
            disabledKeys={disabledKeys}
            selectedKeys={selectedKeys}
            selectionMode={onSelectionChange ? "multiple" : "none"}
            onSelectionChange={onSelectionChange}
          >
            {children}
          </Table.Content>
        </Table.ScrollContainer>
      </Table>
    </div>
  );
}

export function PageContinuation({ hasMore, loading, label = "加载更多", onLoad }: { hasMore: boolean; loading: boolean; label?: string; onLoad: () => void }) {
  const { t } = useI18n();
  if (!hasMore) return null;
  return <div className="flex justify-center border-t border-separator p-3"><Button isPending={loading} size="sm" variant="secondary" onPress={onLoad}>{t(loading ? "正在加载更多" : label)}{loading ? "…" : null}</Button></div>;
}

export function StatePanel({ loading, error, empty, onRetry }: { loading: boolean; error: string | null; empty?: string; onRetry?: () => void }) {
  const { t } = useI18n();
  if (error) return <Alert className="m-3 w-auto" status="danger">
    <Alert.Indicator><AlertTriangle aria-hidden="true" className="size-4" /></Alert.Indicator>
    <Alert.Content className="h-auto min-w-0 wrap-anywhere"><Alert.Description>{error}</Alert.Description></Alert.Content>
    {onRetry ? <Button className="shrink-0" size="sm" variant="danger-soft" onPress={onRetry}>{t("重试")}</Button> : null}
  </Alert>;
  if (loading) return <div aria-live="polite" className="grid min-h-20 place-items-center text-sm text-muted" role="status">{t("正在加载")}…</div>;
  if (empty) {
    return (
      <EmptyState className="min-h-28 justify-center py-3" size="sm">
        <EmptyState.Header>
          <EmptyState.Media variant="icon"><Inbox /></EmptyState.Media>
          <EmptyState.Title>{t(empty)}</EmptyState.Title>
        </EmptyState.Header>
      </EmptyState>
    );
  }
  return null;
}

export function Status({ value, label, kind }: {
  value: string | number | null | undefined;
  label?: string;
  kind?: "power";
}) {
  const { t } = useI18n();
  const text = String(value ?? "-");
  const normalized = text.toLowerCase();
  let color: "success" | "danger" | "warning" | "default" | "accent" = "default";
  if (kind === "power" && normalized === "running" || ["active", "enabled", "enrolled", "succeeded", "complete", "delivered", "ready", "stable", "current", "正常"].includes(normalized)) color = "success";
  else if (["failed", "error", "conflict", "removed", "incomplete", "unavailable", "unreachable", "offline", "异常"].includes(normalized)) color = "danger";
  else if (["queued", "running", "pending", "delivering", "staging", "open", "draining", "maintenance", "uncertain", "stale", "experimental"].includes(normalized)) color = "warning";
  return <Chip color={color} size="sm" variant="soft"><Chip.Label>{t(label ?? text)}</Chip.Label></Chip>;
}

export function DetailGrid({ children }: { children: ReactNode }) {
  return (
    <dl className="grid min-w-0 grid-cols-2 gap-x-4 border-t border-separator px-4 [grid-auto-flow:dense] sm:grid-cols-3 sm:gap-x-6 xl:grid-cols-4">
      {children}
    </dl>
  );
}

export function Detail({ label, children, technical = false }: { label: string; children: ReactNode; technical?: boolean }) {
  const { t } = useI18n();
  const content = children === null || children === undefined || children === "" ? "-" : children;
  return (
    <div className={"min-w-0 border-b border-separator py-3 " + (technical ? "col-span-2 sm:col-span-1" : "")}>
      <dt className="text-xs text-muted">{t(label)}</dt>
      <dd className={"mt-1 min-w-0 break-words text-sm font-medium leading-5 " + (technical ? "font-mono text-xs" : "")}>{content}</dd>
    </div>
  );
}

export function JsonBlock({ value, label = "技术详情", compact = false }: { value: unknown; label?: string; compact?: boolean }) {
  const { t } = useI18n();
  return (
    <Disclosure className={compact ? "min-w-0" : "min-w-0 border-t border-separator"}>
      <Disclosure.Heading>
        <Button
          className={compact ? "h-8 min-w-0 justify-start gap-1 px-0 text-xs text-accent" : "h-11 w-full justify-between rounded-none px-4 text-muted"}
          size="sm"
          slot="trigger"
          variant="ghost"
        >
          <span>{t(label)}</span>
          <Disclosure.Indicator className="size-3.5 shrink-0" />
        </Button>
      </Disclosure.Heading>
      <Disclosure.Content>
        <Disclosure.Body className={compact ? "pt-2" : "px-4 pb-4"}>
          <pre className="max-h-[420px] overflow-auto whitespace-pre-wrap break-all rounded-lg border border-border bg-background p-3 text-xs leading-5">{JSON.stringify(value, null, 2)}</pre>
        </Disclosure.Body>
      </Disclosure.Content>
    </Disclosure>
  );
}

export function SectionHeader({ title, description, action, headingLevel = "h2" }: { title: string; description?: string; action?: ReactNode; headingLevel?: "h1" | "h2" }) {
  const { t } = useI18n();
  const Heading = headingLevel;
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-3 px-4 py-3">
      <div className="min-w-0"><Heading className="text-base font-semibold tracking-tight">{t(title)}</Heading>{description ? <p className="mt-1 text-xs text-muted">{t(description)}</p> : null}</div>
      {action}
    </div>
  );
}

let dateFormat: { locale: string; timeZone: string; formatter: Intl.DateTimeFormat } | undefined;

export function formatDate(value?: string | null) {
  if (!value || value === "0001-01-01T00:00:00Z") return "-";
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return value;
  const locale = localeTag();
  const timeZone = panelTimeZone();
  if (dateFormat?.locale !== locale || dateFormat.timeZone !== timeZone) {
    const formatter = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short", timeZone });
    dateFormat = { locale, timeZone, formatter };
  }
  return dateFormat.formatter.format(date);
}

export const formatBytes = formatByteQuantity;
