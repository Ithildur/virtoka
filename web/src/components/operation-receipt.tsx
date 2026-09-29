import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { AlertTriangle, CheckCircle2, Clock3 } from "lucide-react";
import { useEffect, useRef } from "react";

import type { OperationStatus } from "../api/portal";
import { useAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { isTerminalOperation, operationError, operationPhase } from "../lib/operation-display";
import { useAreaPath } from "./route-area";
import { Status } from "./ui";

function receiptRefreshMilliseconds(operation: OperationStatus | null) {
  return isTerminalOperation(operation?.state) ? 0 : 3_000;
}

// OperationReceipt keeps the accepted task visible where it was submitted.
// One bounded poll follows only that task; table rows never create pollers.
export function OperationReceipt({
  operation,
  className = "m-4",
  onDismiss,
  onSettled,
}: {
  operation: OperationStatus;
  className?: string;
  onDismiss?: () => void;
  onSettled?: (operation: OperationStatus) => void;
}) {
  const { t } = useI18n();
  const path = useAreaPath();
  const notified = useRef("");
  const live = useAPI(isTerminalOperation(operation.state) ? null : "/api/v1/operations/" + encodeURIComponent(operation.id), receiptRefreshMilliseconds);
  const current = live.data ?? operation;
  const settled = isTerminalOperation(current.state) || current.state === "uncertain";
  useEffect(() => {
    const key = current.id + ":" + current.state;
    if (!onSettled || !settled || notified.current === key) return;
    notified.current = key;
    onSettled(current);
  }, [current, onSettled, settled]);
  const failed = current.state === "failed" || current.state === "cancelled";
  const done = current.state === "succeeded";
  const saved = done && current.phase === "configuration_saved";
  const uncertain = current.state === "uncertain";
  const phase = operationPhase(current.phase, t);
  return (
    <Alert className={className} status={failed ? "danger" : uncertain ? "warning" : done ? "success" : "accent"}>
      <Alert.Indicator>{failed || uncertain ? <AlertTriangle className="size-4" /> : done ? <CheckCircle2 className="size-4" /> : <Clock3 className="size-4" />}</Alert.Indicator>
      <Alert.Content className="min-w-0">
        <Alert.Title>{saved ? t("变更已保存") : done ? t("任务已完成") : uncertain ? t("任务需要处理") : failed ? t("任务失败") : t("任务已提交")}</Alert.Title>
        <Alert.Description>
          <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <a className="text-sm font-medium text-accent" href={path("/tasks/" + encodeURIComponent(current.id))}>{t("查看任务详情")}</a>
            <Status value={current.state} />
            {phase ? <span>{phase}</span> : null}
            {current.error_code ? <span className="basis-full text-danger-soft-foreground">{operationError(current.error_code, t)}</span> : null}
            {live.error ? <span className="basis-full text-warning">{t("任务状态暂时无法更新，将自动重试：{error}", { error: live.error })}</span> : null}
          </span>
        </Alert.Description>
      </Alert.Content>
      {onDismiss && settled ? <Button size="sm" variant="ghost" onPress={onDismiss}>{t("关闭")}</Button> : null}
    </Alert>
  );
}
