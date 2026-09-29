import type { Operation } from "../api/portal";
import type { RouteArea } from "../routes";
import { ApiError, apiMessage } from "../api/client";
import { isHTTPErrorCode } from "../api/wire.generated";

import type { Translate } from "../i18n";

export function isTerminalOperation(state: Operation[RouteArea]["state"] | undefined) {
  return state === "succeeded" || state === "failed" || state === "cancelled";
}

export function operationTarget(operation: Operation[RouteArea], t: Translate) {
  if (!("resources" in operation)) return operation.server_id ? t("server") + " " + operation.server_id : "";
  const target = operation.resources.find((resource) => resource.kind === "server")
    ?? operation.resources.find((resource) => resource.kind === "host")
    ?? operation.resources[0];
  return target ? t(target.kind) + " " + target.id : "";
}

export function operationPhase(phase: string, t: Translate) {
  if (phase === "node_provider_accepted" || phase === "provider_accepted") return t("宿主机已受理");
  const label = t(phase);
  return label === phase ? "" : label;
}

export function operationError(code: string | undefined, t: Translate) {
  if (!code) return t("任务失败");
  if (isHTTPErrorCode(code)) return apiMessage(new ApiError(0, code, ""));
  const label = t(code);
  if (label !== code) return label;
  return t("任务失败");
}
