import { Button } from "@heroui/react/button";
import { Disclosure } from "@heroui/react/disclosure";
import { Table } from "@heroui/react/table";
import { History, Plus, Send, ShieldCheck } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";

import type { ServerNICDetail, ServerSummary } from "../api/portal";
import type {
  FirewallPolicy,
  FirewallPolicyAssignment,
  FirewallPolicyImpact,
  FirewallPolicyRevision,
  Host,
  Network,
  NetworkSummary,
  NICFirewallRule,
  Principal,
} from "../api/types";
import { useAPI, useMutation, usePageAPI, type PageQueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { Field } from "./fields";
import {
  buildNICFirewallRule,
  draftFromNICRule,
  emptyNICRule,
  NICPolicyRuleEditor,
  nicRuleSummary,
  nicRuleReady,
  type NICRuleDraft,
} from "./nic-policy-rule-editor";
import { SelectField, SelectOption } from "./select-field";
import {
  DataTable,
  Detail,
  DetailGrid,
  IconButton,
  PageCard,
  PageContinuation,
  SectionHeader,
  StatePanel,
  Status,
  formatDate,
} from "./ui";

type PolicyScope = "network" | "server" | "nic";

export function HostFirewallPolicyManagement({ host, principal }: { host: Host; principal: Principal }) {
  const { t } = useI18n();
  const policies = usePageAPI<FirewallPolicy>("/api/v1/firewall-policies?limit=200", 30_000);
  const current = useAPI<{ assignment: FirewallPolicyAssignment | null }>(`/api/v1/firewall-policy-assignments/host/${host.id}`, 30_000);
  const mutation = useMutation();
  const [open, setOpen] = useState(false);
  const [revisionID, setRevisionID] = useState("");
  const assignment = current.data?.assignment ?? null;
  const assignedPolicy = (policies.data?.items ?? []).find((policy) => policy.latest_revision?.id === assignment?.revision_id);
  const begin = () => {
    setRevisionID(assignment?.revision_id ?? "");
    mutation.setError(null);
    setOpen(true);
  };
  const save = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run(`/api/v1/firewall-policy-assignments/host/${host.id}`, {
      method: "PUT",
      body: revisionID ? { revision_id: revisionID } : {},
    });
    if (result) { setOpen(false); current.reload(); }
  };
  const assignmentLabel = !assignment?.revision_id
    ? t("跟随全局")
    : assignedPolicy?.latest_revision
      ? `${assignedPolicy.name} · ${t("版本 {number}", { number: assignedPolicy.latest_revision.number })}`
      : t("已分配较早版本");
  return <PageCard>
    <SectionHeader title="宿主机防火墙" action={principal.role === "administrator" && !host.maintenance ? <Button size="sm" variant="secondary" onPress={begin}>{t("分配策略")}</Button> : undefined} />
    <StatePanel loading={policies.loading || current.loading} error={policies.error || current.error} onRetry={() => { policies.reload(); current.reload(); }} />
    {!policies.loading && !current.loading ? <DetailGrid>
      <Detail label="当前策略">{assignmentLabel}</Detail>
      <Detail label="规则">{assignedPolicy?.latest_revision ? t("{count} 条", { count: assignedPolicy.latest_revision.rules.length }) : "-"}</Detail>
      <Detail label="分配时间">{formatDate(assignment?.assigned_at)}</Detail>
    </DetailGrid> : null}
    <ActionDialog open={open} title="分配宿主机防火墙策略" error={mutation.error} pending={mutation.pending} confirmDisabled={(assignment?.revision_id ?? "") === revisionID} confirmLabel="保存分配" onClose={() => { if (!mutation.pending) { setOpen(false); mutation.setError(null); } }} onSubmit={save}>
      <SelectField aria-label="防火墙策略" value={revisionID} onValueChange={setRevisionID}>
        <SelectOption value="">{t("跟随全局")}</SelectOption>
        {(policies.data?.items ?? []).filter((policy) => policy.lifecycle === "active" && policy.latest_revision).map((policy) => {
          const label = `${policy.name} · ${t("版本 {number}", { number: policy.latest_revision!.number })}`;
          return <SelectOption key={policy.latest_revision!.id} textValue={label} value={policy.latest_revision!.id}>{label}</SelectOption>;
        })}
      </SelectField>
      <PageContinuation hasMore={Boolean(policies.data?.next_cursor)} loading={policies.loadingMore} label="加载更多防火墙策略" onLoad={policies.loadMore} />
    </ActionDialog>
  </PageCard>;
}

