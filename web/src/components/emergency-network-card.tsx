import { Button } from "@heroui/react/button";
import { Table } from "@heroui/react/table";
import { Plus } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { ServerNICDetail, ServerSummary } from "../api/portal";
import type {
  EmergencyNetworkBlock,
  EmergencyNetworkScope,
  HostSummary,
  Network,
  NetworkSummary,
  Page,
  Principal,
} from "../api/types";
import { useAPI, useMutation, usePageAPI, type PageQueryState } from "../hooks/use-api";
import { useI18n, type Translate } from "../i18n";
import { formatLocalDateTime, parseLocalDateTime } from "../lib/timezone";
import { ActionDialog } from "./action-dialog";
import { Area, Field } from "./fields";
import { buildNICDenyRule, emptyNICRule, NICPolicyRuleEditor, nicRuleReady, nicRuleSummary, type NICRuleDraft } from "./nic-policy-rule-editor";
import { SelectField, SelectOption } from "./select-field";
import { DataTable, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatDate } from "./ui";

export function EmergencyNetworkCard({
  principal,
  hosts,
  networks,
  servers,
  serverQuery,
}: {
  principal: Principal;
  hosts: HostSummary[];
  networks: NetworkSummary[];
  servers: ServerSummary["admin"][];
  serverQuery: PageQueryState<ServerSummary["admin"]>;
}) {
  const { t } = useI18n();
  const blocks = usePageAPI<EmergencyNetworkBlock>("/api/v1/networks/emergency-blocks?limit=200", 15_000);
  const [detailID, setDetailID] = useState<string | null>(null);
  const [dialog, setDialog] = useState<"create" | { block: EmergencyNetworkBlock; kind: "approve" | "revoke" } | null>(null);
  const canWrite = principal.role === "administrator";
  const detail = blocks.data?.items.find((block) => block.id === detailID) ?? null;
  const close = () => setDialog(null);
  const saved = () => { close(); blocks.reload(); };
  return <PageCard>
    <SectionHeader
      title="紧急网络阻断"
      action={canWrite ? <Button size="sm" variant="danger-soft" onPress={() => setDialog("create")}><Plus className="size-4" />{t("创建阻断")}</Button> : undefined}
    />
    <StatePanel loading={blocks.loading} error={blocks.error} empty={!blocks.loading && !blocks.data?.items.length ? "暂无紧急阻断" : undefined} onRetry={blocks.reload} />
    {blocks.data?.items.length ? <DataTable label="紧急网络阻断" minWidth="min-w-[920px]">
      <Table.Header><Table.Column isRowHeader>{t("范围")}</Table.Column><Table.Column>{t("规则")}</Table.Column><Table.Column>{t("原因")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("宿主机执行")}</Table.Column><Table.Column>{t("到期时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
      <Table.Body>{blocks.data.items.map((block) => <Table.Row key={block.id}>
        <Table.Cell><div className="font-medium">{scopeLabel(block, hosts, networks, servers, t)}</div></Table.Cell>
        <Table.Cell><Button size="sm" variant="ghost" onPress={() => setDetailID(block.id)}>{t("{count} 条拒绝规则", { count: block.deny.length })}</Button></Table.Cell>
        <Table.Cell><span className="line-clamp-2 max-w-72">{block.reason}</span></Table.Cell>
        <Table.Cell><Status value={block.state} /></Table.Cell>
        <Table.Cell><EnforcementSummary block={block} hosts={hosts} /></Table.Cell>
        <Table.Cell>{formatDate(block.expires_at)}</Table.Cell>
        <Table.Cell>{canWrite && (block.state === "active" || block.state === "pending") ? <div className="flex gap-2">
          {block.state === "pending" && block.approval_required && !(block.created_by.kind === principal.kind && block.created_by.id === principal.id) ? <Button size="sm" variant="secondary" onPress={() => setDialog({ block, kind: "approve" })}>{t("批准")}</Button> : null}
          <Button size="sm" variant="danger-soft" onPress={() => setDialog({ block, kind: "revoke" })}>{t("撤销")}</Button>
        </div> : "-"}</Table.Cell>
      </Table.Row>)}</Table.Body>
    </DataTable> : null}
    <PageContinuation hasMore={Boolean(blocks.data?.next_cursor)} loading={blocks.loadingMore} onLoad={blocks.loadMore} />
    {detail ? <div className="border-t border-separator">
      <SectionHeader
        title={t("阻断规则详情")}
        description={scopeLabel(detail, hosts, networks, servers, t)}
        action={<Button size="sm" variant="ghost" onPress={() => setDetailID(null)}>{t("关闭")}</Button>}
      />
      <div className="grid gap-3 px-4 pb-4">
        <p className="text-sm text-muted">{detail.reason}</p>
        {detail.deny.map((rule, index) => <div key={index} className="rounded-lg border border-border bg-surface-secondary p-3 font-mono text-xs leading-5">{nicRuleSummary(rule)}</div>)}
      </div>
    </div> : null}
    {dialog === "create" ? <CreateEmergencyBlockDialog
      hosts={hosts}
      networks={networks}
      servers={servers}
      serverQuery={serverQuery}
      onClose={close}
      onCreated={saved}
    /> : dialog ? <EmergencyDecisionDialog {...dialog} onClose={close} onSaved={saved} /> : null}
  </PageCard>;
}

function CreateEmergencyBlockDialog({
  hosts,
  networks,
  servers,
  serverQuery,
  onClose,
  onCreated,
}: {
  hosts: HostSummary[];
  networks: NetworkSummary[];
  servers: ServerSummary["admin"][];
  serverQuery: PageQueryState<ServerSummary["admin"]>;
  onClose: () => void;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [scope, setScope] = useState<EmergencyNetworkScope>("global");
  const [scopeID, setScopeID] = useState("");
  const [nicServerID, setNICServerID] = useState("");
  const [reason, setReason] = useState("");
  const [expiresAt, setExpiresAt] = useState(() => formatLocalDateTime(new Date(Date.now() + 60 * 60 * 1000)));
  const [confirmation, setConfirmation] = useState("");
  const [rules, setRules] = useState<NICRuleDraft[]>([emptyNICRule()]);
  const availableHosts = hosts.filter((item) => item.lifecycle === "enrolled" && !item.maintenance);
  const activeNetworks = networks.filter((item) => item.lifecycle === "active");
  const nics = useAPI<Page<ServerNICDetail["admin"]>>(scope === "nic" && nicServerID ? `/api/v1/servers/${encodeURIComponent(nicServerID)}/network-interfaces` : null);
  const expectedConfirmation = emergencyConfirmation(scope, scopeID);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const deny = rules.map(buildNICDenyRule);
    const result = await mutation.run("/api/v1/networks/emergency-blocks", {
      method: "POST",
      body: { scope, ...(scope !== "global" ? { scope_id: scopeID } : {}), deny, reason, expires_at: parseLocalDateTime(expiresAt).toISOString(), confirmation },
    });
    if (result) onCreated();
  };
  const setRule = (index: number, value: NICRuleDraft) => setRules((current) => current.map((rule, ruleIndex) => ruleIndex === index ? value : rule));
  const scopeChanged = (value: string) => { setScope(value as EmergencyNetworkScope); setScopeID(""); setNICServerID(""); setConfirmation(""); };
  const validRules = rules.every((rule) => nicRuleReady(rule, false));
  return <ActionDialog open title="创建紧急网络阻断" description="拒绝规则最长生效 30 天。" error={mutation.error || nics.error} pending={mutation.pending} destructive dialogClassName="sm:max-w-4xl" confirmLabel="启用阻断" confirmDisabled={!reason.trim() || !Number.isFinite(parseLocalDateTime(expiresAt).getTime()) || !rules.length || !validRules || scope !== "global" && !scopeID || confirmation !== expectedConfirmation} onClose={onClose} onSubmit={submit}>
    <div className="grid gap-3 sm:grid-cols-2">
      <SelectField aria-label="阻断范围" value={scope} onValueChange={scopeChanged}><SelectOption value="global">{t("全部受管网卡")}</SelectOption><SelectOption value="host">{t("宿主机")}</SelectOption><SelectOption value="network">{t("网络")}</SelectOption><SelectOption value="server">{t("实例")}</SelectOption><SelectOption value="nic">{t("实例网卡")}</SelectOption></SelectField>
      {scope === "host" ? <SelectField aria-label="宿主机" isRequired placeholder="选择宿主机" value={scopeID} onValueChange={setScopeID}>{availableHosts.map((item) => <SelectOption key={item.id} value={String(item.id)}>{item.name}</SelectOption>)}</SelectField> : null}
      {scope === "network" ? <SelectField aria-label="网络" isRequired placeholder="选择网络" value={scopeID} onValueChange={setScopeID}>{activeNetworks.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}</SelectField> : null}
      {scope === "server" ? <SelectField aria-label="实例" isRequired placeholder="选择实例" value={scopeID} onValueChange={setScopeID}>{servers.map((item) => <SelectOption key={item.server.id} value={item.server.id}>{item.server.name}</SelectOption>)}</SelectField> : null}
      {scope === "nic" ? <><SelectField aria-label="实例" isRequired placeholder="请先选择实例" value={nicServerID} onValueChange={(value) => { setNICServerID(value); setScopeID(""); }}>{servers.map((item) => <SelectOption key={item.server.id} value={item.server.id}>{item.server.name}</SelectOption>)}</SelectField><SelectField aria-label="实例网卡" isRequired isDisabled={!nicServerID} placeholder="选择网卡" value={scopeID} onValueChange={setScopeID}>{(nics.data?.items ?? []).map((item) => <SelectOption key={item.nic.id} value={item.nic.id}>NIC {item.nic.device_index} · {item.network_name} · {item.nic.mac}</SelectOption>)}</SelectField></> : null}
    </div>
    {(scope === "server" || scope === "nic") && serverQuery.data?.next_cursor ? <Button size="sm" variant="ghost" isPending={serverQuery.loadingMore} onPress={serverQuery.loadMore}>{t("加载更多实例")}</Button> : null}
    <div className="grid gap-3 border-y border-separator py-4">
      <div className="flex items-center justify-between"><p className="text-sm font-medium">{t("阻断规则")}</p><Button size="sm" variant="secondary" onPress={() => setRules((current) => [...current, emptyNICRule()])}><Plus className="size-4" />{t("添加规则")}</Button></div>
      {rules.map((rule, index) => <NICPolicyRuleEditor key={index} rule={rule} firewall={false} removeDisabled={rules.length === 1} onChange={(value) => setRule(index, value)} onRemove={() => setRules((current) => current.filter((_, ruleIndex) => ruleIndex !== index))} />)}
    </div>
    <div className="grid gap-3 sm:grid-cols-2"><Field label="到期时间" type="datetime-local" value={expiresAt} required onChange={setExpiresAt} /><Field label={t("输入确认文本：{value}", { value: expectedConfirmation })} value={confirmation} required onChange={setConfirmation} /></div>
    <Area label="原因" value={reason} required onChange={setReason} />
  </ActionDialog>;
}

function EmergencyDecisionDialog({ block, kind, onClose, onSaved }: {
  block: EmergencyNetworkBlock;
  kind: "approve" | "revoke";
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [confirmation, setConfirmation] = useState("");
  const [reason, setReason] = useState("");
  const revoke = kind === "revoke";
  const expected = `${revoke ? "REVOKE" : "APPROVE"} ${block.id}`;
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const endpoint = revoke ? "revocation" : "approval";
    const result = await mutation.run(`/api/v1/networks/emergency-blocks/${encodeURIComponent(block.id)}/${endpoint}`, {
      method: "POST",
      body: revoke ? { confirmation, reason } : { confirmation },
    });
    if (result) onSaved();
  };
  return <ActionDialog open title={revoke ? "撤销紧急阻断" : "批准紧急阻断"} error={mutation.error} pending={mutation.pending} destructive={revoke} confirmLabel={revoke ? "撤销" : "批准"} confirmDisabled={confirmation !== expected || revoke && !reason.trim()} onClose={onClose} onSubmit={submit}>
    <div className="grid gap-2 rounded-xl border border-border p-3">
      <p className="text-sm text-muted">{block.reason}</p>
      {block.deny.map((rule, index) => <div key={index} className="rounded-lg bg-surface-secondary p-3 font-mono text-xs leading-5">{nicRuleSummary(rule)}</div>)}
    </div>
    <Field label={t("输入确认文本：{value}", { value: expected })} value={confirmation} required onChange={setConfirmation} />
    {revoke ? <Area label="撤销原因" value={reason} required onChange={setReason} /> : null}
  </ActionDialog>;
}

function emergencyConfirmation(scope: EmergencyNetworkScope, id: string) {
  return scope === "global" ? "BLOCK GLOBAL" : `BLOCK ${scope}:${id}`;
}

function EnforcementSummary({ block, hosts }: { block: EmergencyNetworkBlock; hosts: HostSummary[] }) {
  const { t } = useI18n();
  if (block.state !== "active") return "-";
  const enforcement = block.enforcement ?? [];
  if (!enforcement.length) return t("无受影响宿主机");
  const enforced = enforcement.filter((item) => item.state === "enforced").length;
  const notEnforced = enforcement.filter((item) => item.state === "not_enforced");
  const pending = enforcement.length - enforced - notEnforced.length;
  return <div className="grid gap-1 text-xs">
    <span>{t("{enforced}/{total} 已生效", { enforced, total: enforcement.length })}{pending ? t("，{count} 个排队中", { count: pending }) : ""}</span>
    {notEnforced.map((item) => <span key={item.host_id} className="text-danger">
      {hosts.find((host) => host.id === item.host_id)?.name ?? t("宿主机")} · {t("未生效")}{item.problem_code ? ` · ${item.problem_code}` : ""}
    </span>)}
  </div>;
}

function scopeLabel(block: EmergencyNetworkBlock, hosts: HostSummary[], networks: Network[], servers: ServerSummary["admin"][], t: Translate) {
  if (block.scope === "global") return t("全局");
  const id = block.scope_id ?? "";
  if (block.scope === "provider") return t("已停用范围");
  if (block.scope === "host") return `${t("宿主机")} · ${hosts.find((item) => String(item.id) === id)?.name ?? t("未知")}`;
  if (block.scope === "network") return `${t("网络")} · ${networks.find((item) => item.id === id)?.name ?? t("未知")}`;
  if (block.scope === "server") return `${t("实例")} · ${servers.find((item) => item.server.id === id)?.server.name ?? t("未知")}`;
  return t("实例网卡");
}
