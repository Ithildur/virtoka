import type { HostKSMStatus } from "../api/types";
import { useVersionedDraft } from "../lib/versioned-draft";

export type KSMPolicyMode = "global" | "enabled" | "disabled";

export function useKSMPolicyForm(
  sourceKey: string,
  value: KSMPolicyMode | null,
  revision: number | null,
) {
  return useVersionedDraft(sourceKey, value, revision, Object.is);
}

export function ksmStatusIssue(status: HostKSMStatus | null | undefined, expectedEnabled: boolean): string | null {
  if (!status) return null;
  if (!status.supported) return "当前宿主机的内核不支持 KSM。";
  if (status.problem_code === "ksm_policy_apply_failed") return "KSM 设置未能应用到宿主机，请检查节点服务日志后重试。";
  if (status.problem_code) return "无法读取宿主机的 KSM 状态，请检查节点服务日志。";
  if (status.enabled !== expectedEnabled || (!expectedEnabled && status.running)) return "KSM 设置正在同步到节点。";
  return null;
}