export function NetworkPolicyManagement({
  principal,
  networks,
  servers,
  serverQuery,
}: {
  principal: Principal;
  networks: NetworkSummary[];
  servers: ServerSummary["admin"][];
  serverQuery: PageQueryState<ServerSummary["admin"]>;
}) {
  const { t } = useI18n();
  const baseline = useAPI<{ revision: string }>("/api/v1/network-policies/baseline", 30_000);
  const policies = usePageAPI<FirewallPolicy>("/api/v1/firewall-policies?limit=200", 30_000);
  const [editing, setEditing] = useState<FirewallPolicy | "create" | null>(null);
  const [viewing, setViewing] = useState<FirewallPolicy | null>(null);
  const [assigning, setAssigning] = useState<FirewallPolicy | null>(null);
  const [rollingOut, setRollingOut] = useState<{ policy: FirewallPolicy; revision: FirewallPolicyRevision } | null>(null);
  const canWrite = principal.role === "administrator";
  const nativeNetworks = useMemo(
    () => networks.filter((item) => item.provider_kind === "native_qemu" && item.lifecycle === "active"),
    [networks],
  );
  const reload = () => {
    baseline.reload();
    policies.reload();
  };

  const metadata = <DetailGrid>
    <Detail label="平台网络基线"><span className="inline-flex items-center gap-2"><ShieldCheck className="size-4 text-success" />{baseline.data?.revision ?? (baseline.loading ? t("正在加载") : "-")}</span></Detail>
    <Detail label="基线来源">{t("Node 发布版本")}</Detail>
    <Detail label="防火墙策略">{policies.data?.items.length ?? 0}</Detail>
  </DetailGrid>;

  return <PageCard>
    <SectionHeader
      title="网络安全策略"
      action={<IconButton label={t("刷新网络安全策略")} size="sm" variant="secondary" onPress={reload}><History className="size-4" /></IconButton>}
    />
    <div className="hidden sm:block">{metadata}</div>
    <Disclosure className="sm:hidden">
      <Disclosure.Heading>
        <Button className="h-11 w-full justify-between rounded-none px-4 text-muted" slot="trigger" variant="ghost">
          {t("技术详情")}<Disclosure.Indicator className="size-3.5" />
        </Button>
      </Disclosure.Heading>
      <Disclosure.Content>{metadata}</Disclosure.Content>
    </Disclosure>
    {baseline.error ? <StatePanel loading={false} error={baseline.error} onRetry={baseline.reload} /> : null}
    <div className="border-t border-separator">
      <SectionHeader
        title="防火墙策略"
        action={canWrite ? <Button size="sm" variant="secondary" onPress={() => setEditing("create")}><Plus className="size-4" />{t("创建策略")}</Button> : undefined}
      />
      <StatePanel loading={policies.loading} error={policies.error} empty={!policies.loading && !policies.data?.items.length ? "暂无防火墙策略" : undefined} onRetry={policies.reload} />
      {policies.data?.items.length ? <DataTable label="防火墙策略清单" minWidth="min-w-[880px]">
        <Table.Header>
          <Table.Column isRowHeader>{t("名称")}</Table.Column>
          <Table.Column>{t("最新版本")}</Table.Column>
          <Table.Column>{t("规则")}</Table.Column>
          <Table.Column>{t("发布时间")}</Table.Column>
          <Table.Column>{t("状态")}</Table.Column>
          <Table.Column>{t("操作")}</Table.Column>
        </Table.Header>
        <Table.Body>{policies.data.items.map((policy) => <Table.Row key={policy.id}>
          <Table.Cell><div className="font-medium">{policy.name}</div></Table.Cell>
          <Table.Cell>{policy.latest_revision ? `#${policy.latest_revision.number}` : "-"}</Table.Cell>
          <Table.Cell>{policy.latest_revision ? <Button size="sm" variant="ghost" onPress={() => setViewing(policy)}>{t("{count} 条", { count: policy.latest_revision.rules.length })}</Button> : "-"}</Table.Cell>
          <Table.Cell>{formatDate(policy.latest_revision?.published_at)}</Table.Cell>
          <Table.Cell><Status value={policy.lifecycle} /></Table.Cell>
          <Table.Cell>{canWrite && policy.latest_revision ? <div className="flex flex-wrap gap-1">
            <Button size="sm" variant="ghost" onPress={() => setEditing(policy)}>{t("发布新版本")}</Button>
            <Button size="sm" variant="ghost" onPress={() => setAssigning(policy)}>{t("分配")}</Button>
            <Button size="sm" variant="ghost" onPress={() => setRollingOut({ policy, revision: policy.latest_revision! })}><Send className="size-4" />{t("批量应用")}</Button>
          </div> : "-"}</Table.Cell>
        </Table.Row>)}</Table.Body>
      </DataTable> : null}
      <PageContinuation hasMore={Boolean(policies.data?.next_cursor)} loading={policies.loadingMore} onLoad={policies.loadMore} />
      {viewing?.latest_revision ? <div className="border-t border-separator">
        <SectionHeader title={viewing.name} description={t("防火墙策略版本 #{number}", { number: viewing.latest_revision.number })} action={<Button size="sm" variant="ghost" onPress={() => setViewing(null)}>{t("关闭")}</Button>} />
        <RuleSummaryList rules={viewing.latest_revision.rules} />
      </div> : null}
    </div>
    {editing ? <FirewallRevisionDialog
      target={editing}
      onClose={() => setEditing(null)}
      onPublished={(revision) => {
        setEditing(null);
        if (!revision) {
          policies.reload();
          return;
        }
        policies.updateData((page) => ({
          ...page,
          items: page.items.map((policy) => policy.id === revision.policy_id ? { ...policy, latest_revision: revision } : policy),
        }));
      }}
    /> : null}
    {assigning?.latest_revision ? <FirewallAssignmentDialog
      policy={assigning}
      revision={assigning.latest_revision}
      networks={nativeNetworks}
      servers={servers}
      serverQuery={serverQuery}
      onClose={() => setAssigning(null)}
    /> : null}
    {rollingOut ? <FirewallRolloutDialog
      policy={rollingOut.policy}
      revision={rollingOut.revision}
      networks={nativeNetworks}
      servers={servers}
      onClose={() => setRollingOut(null)}
      onRolledOut={() => setRollingOut(null)}
    /> : null}
  </PageCard>;
}

