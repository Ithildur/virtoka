import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Table } from "@heroui/react/table";
import { Segment } from "@heroui-pro/react";
import { DatabaseBackup, Download, RotateCcw } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { PanelUpdateView, Principal } from "../api/types";
import { useAPI, useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { DataTable, Detail, DetailGrid, JsonBlock, PageCard, SectionHeader, StatePanel, Status, formatDate } from "./ui";

type UpdateChannel = "release" | "prerelease";
type UpdateAction = "update" | "recover";

export function SystemUpdate({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const [channel, setChannel] = useState<UpdateChannel>("release");
  const [action, setAction] = useState<UpdateAction | null>(null);
  const [retryingNode, setRetryingNode] = useState<number | null>(null);
  const query = useAPI<PanelUpdateView>(`/api/v1/system/update?channel=${channel}`, 5_000);
  const mutation = useMutation();
  const nodeMutation = useMutation();
  const job = query.data?.job;
  const active = job?.state === "queued" || job?.state === "running";
  const nodeDeliveryActive = query.data?.nodes.some((node) => node.update_state === "queued" || node.update_state === "running") ?? false;
  const canUpdate = principal.role === "administrator" && Boolean(query.data?.update_available && query.data.latest_version) && !active && !nodeDeliveryActive && job?.state !== "incomplete";
  const canRecover = principal.role === "administrator" && job?.state === "incomplete";

  const openAction = (next: UpdateAction) => {
    mutation.setError(null);
    setAction(next);
  };

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const current = query.data;
    if (!current || !action) return;
    const result = action === "recover"
      ? await mutation.run<{ job: PanelUpdateView["job"] }>("/api/v1/system/update/recover", {
        method: "POST",
        body: {},
      })
      : current.latest_version
        ? await mutation.run<{ job: PanelUpdateView["job"] }>("/api/v1/system/update", {
          method: "POST",
          body: {
            channel,
            target_version: current.latest_version,
            expected_current_version: current.panel_version,
          },
        })
        : null;
    if (result) {
      setAction(null);
      query.reload();
    }
  };

  const retryNode = async (hostID: number) => {
    setRetryingNode(hostID);
    const result = await nodeMutation.run<{ node: { host_id: number } }>(`/api/v1/system/update/nodes/${hostID}/retry`, {
      method: "POST",
      body: {},
    });
    setRetryingNode(null);
    if (result) query.reload();
  };

  return (
    <div className="grid min-w-0 gap-3">
      <PageCard>
        <SectionHeader
          title="软件版本"
          action={(
            <div className="flex flex-wrap items-center justify-end gap-2">
              <Segment
                isDisabled={active}
                selectedKey={channel}
                size="sm"
                onSelectionChange={(key) => setChannel(String(key) as UpdateChannel)}
              >
                <Segment.Item id="release">{t("正式版")}</Segment.Item>
                <Segment.Item id="prerelease">{t("预发布版")}</Segment.Item>
              </Segment>
              {canRecover ? (
                <Button size="sm" variant="secondary" onPress={() => openAction("recover")}>
                  <RotateCcw className="size-4" />{t("恢复更新")}
                </Button>
              ) : null}
              {principal.role === "administrator" ? (
                <Button isDisabled={!canUpdate} size="sm" onPress={() => openAction("update")}>
                  <Download className="size-4" />{t(active ? "正在更新" : "更新")}
                </Button>
              ) : null}
            </div>
          )}
        />
        <StatePanel loading={query.loading && !query.data} error={query.error} onRetry={query.reload} />
        {query.data ? (
          <>
            {query.data.discovery_error ? <StatePanel error={query.data.discovery_error} loading={false} onRetry={query.reload} /> : null}
            <DetailGrid>
              <Detail label="Panel 版本">{query.data.panel_version}</Detail>
              <Detail label="Node 版本">{query.data.bundled_node_version}</Detail>
              <Detail label="最新版本">{query.data.latest_version ?? "-"}</Detail>
              <Detail label="更新状态"><Status value={job?.state ?? "idle"} label={updateStateLabel(job?.state)} /></Detail>
              <Detail label="当前阶段">{job?.phase ? t(updatePhaseLabel(job.phase)) : "-"}</Detail>
              <Detail label="开始时间">{formatDate(job?.started_at)}</Detail>
              <Detail label="完成时间">{formatDate(job?.finished_at)}</Detail>
            </DetailGrid>
            {job?.error ? <StatePanel error={job.error} loading={false} onRetry={canRecover ? () => setAction("recover") : undefined} /> : null}
            {job?.log_tail ? <JsonBlock compact label="更新日志" value={job.log_tail} /> : null}
          </>
        ) : null}
      </PageCard>

      <PageCard>
        <SectionHeader title="Node 版本" />
        {nodeMutation.error ? <StatePanel error={nodeMutation.error} loading={false} /> : null}
        {query.data?.nodes.length ? (
          <DataTable label="Node 版本">
            <Table.Header>
              <Table.Column isRowHeader>{t("宿主机")}</Table.Column>
              <Table.Column>{t("Node 版本")}</Table.Column>
              <Table.Column>{t("状态")}</Table.Column>
              <Table.Column>{t("尝试")}</Table.Column>
              <Table.Column>{t("最近结果")}</Table.Column>
              {principal.role === "administrator" ? <Table.Column>{t("操作")}</Table.Column> : null}
            </Table.Header>
            <Table.Body>
              {query.data.nodes.map((node) => (
                <Table.Row id={node.id} key={node.id}>
                  <Table.Cell className="font-medium">{node.name}</Table.Cell>
                  <Table.Cell>{node.version || "-"}</Table.Cell>
                  <Table.Cell><Status value={node.update_state || (node.current ? "ready" : "stale")} label={nodeUpdateLabel(node)} /></Table.Cell>
                  <Table.Cell>{node.attempt_count ? `${node.attempt_count}/3` : "-"}</Table.Cell>
                  <Table.Cell className="max-w-[32rem]"><span className="block truncate" title={node.last_error}>{node.last_error || "-"}</span></Table.Cell>
                  {principal.role === "administrator" ? (
                    <Table.Cell>
                      {node.update_state === "failed" ? (
                        <Button
                          isDisabled={nodeMutation.pending && retryingNode !== node.id}
                          isPending={nodeMutation.pending && retryingNode === node.id}
                          size="sm"
                          variant="secondary"
                          onPress={() => void retryNode(node.id)}
                        >
                          {t("重试")}
                        </Button>
                      ) : "-"}
                    </Table.Cell>
                  ) : null}
                </Table.Row>
              ))}
            </Table.Body>
          </DataTable>
        ) : <StatePanel empty="暂无已接入节点" error={null} loading={query.loading} />}
      </PageCard>

      <ActionDialog
        open={action !== null}
        title={action === "recover" ? "恢复更新" : "确认软件更新"}
        error={mutation.error}
        pending={mutation.pending}
        confirmLabel={action === "recover" ? "恢复更新" : "开始更新"}
        onClose={() => { setAction(null); mutation.setError(null); }}
        onSubmit={submit}
      >
        {query.data ? (
          <div className="grid gap-4">
            <dl className="grid grid-cols-2 gap-x-4 text-sm">
              <div><dt className="text-xs text-muted">{t("当前版本")}</dt><dd className="mt-1 font-medium">{query.data.panel_version}</dd></div>
              <div><dt className="text-xs text-muted">{t("目标版本")}</dt><dd className="mt-1 font-medium">{(action === "recover" ? job?.target_version : query.data.latest_version) ?? "-"}</dd></div>
            </dl>
            {action === "update" ? (
              <Alert status="warning">
                <Alert.Indicator><DatabaseBackup aria-hidden="true" className="size-4" /></Alert.Indicator>
                <Alert.Content>
                  <Alert.Description>{t("更新前请备份数据库。")}</Alert.Description>
                </Alert.Content>
              </Alert>
            ) : null}
          </div>
        ) : null}
      </ActionDialog>
    </div>
  );
}

function nodeUpdateLabel(node: PanelUpdateView["nodes"][number]) {
  if (node.update_state === "queued") return "待同步";
  if (node.update_state === "running") return "同步中";
  if (node.update_state === "succeeded") return "已更新";
  if (node.update_state === "failed") return "更新失败";
  if (node.update_state === "skipped") return "已跳过";
  return node.current ? "当前版本" : "版本不符";
}

function updateStateLabel(state?: PanelUpdateView["job"]["state"]) {
  return ({ idle: "空闲", queued: "排队中", running: "更新中", completed: "已完成", failed: "失败", incomplete: "待恢复" } as const)[state ?? "idle"];
}

function updatePhaseLabel(phase: string) {
  return ({
    queued: "等待执行",
    resolving: "解析版本",
    downloading: "下载更新",
    verifying: "验证签名",
    platform_preparing: "准备更新",
    panel_preparing: "准备 Panel",
    panel_switching: "切换 Panel",
    schema_migrating: "迁移数据库",
    panel_starting: "启动 Panel",
    committing: "提交更新",
    cleaning: "清理暂存文件",
    done: "更新完成",
  } as Record<string, string>)[phase] ?? phase;
}
