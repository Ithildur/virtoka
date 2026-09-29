import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Label } from "@heroui/react/label";
import { TextArea } from "@heroui/react/textarea";
import { TextField } from "@heroui/react/textfield";
import { useState, type FormEvent } from "react";

import type { OperationInspection } from "../api/types";
import { useAPI, useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { Detail, StatePanel, formatBytes, formatDate } from "./ui";

export function VolumeRetention({ operationID, onSubmitted }: { operationID: string; onSubmitted: () => void }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant="secondary" onPress={() => setOpen(true)}>{t("核验并保留磁盘")}</Button>
    {open ? <VolumeRetentionDialog operationID={operationID} onClose={() => setOpen(false)} onSubmitted={() => { setOpen(false); onSubmitted(); }} /> : null}
  </>;
}

function VolumeRetentionDialog({ operationID, onClose, onSubmitted }: { operationID: string; onClose: () => void; onSubmitted: () => void }) {
  const { t } = useI18n();
  const inspection = useAPI<OperationInspection>("/api/v1/operations/" + encodeURIComponent(operationID) + "/execution");
  const mutation = useMutation();
  const [reason, setReason] = useState("");
  const [confirmedDigest, setConfirmedDigest] = useState("");
  const review = inspection.error ? undefined : inspection.data?.volume;
  const allowed = Boolean(review && !inspection.error && !inspection.loading && inspection.data?.operation.state === "uncertain");
  const refresh = () => { setConfirmedDigest(""); inspection.reload(); };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!allowed || !review || confirmedDigest !== review.evidence_digest || !reason.trim() || mutation.pending) return;
    if (await mutation.run("/api/v1/operations/" + encodeURIComponent(operationID) + "/retain-volume", {
      method: "POST", body: { reason: reason.trim(), evidence_digest: confirmedDigest },
    })) onSubmitted();
  };
  return <ActionDialog open title="保留未挂接磁盘" description="磁盘保留在实例的存储列表中。"
    confirmLabel="保留磁盘并结束任务" confirmDisabled={!allowed || !review || confirmedDigest !== review.evidence_digest || !reason.trim()}
    pending={mutation.pending} error={mutation.error ?? inspection.error} onClose={onClose} onSubmit={submit}>
    <StatePanel loading={inspection.loading} error={null} />
    {review ? <>
      <dl className="grid min-w-0 grid-cols-2 gap-x-4 border-t border-separator"><Detail label="磁盘">{t("数据盘")} {review.device_index}</Detail><Detail label="容量">{formatBytes(review.object.virtual_bytes)}</Detail>
        <Detail label="挂接状态">{t("未挂接")}</Detail><Detail label="核验时间">{formatDate(review.captured_at)}</Detail></dl>
      <p className="text-sm">{t("保留的磁盘继续占用存储额度。")}</p>
      {review.delete_mode === "discard" ? <p className="text-sm text-danger">{t("已丢弃的数据无法恢复。")}</p> : null}
    </> : null}
    <Button size="sm" variant="secondary" className="justify-self-start" isDisabled={inspection.loading || mutation.pending} onPress={refresh}>{t("重新核验")}</Button>
    <TextField isRequired value={reason} onChange={setReason}>
      <Label>{t("处置原因")}</Label><TextArea rows={3} maxLength={1024} />
    </TextField>
    <Checkbox isRequired isDisabled={!allowed || mutation.pending} isSelected={Boolean(review && confirmedDigest === review.evidence_digest)}
      onChange={(selected) => setConfirmedDigest(selected ? review!.evidence_digest : "")}>
      <Checkbox.Content className="flex items-start gap-2 text-sm"><Checkbox.Control className="mt-0.5 shrink-0"><Checkbox.Indicator /></Checkbox.Control>{t("确认保留未挂接磁盘。")}</Checkbox.Content>
    </Checkbox>
  </ActionDialog>;
}
