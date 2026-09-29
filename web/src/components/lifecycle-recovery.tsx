import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Label } from "@heroui/react/label";
import { TextArea } from "@heroui/react/textarea";
import { TextField } from "@heroui/react/textfield";
import { useState, type FormEvent } from "react";

import type { Operation } from "../api/portal";
import type { DecimalInteger } from "../api/types";
import { useAPI, useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { Detail, DetailGrid, StatePanel, Status, formatDate } from "./ui";

interface LifecycleObservation {
  exists: boolean;
  power: string;
  active: boolean;
  pending: boolean;
  lock?: string;
  revision?: string;
  tasks: Array<{ reference: string; type: string; active: boolean }>;
  remaining_volumes: string[];
}

function ExecutionEvidence({ observation }: { observation: LifecycleObservation }) {
  const { t } = useI18n();
  return <div className="min-w-0">
    <DetailGrid>
      <Detail label="实例状态"><Status value={observation.exists ? observation.power : "missing"} /></Detail>
      <Detail label="活动任务">{t(observation.active ? "仍在执行" : "未发现")}</Detail>
      <Detail label="待执行的重启">{t(observation.pending ? "存在" : "无")}</Detail>
      <Detail label="PVE 配置锁">{observation.lock || t("无")}</Detail>
    </DetailGrid>
    {observation.tasks.length > 0 ? <details className="mt-3 text-sm">
      <summary className="cursor-pointer">{t("后端任务记录")}</summary>
      <ul className="mt-2 max-h-40 space-y-2 overflow-y-auto">{observation.tasks.map((task) => <li key={task.reference}>
        <span className="text-muted">{t(task.active ? "仍在执行" : "已结束")}</span>
        <code className="block break-all text-xs">{task.reference}</code>
      </li>)}</ul>
    </details> : null}
    {observation.remaining_volumes.length > 0 ? <p className="mt-3 text-sm text-warning">{t("仍有 {count} 个磁盘待清理", { count: observation.remaining_volumes.length })}</p> : null}
  </div>;
}

export function PVEUnlockDialog({ serverID, serverName, onClose, onSubmitted }: {
  serverID: string; serverName: string; onClose: () => void; onSubmitted: (operation: Operation["admin"]) => void;
}) {
  const { t } = useI18n();
  const lock = useAPI<{ binding_generation: DecimalInteger; observation: LifecycleObservation }>("/api/v1/servers/" + encodeURIComponent(serverID) + "/pve-lock");
  const mutation = useMutation();
  const [reason, setReason] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const observation = lock.data?.observation;
  const allowed = Boolean(!lock.error && observation?.exists && observation.lock && observation.revision && !observation.active && !observation.pending);
  const refresh = () => { if (!mutation.pending) { setConfirmed(false); lock.reload(); } };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!confirmed || !allowed || lock.loading || mutation.pending || !lock.data || !reason.trim()) return;
    const response = await mutation.run<{ operation: Operation["admin"] }>("/api/v1/servers/" + encodeURIComponent(serverID) + "/unlock", {
      method: "POST", body: {
        binding_generation: lock.data.binding_generation, expected_revision: observation!.revision,
        expected_lock: observation!.lock, reason: reason.trim(),
      },
    });
    if (response) onSubmitted(response.operation);
  };
  return <ActionDialog open title="解除 PVE 配置锁" description="仅解除宿主机上的配置锁。" destructive
    confirmLabel="解除 PVE 锁" confirmDisabled={!confirmed || !allowed || lock.loading || !reason.trim()} pending={mutation.pending}
    error={mutation.error} onClose={onClose} onSubmit={submit}>
    <p className="break-words text-sm font-medium">{serverName}</p>
    <StatePanel loading={lock.loading} error={lock.error} onRetry={refresh} />
    {observation ? <>
      <ExecutionEvidence observation={observation} />
      {observation.active || observation.pending ? <p className="text-sm text-warning">{t("宿主机操作尚未结束，暂不能解锁。")}</p> : !observation.lock ? <p className="text-sm text-muted">{t("当前没有 PVE 配置锁。")}</p> : null}
    </> : null}
    <Button className="justify-self-start" size="sm" variant="secondary" isDisabled={mutation.pending || lock.loading} onPress={refresh}>{t("重新核验")}</Button>
    <TextField isRequired value={reason} onChange={setReason}>
      <Label>{t("处置原因")}</Label><TextArea rows={3} maxLength={1024} />
    </TextField>
    <Checkbox isRequired isSelected={confirmed} isDisabled={!allowed || lock.loading || mutation.pending} onChange={setConfirmed}>
      <Checkbox.Content className="flex items-start gap-2 text-sm">
        <Checkbox.Control className="mt-0.5 shrink-0"><Checkbox.Indicator /></Checkbox.Control>
        {t("确认相关任务已结束。")}
      </Checkbox.Content>
    </Checkbox>
  </ActionDialog>;
}