function FirewallRevisionDialog({ target, onClose, onPublished }: {
  target: FirewallPolicy | "create";
  onClose: () => void;
  onPublished: (revision?: FirewallPolicyRevision) => void;
}) {
  const { t } = useI18n();
  const create = target === "create";
  const policy = create ? null : target;
  const mutation = useMutation();
  const [name, setName] = useState("");
  const [rules, setRules] = useState<NICRuleDraft[]>(() => policy?.latest_revision?.rules.map(draftFromNICRule) ?? [emptyNICRule()]);
  const priorities = rules.map((rule) => Number(rule.priority));
  const valid = rules.every((rule) => nicRuleReady(rule, true)) && new Set(priorities).size === priorities.length;
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const publishedRules = rules.map(buildNICFirewallRule);
    if (!policy) {
      if (await mutation.run("/api/v1/firewall-policies", {
        method: "POST",
        body: { name, rules: publishedRules },
      })) onPublished();
      return;
    }
    const result = await mutation.run<{ revision: FirewallPolicyRevision }>(`/api/v1/firewall-policies/${encodeURIComponent(policy.id)}/revisions`, {
      method: "POST",
      body: { rules: publishedRules },
    });
    if (result) onPublished(result.revision);
  };
  return <ActionDialog
    open
    title={create ? "创建防火墙策略" : "发布防火墙策略版本"}
    description={create ? undefined : "现有分配需批量应用才会更新。"}
    error={mutation.error}
    pending={mutation.pending}
    confirmLabel={create ? "创建策略" : "发布版本"}
    confirmDisabled={!valid || create && !name.trim()}
    dialogClassName="sm:max-w-5xl"
    onClose={onClose}
    onSubmit={submit}
  >
    {create ? <Field label="策略名称" value={name} required onChange={setName} /> : <p className="text-sm"><strong>{policy?.name}</strong> · {t("版本")} #{policy?.latest_revision?.number}</p>}
    <PolicyRuleList rules={rules} onChange={setRules} />
    {new Set(priorities).size !== priorities.length ? <p className="text-sm text-danger">{t("优先级不能重复")}</p> : null}
  </ActionDialog>;
}

