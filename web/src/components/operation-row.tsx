import { ChevronRight } from "lucide-react";

import type { Operation } from "../api/portal";
import type { RouteArea } from "../routes";
import { useI18n } from "../i18n";
import { operationTarget } from "../lib/operation-display";
import { useAreaPath } from "./route-area";
import { Status, formatDate } from "./ui";

export function OperationRow({ operation }: { operation: Operation[RouteArea] }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const target = operationTarget(operation, t);
  return (
    <a className="group grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-4 px-4 py-3.5 sm:px-5 hover:bg-default focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-focus" href={path("/tasks/" + encodeURIComponent(operation.id))}>
      <span className="min-w-0">
        <span className="block truncate text-sm font-semibold">{t(operation.type)}</span>
        <span className="mt-1 block truncate text-xs text-muted">{target ? target + " · " : ""}{formatDate(operation.created_at)}</span>
      </span>
      <span className="flex max-w-36 flex-wrap items-center justify-end gap-1.5">
        <Status value={operation.state} />
        {operation.attention ? <Status label="待处理" value="pending" /> : null}
        <ChevronRight aria-hidden="true" className="hidden size-4 text-muted group-hover:text-foreground sm:block" />
      </span>
    </a>
  );
}