interface DeletionReview {
  evidence_digest: string;
  captured_at: string;
  outcome?: "succeeded" | "failed";
  observation: LifecycleObservation;
  object_id?: string;
  storage?: string;
  scope: "pve_current_storage" | "exact_backup_archive";
}

export function DeletionRecovery({ operationID, onSubmitted }: { operationID: string; onSubmitted: () => void }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant="danger-soft" onPress={() => setOpen(true)}>{t("查看删除探查结果")}</Button>
    {open ? <DeletionConfirmationDialog operationID={operationID} onClose={() => setOpen(false)} onSubmitted={() => { setOpen(false); onSubmitted(); }} /> : null}
  </>;
}

function DeletionConfirmationDialog({ operationID, onClose, onSubmitted }: { operationID: string; onClose: () => void; onSubmitted: () => void }) {
  const { t } = useI18n();
  const inspection = useAPI<{ operation: { phase: string }; deletion?: DeletionReview }>("/api/v1/operations/" + encodeURIComponent(operationID) + "/execution", 5000);
  const mutation = useMutation();
  const [reason, setReason] = useState("");
  const [confirmedDigest, setConfirmedDigest] = useState("");
  const review = inspection.data?.deletion;
  const allowed = Boolean(!inspection.error && review?.outcome && inspection.data?.operation.phase !== "deletion_confirmation_pending");
  const confirmed = Boolean(review && confirmedDigest === review.evidence_digest);
  const refresh = () => { setConfirmedDigest(""); inspection.reload(); };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!allowed || !confirmed || !review || inspection.loading || mutation.pending || !reason.trim()) return;
    const response = await mutation.run<{ operation: Operation["admin"] }>("/api/v1/operations/" + encodeURIComponent(operationID) + "/resolve-deletion", {
      method: "POST", body: { reason: reason.trim(), evidence_digest: review.evidence_digest },
    });
    if (response) onSubmitted();
  };
  return <ActionDialog open title="确认删除探查结果" description="提交后重新探查；证据一致才结束任务。" destructive
    confirmLabel={review?.outcome === "succeeded" ? "确认删除完成" : "确认删除未完成"}
    confirmDisabled={!allowed || !confirmed || inspection.loading || !reason.trim()} pending={mutation.pending}
    error={mutation.error} onClose={onClose} onSubmit={submit}>
    <StatePanel loading={inspection.loading} error={inspection.error} onRetry={refresh} />
    {review ? <>
      <p className="text-sm font-medium">{t(review.outcome === "succeeded" ? "未发现删除对象，待确认删除完成。" : review.outcome === "failed" ? "删除对象仍存在，待确认结束本次失败任务。" : "存在活动任务或残留对象，暂不能确认。")}</p>
      {review.scope === "exact_backup_archive" ? <DetailGrid>
        <Detail label="备份对象"><code className="break-all text-xs">{review.object_id}</code></Detail>
        <Detail label="存储">{review.storage}</Detail>
        <Detail label="对象状态">{t(review.observation.exists ? "存在" : "未发现")}</Detail>
        <Detail label="活动任务">{t(review.observation.active ? "仍在执行" : "未发现")}</Detail>
      </DetailGrid> : <ExecutionEvidence observation={review.observation} />}
      <p className="text-xs text-muted">{t("探查时间")}：{formatDate(review.captured_at)}</p>
      {review.scope === "pve_current_storage" ? <p className="text-sm text-warning">{t("请核查探查未覆盖的存储。历史记录缺少完整磁盘清单。")}</p> : null}
    </> : null}
    <Button className="justify-self-start" size="sm" variant="secondary" isDisabled={mutation.pending || inspection.loading} onPress={refresh}>{t("刷新探查结果")}</Button>
    <TextField isRequired value={reason} onChange={setReason}>
      <Label>{t("处置原因")}</Label><TextArea rows={3} maxLength={1024} />
    </TextField>
    <Checkbox isRequired isSelected={confirmed} isDisabled={!allowed || inspection.loading || mutation.pending} onChange={(selected) => setConfirmedDigest(selected ? review!.evidence_digest : "")}>
      <Checkbox.Content className="flex items-start gap-2 text-sm">
        <Checkbox.Control className="mt-0.5 shrink-0"><Checkbox.Indicator /></Checkbox.Control>
        {t("确认已核查探查结果和未覆盖的存储。")}
      </Checkbox.Content>
    </Checkbox>
  </ActionDialog>;
}
