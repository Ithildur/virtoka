import { Table } from "@heroui/react/table";
import { Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { Operation } from "../api/portal";
import type { RetainedBackup } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { OperationReceipt } from "../components/operation-receipt";
import { DataTable, IconButton, PageCard, PageContinuation, PageToolbar, StatePanel, Status, formatBytes, formatDate } from "../components/ui";
import { useMutation, usePageAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { adminPath } from "../routes";

export function RetainedBackups({ canDelete }: { canDelete: boolean }) {
  const { t } = useI18n();
  const query = usePageAPI<RetainedBackup>("/api/v1/backups/retained?limit=200", 15_000);
  const mutation = useMutation();
  const [deleting, setDeleting] = useState<RetainedBackup | null>(null);
  const [submitted, setSubmitted] = useState<Operation["admin"] | null>(null);
  const items = query.data?.items ?? [];
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (!deleting) return;
    const result = await mutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/servers/" + encodeURIComponent(deleting.server_id) + "/backups/" + encodeURIComponent(deleting.id),
      { method: "DELETE", body: {} },
    );
    if (result) {
      setSubmitted(result.operation);
      setDeleting(null);
      query.reload();
    }
  };
  return <PageCard>
    <PageToolbar onRefresh={query.reload} refreshPending={query.loading} />
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={query.reload} /> : null}
    <StatePanel loading={query.loading} error={query.error} empty={!query.loading && !query.error && items.length === 0 ? "暂无历史备份" : undefined} onRetry={query.reload} />
    {items.length ? <DataTable label="历史备份">
      <Table.Header>
        <Table.Column isRowHeader>{t("实例")}</Table.Column><Table.Column>{t("备份空间")}</Table.Column>
        <Table.Column>{t("创建时间")}</Table.Column><Table.Column>{t("容量")}</Table.Column>
        <Table.Column>{t("健康")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column>
      </Table.Header>
      <Table.Body>{items.map((backup) => <Table.Row key={backup.id}>
        <Table.Cell><span className="font-medium">{backup.server_name}</span><div className="text-xs text-muted">{backup.server_id}</div></Table.Cell>
        <Table.Cell>{backup.repository_name}</Table.Cell>
        <Table.Cell>{formatDate(backup.created_at)}<div className="text-xs text-muted">{backup.id}</div></Table.Cell>
        <Table.Cell>{formatBytes(backup.size_bytes)}</Table.Cell>
        <Table.Cell><Status value={backup.health} /></Table.Cell><Table.Cell><Status value={backup.state} /></Table.Cell>
        <Table.Cell><div className="flex items-center gap-2">
          <a className="text-accent" href={adminPath("/tasks/" + encodeURIComponent(backup.operation_id))}>{t("任务")}</a>
          {canDelete && backup.state === "ready" ? <IconButton label={t("删除备份")} size="sm" variant="danger-soft" onPress={() => { mutation.setError(null); setDeleting(backup); }}><Trash2 className="size-4" /></IconButton> : null}
        </div></Table.Cell>
      </Table.Row>)}</Table.Body>
    </DataTable> : null}
    <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    <ActionDialog open={deleting !== null} title="删除备份" description="恢复中或仍被引用的备份无法删除。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="删除备份" onClose={() => { if (!mutation.pending) { setDeleting(null); mutation.setError(null); } }} onSubmit={remove}>
      {deleting ? <div className="text-sm"><div>{deleting.server_name}</div><div className="text-muted">{formatDate(deleting.created_at)} · {formatBytes(deleting.size_bytes)}</div></div> : null}
    </ActionDialog>
  </PageCard>;
}