function FirewallAssignmentDialog({ policy, revision, networks, servers, serverQuery, onClose }: {
  policy: FirewallPolicy;
  revision: FirewallPolicyRevision;
  networks: Network[];
  servers: ServerSummary["admin"][];
  serverQuery: PageQueryState<ServerSummary["admin"]>;
  onClose: () => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [mode, setMode] = useState<"assign" | "clear">("assign");
  const [scope, setScope] = useState<PolicyScope>("network");
  const [scopeID, setScopeID] = useState("");
  const [nicServerID, setNICServerID] = useState("");
  const current = useAPI<{ assignment: FirewallPolicyAssignment | null }>(scopeID ? `/api/v1/firewall-policy-assignments/${scope}/${encodeURIComponent(scopeID)}` : null);
  const unchanged = mode === "assign"
    ? current.data?.assignment?.revision_id === revision.id
    : current.data?.assignment !== undefined && !current.data.assignment?.revision_id;
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run(`/api/v1/firewall-policy-assignments/${scope}/${encodeURIComponent(scopeID)}`, {
      method: "PUT",
      body: mode === "assign" ? { revision_id: revision.id } : {},
    });
    if (result) onClose();
  };
  return <ActionDialog
    open
    title="分配防火墙策略"
    description="网卡策略覆盖实例策略；网络策略始终叠加。"
    error={mutation.error || current.error}
    pending={mutation.pending}
    confirmLabel={mode === "assign" ? "保存分配" : "清除分配"}
    confirmDisabled={!scopeID || current.loading || unchanged}
    destructive={mode === "clear"}
    dialogClassName="sm:max-w-3xl"
    onClose={onClose}
    onSubmit={submit}
  >
    <div className="rounded-xl border border-border p-3 text-sm"><strong>{policy.name}</strong><p className="mt-1 text-xs text-muted">{t("版本")} #{revision.number} · {revision.rules.length} {t("条规则")}</p></div>
    <SelectField aria-label="分配动作" value={mode} onValueChange={(value) => setMode(value as "assign" | "clear")}><SelectOption value="assign">{t("分配最新版本")}</SelectOption><SelectOption value="clear">{t("清除当前分配")}</SelectOption></SelectField>
    <PolicyScopeFields
      scope={scope}
      scopeID={scopeID}
      nicServerID={nicServerID}
      networks={networks}
      servers={servers}
      serverQuery={serverQuery}
      onScopeChange={(value) => { setScope(value); setScopeID(""); setNICServerID(""); }}
      onScopeIDChange={setScopeID}
      onNICServerChange={(value) => { setNICServerID(value); setScopeID(""); }}
    />
    {scopeID && !current.loading ? <p className="text-xs text-muted">{current.data?.assignment?.revision_id ? t("已分配策略") : t("当前没有策略分配")}</p> : null}
  </ActionDialog>;
}

function FirewallRolloutDialog({ policy, revision, networks, servers, onClose, onRolledOut }: {
  policy: FirewallPolicy;
  revision: FirewallPolicyRevision;
  networks: Network[];
  servers: ServerSummary["admin"][];
  onClose: () => void;
  onRolledOut: () => void;
}) {
  const { t } = useI18n();
  const impact = useAPI<FirewallPolicyImpact>(`/api/v1/firewall-policies/${encodeURIComponent(policy.id)}/revisions/${encodeURIComponent(revision.id)}/rollout-impact`);
  const mutation = useMutation();
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!impact.data?.targets.length) return;
    const result = await mutation.run(`/api/v1/firewall-policies/${encodeURIComponent(policy.id)}/revisions/${encodeURIComponent(revision.id)}/rollouts`, {
      method: "POST",
      body: { impact_digest: impact.data.digest },
    });
    if (result) onRolledOut();
  };
  return <ActionDialog
    open
    title="批量应用防火墙策略"
    description="任一目标状态发生变化时，整批操作失败。"
    error={mutation.error || impact.error}
    pending={mutation.pending}
    confirmLabel="批量应用"
    confirmDisabled={impact.loading || !impact.data?.targets.length}
    dialogClassName="sm:max-w-3xl"
    onClose={onClose}
    onSubmit={submit}
  >
    <DetailGrid>
      <Detail label="策略">{policy.name}</Detail>
      <Detail label="目标版本">#{revision.number}</Detail>
      <Detail label="受影响范围">{impact.data?.targets.length ?? 0}</Detail>
      <Detail label="受影响宿主机">{impact.data?.host_ids.length ?? 0}</Detail>
    </DetailGrid>
    <StatePanel loading={impact.loading} error={impact.error} empty={!impact.loading && !impact.data?.targets.length ? "暂无需要更新的分配" : undefined} onRetry={impact.reload} />
    {impact.data?.targets.length ? <div className="grid max-h-72 gap-2 overflow-y-auto">{impact.data.targets.map((target) => <div key={`${target.scope}:${target.scope_id}`} className="rounded-lg border border-border p-3 text-sm"><strong>{policyScopeLabel(target.scope, target.scope_id, networks, servers, t)}</strong></div>)}</div> : null}
  </ActionDialog>;
}

