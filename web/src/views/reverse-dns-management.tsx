import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Check, Plus, RotateCw, X } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { Principal, ReverseDNSProvider, ReverseDNSRecord } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatDate } from "../components/ui";
import { useMutation, usePageAPI, type QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { adminPath, serverPath } from "../routes";

type ReviewAction = "approve" | "reject" | "retry";

export function ReverseDNSManagement({ principal, providers }: { principal: Principal; providers: QueryState<{ items: ReverseDNSProvider[] }> }) {
  const { t } = useI18n();
  const canCreate = principal.role === "administrator";
  const canReview = principal.role === "administrator" || principal.role === "operator";
  const reviews = usePageAPI<ReverseDNSRecord>(canReview ? "/api/v1/reverse-dns/requests?limit=200" : null, 15_000);
  const [createOpen, setCreateOpen] = useState(false);
  const [review, setReview] = useState<{ record: ReverseDNSRecord; action: ReviewAction } | null>(null);
  const reload = () => { providers.reload(); reviews.reload(); };

  return <>
    <PageCard>
      <SectionHeader title="反向 DNS 服务" action={canCreate ? <Button size="sm" variant="secondary" onPress={() => setCreateOpen(true)}><Plus className="size-4" />{t("创建服务")}</Button> : undefined} />
      <StatePanel loading={providers.loading} error={providers.error} empty={!providers.loading && !providers.data?.items.length ? "暂无反向 DNS 服务" : undefined} onRetry={reload} />
      {providers.data?.items.length ? <DataTable label="反向 DNS 服务清单" minWidth="min-w-[960px]"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("区域")}</Table.Column><Table.Column>{t("更新服务器")}</Table.Column><Table.Column>TSIG</Table.Column><Table.Column>TTL</Table.Column><Table.Column>{t("审批")}</Table.Column><Table.Column>{t("凭据")}</Table.Column><Table.Column>{t("状态")}</Table.Column></Table.Header><Table.Body>{providers.data.items.map((item) => <Table.Row key={item.id}><Table.Cell><div className="font-medium">{item.name}</div></Table.Cell><Table.Cell><code className="text-xs">{item.zone}</code></Table.Cell><Table.Cell><code className="text-xs">{item.server}</code></Table.Cell><Table.Cell><div className="text-xs">{item.key_name}</div><div className="text-xs text-muted">{item.algorithm}</div></Table.Cell><Table.Cell>{item.ttl}s</Table.Cell><Table.Cell><Status value={item.approval_required ? "required" : "automatic"} /></Table.Cell><Table.Cell><Status value={item.credential_present ? "present" : "missing"} /></Table.Cell><Table.Cell><Status value={item.lifecycle} /></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
    </PageCard>
    {canReview ? <PageCard>
      <SectionHeader title="反向 DNS 请求" />
      <StatePanel loading={reviews.loading} error={reviews.error} empty={!reviews.loading && !reviews.data?.items.length ? "暂无待处理或失败请求" : undefined} onRetry={reviews.reload} />
      {reviews.data?.items.length ? <DataTable label="反向 DNS 请求清单" minWidth="min-w-[1060px]"><Table.Header><Table.Column isRowHeader>{t("地址")}</Table.Column><Table.Column>PTR</Table.Column><Table.Column>{t("实例")}</Table.Column><Table.Column>{t("申请人")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("申请时间")}</Table.Column><Table.Column>{t("错误")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{reviews.data.items.map((item) => { const retryable = reverseDNSRetryable(item, providers.data?.items ?? []); return <Table.Row key={item.id}><Table.Cell><code className="text-xs">{item.address}</code></Table.Cell><Table.Cell><span className="text-sm">{item.hostname}</span></Table.Cell><Table.Cell><a className="text-accent" href={adminPath(serverPath(item.server_id, "network"))}>{item.server_name || t("实例")}</a></Table.Cell><Table.Cell>{item.requested_by_name}</Table.Cell><Table.Cell><Status value={item.state} /></Table.Cell><Table.Cell>{formatDate(item.requested_at)}</Table.Cell><Table.Cell>{item.error_code ? t(item.error_code) : "-"}</Table.Cell><Table.Cell>{item.state === "pending" ? <div className="flex gap-1"><Button size="sm" variant="secondary" onPress={() => setReview({ record: item, action: "approve" })}><Check className="size-4" />{t("批准")}</Button><Button size="sm" variant="danger-soft" onPress={() => setReview({ record: item, action: "reject" })}><X className="size-4" />{t("拒绝")}</Button></div> : retryable ? <Button size="sm" variant="secondary" onPress={() => setReview({ record: item, action: "retry" })}><RotateCw className="size-4" />{t(item.state === "applying" ? "恢复执行" : "重试")}</Button> : "-"}</Table.Cell></Table.Row>; })}</Table.Body></DataTable> : null}
      <PageContinuation hasMore={Boolean(reviews.data?.next_cursor)} loading={reviews.loadingMore} onLoad={reviews.loadMore} />
    </PageCard> : null}
    {createOpen ? <CreateReverseDNSProviderDialog onClose={() => setCreateOpen(false)} onCreated={() => { setCreateOpen(false); providers.reload(); }} /> : null}
    <ReviewReverseDNSDialog key={review ? `${review.record.id}:${review.action}` : "no-review"} target={review} onClose={() => setReview(null)} onSaved={() => { setReview(null); reviews.reload(); }} />
  </>;
}

function reverseDNSRetryable(record: ReverseDNSRecord, providers: ReverseDNSProvider[]) {
  if (record.state === "failed") return true;
  if (record.state !== "applying" || !record.attempted_at) return false;
  const provider = providers.find((item) => item.id === record.provider_id);
  const attempted = new Date(record.attempted_at).valueOf();
  return Number.isFinite(attempted) && Date.now() >= attempted + ((provider?.timeout_seconds ?? 30) + 5) * 1000;
}

function CreateReverseDNSProviderDialog({ onClose, onCreated }: { onClose: () => void; onCreated: () => void }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [name, setName] = useState("");
  const [server, setServer] = useState("");
  const [zone, setZone] = useState("");
  const [keyName, setKeyName] = useState("");
  const [algorithm, setAlgorithm] = useState("hmac-sha256.");
  const [secret, setSecret] = useState("");
  const [ttl, setTTL] = useState("300");
  const [timeout, setTimeout] = useState("5");
  const [approvalRequired, setApprovalRequired] = useState(true);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run("/api/v1/reverse-dns-providers", { method: "POST", body: { name: name.trim(), server: server.trim(), zone: zone.trim(), key_name: keyName.trim(), algorithm, secret: secret.trim(), ttl: Number(ttl), timeout_seconds: Number(timeout), approval_required: approvalRequired } });
    if (result) onCreated();
  };
  return <ActionDialog open title="创建反向 DNS 服务" error={mutation.error} pending={mutation.pending} confirmDisabled={!name.trim() || !server.trim() || !zone.trim() || !keyName.trim() || !secret.trim() || !ttl || !timeout} confirmLabel="创建服务" dialogClassName="sm:max-w-2xl" onClose={onClose} onSubmit={submit}>
    <Field label="名称" value={name} required onChange={setName} />
    <div className="grid gap-3 sm:grid-cols-2"><Field label="DNS 更新服务器（主机:端口）" value={server} required onChange={setServer} /><Field label="反向区域" value={zone} required onChange={setZone} /></div>
    <div className="grid gap-3 sm:grid-cols-2"><Field label="TSIG 密钥名称" value={keyName} required onChange={setKeyName} /><SelectField aria-label="TSIG 算法" value={algorithm} onValueChange={setAlgorithm}><SelectOption value="hmac-sha256.">{t("HMAC-SHA256")}</SelectOption><SelectOption value="hmac-sha512.">{t("HMAC-SHA512")}</SelectOption></SelectField></div>
    <Field label="TSIG 密钥（Base64）" type="password" value={secret} required onChange={setSecret} />
    <div className="grid gap-3 sm:grid-cols-2"><Field label="TTL（秒）" type="number" value={ttl} required onChange={setTTL} /><Field label="超时（秒）" type="number" value={timeout} required onChange={setTimeout} /></div>
    <Checkbox isSelected={approvalRequired} onChange={setApprovalRequired}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("用户提交后需要管理员审批")}</Checkbox.Content></Checkbox>
  </ActionDialog>;
}

function ReviewReverseDNSDialog({ target, onClose, onSaved }: { target: { record: ReverseDNSRecord; action: ReviewAction } | null; onClose: () => void; onSaved: () => void }) {
  const mutation = useMutation();
  const [reason, setReason] = useState("");
  if (!target) return null;
  const { record, action } = target;
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const path = action === "retry" ? `/api/v1/reverse-dns/requests/${encodeURIComponent(record.id)}/retry` : `/api/v1/reverse-dns/requests/${encodeURIComponent(record.id)}/reviews`;
    const body = action === "retry" ? {} : { approve: action === "approve", reason: reason.trim() };
    const result = await mutation.run(path, { method: "POST", body });
    if (result) onSaved();
  };
  const title = action === "approve" ? "批准反向 DNS" : action === "reject" ? "拒绝反向 DNS" : "重新执行反向 DNS";
  return <ActionDialog open title={title} description={`${record.address} → ${record.hostname}`} error={mutation.error} pending={mutation.pending} destructive={action === "reject"} confirmDisabled={action === "reject" && !reason.trim()} confirmLabel={action === "approve" ? "批准并执行" : action === "reject" ? "拒绝请求" : "重新执行"} onClose={onClose} onSubmit={submit}>
    {action !== "retry" ? <Field label="审批备注" value={reason} required={action === "reject"} onChange={setReason} /> : null}
  </ActionDialog>;
}