function PolicyRuleList({ rules, onChange }: {
  rules: NICRuleDraft[];
  onChange: (rules: NICRuleDraft[]) => void;
}) {
  const { t } = useI18n();
  const update = (index: number, rule: NICRuleDraft) => onChange(rules.map((item, itemIndex) => itemIndex === index ? rule : item));
  return <div className="grid gap-3 border-y border-separator py-4">
    <div className="flex flex-wrap items-center justify-between gap-2"><p className="text-sm font-medium">{t("规则")}</p><Button type="button" size="sm" variant="secondary" onPress={() => onChange([...rules, emptyNICRule((rules.length + 1) * 100)])}><Plus className="size-4" />{t("添加规则")}</Button></div>
    {rules.length ? rules.map((rule, index) => <NICPolicyRuleEditor key={index} rule={rule} firewall onChange={(value) => update(index, value)} onRemove={() => onChange(rules.filter((_, itemIndex) => itemIndex !== index))} />) : <p className="text-sm text-muted">{t("暂无规则；该版本不改变流量。")}</p>}
  </div>;
}

function RuleSummaryList({ rules }: { rules: NICFirewallRule[] }) {
  return <div className="grid gap-2 px-4 pb-4">{rules.map((rule, index) => <div key={index} className="rounded-lg border border-border bg-surface-secondary p-3 font-mono text-xs leading-5">{nicRuleSummary(rule)}</div>)}</div>;
}

function PolicyScopeFields({
  scope,
  scopeID,
  nicServerID,
  networks,
  servers,
  serverQuery,
  onScopeChange,
  onScopeIDChange,
  onNICServerChange,
}: {
  scope: PolicyScope;
  scopeID: string;
  nicServerID: string;
  networks: Network[];
  servers: ServerSummary["admin"][];
  serverQuery: PageQueryState<ServerSummary["admin"]>;
  onScopeChange: (scope: PolicyScope) => void;
  onScopeIDChange: (id: string) => void;
  onNICServerChange: (id: string) => void;
}) {
  const { t } = useI18n();
  const nics = useAPI<{ items: ServerNICDetail["admin"][] }>(scope === "nic" && nicServerID ? `/api/v1/servers/${encodeURIComponent(nicServerID)}/network-interfaces` : null);
  return <div className="grid gap-3">
    <div className="grid gap-3 sm:grid-cols-2">
      <SelectField aria-label="策略范围" value={scope} onValueChange={(value) => onScopeChange(value as PolicyScope)}>
        <SelectOption value="network">{t("网络")}</SelectOption>
        <SelectOption value="server">{t("实例")}</SelectOption>
        <SelectOption value="nic">{t("实例网卡")}</SelectOption>
      </SelectField>
      {scope === "network" ? <SelectField aria-label="网络" isRequired placeholder="选择 Native 网络" value={scopeID} onValueChange={onScopeIDChange}>{networks.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}</SelectField> : null}
      {scope === "server" ? <SelectField aria-label="实例" isRequired placeholder="选择 Native 实例" value={scopeID} onValueChange={onScopeIDChange}>{servers.map((item) => <SelectOption key={item.server.id} value={item.server.id}>{item.server.name}</SelectOption>)}</SelectField> : null}
      {scope === "nic" ? <><SelectField aria-label="实例" isRequired placeholder="先选择 Native 实例" value={nicServerID} onValueChange={onNICServerChange}>{servers.map((item) => <SelectOption key={item.server.id} value={item.server.id}>{item.server.name}</SelectOption>)}</SelectField><SelectField aria-label="实例网卡" isRequired isDisabled={!nicServerID} placeholder="选择网卡" value={scopeID} onValueChange={onScopeIDChange}>{(nics.data?.items ?? []).map((item) => <SelectOption key={item.nic.id} value={item.nic.id}>NIC {item.nic.device_index} · {item.network_name} · {item.nic.mac}</SelectOption>)}</SelectField></> : null}
    </div>
    {(scope === "server" || scope === "nic") && serverQuery.data?.next_cursor ? <div><Button size="sm" variant="ghost" isPending={serverQuery.loadingMore} onPress={serverQuery.loadMore}>{t("加载更多实例")}</Button></div> : null}
    {nics.error ? <p className="text-sm text-danger">{nics.error}</p> : null}
  </div>;
}

function policyScopeLabel(scope: FirewallPolicyAssignment["scope"], id: string, networks: Network[], servers: ServerSummary["admin"][], t: ReturnType<typeof useI18n>["t"]) {
  if (scope === "host") return t("宿主机");
  if (scope === "network") return networks.find((item) => item.id === id)?.name ?? t("网络");
  if (scope === "server") return servers.find((item) => item.server.id === id)?.server.name ?? t("实例");
  return t("实例网卡");
}
