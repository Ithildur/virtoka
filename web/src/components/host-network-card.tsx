import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Chip } from "@heroui/react/chip";
import { Table } from "@heroui/react/table";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { Operation } from "../api/portal";
import type { HostNetworkConfiguration, HostNetworkInterface, InterfaceConfiguration, Page } from "../api/types";
import { useAPI, useMutation, type QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { isTerminalOperation } from "../lib/operation-display";
import { useAreaPath } from "./route-area";
import { ActionDialog } from "./action-dialog";
import { Area, Field } from "./fields";
import { OperationReceipt } from "./operation-receipt";
import { SelectField, SelectOption } from "./select-field";
import { DataTable, IconButton, PageCard, SectionHeader, StatePanel, Status } from "./ui";

type NetworkForm = Omit<InterfaceConfiguration, "addresses" | "members" | "mtu" | "vlan_id"> & {
  addresses: string; members: string; mtu: string; vlan_id: string;
};
type Editing = { form: NetworkForm; existing: boolean; revision: number; baseRevision: string };
const emptyInterface: InterfaceConfiguration = {
  name: "", kind: "bridge", autostart: true, ipv4_method: "manual", ipv6_method: "manual",
  addresses: [], members: [], vlan_aware: false,
};

const operationRefresh = (operation: Operation["admin"] | null) => isTerminalOperation(operation?.state) ? 0 : 5000;

export function HostNetworkCard({ path, configuration: query, inventory, canWrite }: {
  path: string;
  configuration: QueryState<HostNetworkConfiguration> & { replaceData: (data: HostNetworkConfiguration) => void };
  inventory: QueryState<Page<HostNetworkInterface>>;
  canWrite: boolean;
}) {
  const { t } = useI18n();
  const areaPath = useAreaPath();
  const mutation = useMutation();
  const [editing, setEditing] = useState<Editing | null>(null);
  const [deleting, setDeleting] = useState<{ name: string; revision: number; baseRevision: string } | null>(null);
  const [applying, setApplying] = useState<HostNetworkConfiguration | null>(null);
  const [submitted, setSubmitted] = useState<Operation["admin"] | null>(null);
  const state = query.data;
  const observedOperationID = submitted ? undefined : state?.operation_id;
  const operation = useAPI<Operation["admin"]>(observedOperationID ? `/api/v1/operations/${encodeURIComponent(observedOperationID)}` : null, operationRefresh);
  const pending = new Map(state?.pending?.changes.map((change) => [change.name, change]));
  const configurations = new Map(state?.configuration.interfaces.map((spec) => [spec.name, spec]));
  const names = [...new Set([...(inventory.data?.items.map((item) => item.name) ?? []), ...configurations.keys(), ...pending.keys()])].sort();
  const observed = new Map(inventory.data?.items.map((item) => [item.name, item]));
  const writable = canWrite && Boolean(state?.configuration.revision) && !state?.applying && !mutation.pending;
  const stale = Boolean(state?.pending && state.pending.base_revision !== state.configuration.revision);
  const reload = () => { query.reload(); inventory.reload(); };
  const close = () => { if (!mutation.pending) { setEditing(null); setDeleting(null); setApplying(null); mutation.setError(null); } };

  const open = (spec: InterfaceConfiguration, existing: boolean) => {
    if (!state) return;
    mutation.setError(null);
    setEditing({ existing, revision: state.revision, baseRevision: state.configuration.revision,
      form: { ...spec, addresses: spec.addresses.join("\n"), members: spec.members.join(", "), mtu: spec.mtu ? String(spec.mtu) : "", vlan_id: spec.vlan_id ? String(spec.vlan_id) : "" } });
  };
  const update = (change: Partial<NetworkForm>) => setEditing((current) => current ? { ...current, form: { ...current.form, ...change } } : null);
  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!editing) return;
    const form = editing.form;
    const spec: InterfaceConfiguration = { ...form, name: form.name.trim(), addresses: form.addresses.split(/[\s,]+/).filter(Boolean),
      members: form.members.split(/[\s,]+/).filter(Boolean), mtu: Number(form.mtu || 0), vlan_id: Number(form.vlan_id || 0),
      gateway4: form.gateway4?.trim(), gateway6: form.gateway6?.trim(), vlan_parent: form.vlan_parent?.trim() };
    const result = await mutation.run<HostNetworkConfiguration>(path, { method: "PUT", body: {
      expected_revision: editing.revision, base_revision: editing.baseRevision, change: { name: spec.name, spec },
    } });
    if (result) { query.replaceData(result); setEditing(null); }
  };
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (!deleting) return;
    const result = await mutation.run<HostNetworkConfiguration>(path, { method: "PUT", body: { expected_revision: deleting.revision, base_revision: deleting.baseRevision, change: { name: deleting.name } } });
    if (result) { query.replaceData(result); setDeleting(null); }
  };
  const discard = async () => {
    if (!state) return;
    const result = await mutation.run<HostNetworkConfiguration>(path, { method: "DELETE", body: { expected_revision: state.revision } });
    if (result) query.replaceData(result);
  };
  const apply = async (event: FormEvent) => {
    event.preventDefault();
    if (!applying) return;
    const result = await mutation.run<Operation["admin"]>(path + "/apply", { method: "POST", body: { expected_revision: applying.revision } });
    if (result) {
      query.replaceData({ ...applying, operation_id: result.id, applying: !isTerminalOperation(result.state) });
      setSubmitted(result);
      setApplying(null);
    }
  };
  const form = editing?.form;

  return <PageCard>
    <SectionHeader title="网络接口" action={<div className="flex flex-wrap items-center justify-end gap-2">
      {state?.pending ? <><Chip size="sm" color="warning">{t("待应用 {count} 项", { count: state.pending.changes.length })}</Chip>
        <Button size="sm" variant="ghost" isDisabled={!writable} onPress={discard}>{t("放弃全部待应用修改")}</Button>
        <Button size="sm" isDisabled={!writable || stale || !state.configuration.can_apply} onPress={() => { mutation.setError(null); setApplying(state); }}>{t(state.applying ? operation.data?.state === "uncertain" ? "结果待核对" : "应用中" : "应用网络配置")}</Button></> : null}
      {canWrite ? <Button size="sm" variant="secondary" isDisabled={!writable || stale} onPress={() => open(emptyInterface, false)}><Plus className="size-4" />{t("创建接口")}</Button> : null}
    </div>} />
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={reload} /> : null}
    {observedOperationID ? <div className="flex flex-wrap items-center gap-2 px-4 py-2 text-sm"><a className="text-accent hover:underline" href={areaPath("/tasks/" + encodeURIComponent(observedOperationID))}>{t("查看任务详情")}</a>{operation.data ? <Status value={operation.data.state} /> : null}</div> : null}
    <StatePanel loading={inventory.loading || query.loading} error={inventory.error || query.error || (!editing && !deleting && !applying ? mutation.error : null)} onRetry={reload} />
    {state?.configuration.problem ? <p className="px-4 py-2 text-sm text-warning">{t(state.configuration.problem === "ifupdown2_required" ? "宿主机尚未安装 ifupdown2，暂时无法应用网络配置。" : "无法读取宿主机网络配置，请检查节点日志。")}</p> : null}
    {stale ? <p className="px-4 py-2 text-sm text-warning">{t("宿主机配置已变化，请放弃待应用修改后重新编辑。")}</p> : null}
    {names.length ? <DataTable label="宿主机网络接口" minWidth="min-w-[920px]">
      <Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("成员 / 上联")}</Table.Column><Table.Column>{t("当前地址")}</Table.Column><Table.Column>{t("配置地址")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
      <Table.Body>{names.map((name) => {
        const network = observed.get(name);
        const change = pending.get(name);
        const spec = change?.spec ?? configurations.get(name);
        const removed = Boolean(change && !change.spec);
        return <Table.Row key={name}>
          <Table.Cell><span className="font-mono text-xs">{name}</span></Table.Cell>
          <Table.Cell>{t(spec?.kind ?? network?.kind ?? "unknown")}</Table.Cell>
          <Table.Cell>{spec?.vlan_parent || spec?.members.join(", ") || network?.members.join(", ") || "—"}</Table.Cell>
          <Table.Cell>{network?.addresses.join(" · ") || "—"}</Table.Cell>
          <Table.Cell>{removed ? "—" : spec?.addresses.join(" · ") || (spec?.ipv4_method === "dhcp" ? "DHCP" : "—")}</Table.Cell>
          <Table.Cell>{change ? <Chip size="sm" color="warning">{t(removed ? "待删除" : "待应用")}</Chip> : <Status value={network?.active === undefined ? "unknown" : network.active ? "ready" : "unavailable"} />}</Table.Cell>
          <Table.Cell>{spec && !removed ? <div className="flex gap-1">
            <IconButton label={t("编辑 {name}", { name })} isDisabled={!writable || stale} size="sm" variant="ghost" onPress={() => open(spec, true)}><Pencil className="size-4" /></IconButton>
            {spec.kind !== "eth" ? <IconButton label={t("删除 {name}", { name })} isDisabled={!writable || stale} size="sm" variant="ghost" onPress={() => { if (state) { mutation.setError(null); setDeleting({ name, revision: state.revision, baseRevision: state.configuration.revision }); } }}><Trash2 className="size-4 text-danger" /></IconButton> : null}
          </div> : <span className="text-xs text-muted">{removed ? "—" : t("仅查看")}</span>}</Table.Cell>
        </Table.Row>;
      })}</Table.Body>
    </DataTable> : null}
    <ActionDialog open={editing !== null} title={editing?.existing ? "编辑网络接口" : "创建网络接口"} error={mutation.error} pending={mutation.pending} confirmLabel="保存待应用配置" dialogClassName="sm:max-w-2xl" onClose={close} onSubmit={save}>
      {form ? <>
        <div className="grid gap-3 sm:grid-cols-2"><Field label="接口名称" value={form.name} disabled={editing?.existing} required onChange={(name) => update({ name })} />
          <SelectField label="接口类型" isDisabled={editing?.existing} value={form.kind} onValueChange={(kind) => update({ kind, members: "", vlan_aware: false, vlan_parent: "", vlan_id: "", bond_mode: kind === "bond" ? "active-backup" : "" })}>
            {form.kind === "eth" ? <SelectOption value="eth">{t("物理网卡")}</SelectOption> : null}<SelectOption value="bridge">{t("网桥")}</SelectOption><SelectOption value="bond">{t("链路聚合")}</SelectOption><SelectOption value="vlan">VLAN</SelectOption>
          </SelectField></div>
        <Checkbox isSelected={form.autostart} onChange={(autostart) => update({ autostart })}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("宿主机启动时启用")}</Checkbox.Content></Checkbox>
        <div className="grid gap-3 sm:grid-cols-2">{(["ipv4_method", "ipv6_method"] as const).map((family) => <SelectField key={family} label={family === "ipv4_method" ? "IPv4" : "IPv6"} value={form[family]} onValueChange={(method) => update({ [family]: method })}>
          <SelectOption value="manual">{t("手动")}</SelectOption><SelectOption value="static">{t("静态地址")}</SelectOption><SelectOption value="dhcp">DHCP</SelectOption>{family === "ipv6_method" ? <SelectOption value="auto">SLAAC</SelectOption> : null}
        </SelectField>)}</div>
        <Area label="静态地址（CIDR，每行一个）" value={form.addresses} onChange={(addresses) => update({ addresses })} />
        <div className="grid gap-3 sm:grid-cols-2"><Field label="IPv4 网关" value={form.gateway4 ?? ""} onChange={(gateway4) => update({ gateway4 })} /><Field label="IPv6 网关" value={form.gateway6 ?? ""} onChange={(gateway6) => update({ gateway6 })} /></div>
	        {form.kind !== "bridge" ? <Field label="MTU" type="number" value={form.mtu} onChange={(mtu) => update({ mtu })} /> : null}
        {form.kind === "bridge" || form.kind === "bond" ? <Field label="成员接口（逗号分隔）" value={form.members} onChange={(members) => update({ members })} /> : null}
        {form.kind === "bridge" ? <Checkbox isSelected={form.vlan_aware} onChange={(vlan_aware) => update({ vlan_aware })}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("VLAN 感知")}</Checkbox.Content></Checkbox> : null}
        {form.kind === "bond" ? <SelectField label="Bond 模式" value={form.bond_mode ?? "active-backup"} onValueChange={(bond_mode) => update({ bond_mode })}>{["balance-rr", "active-backup", "balance-xor", "broadcast", "802.3ad", "balance-tlb", "balance-alb"].map((mode) => <SelectOption key={mode} value={mode}>{mode}</SelectOption>)}</SelectField> : null}
        {form.kind === "vlan" ? <div className="grid gap-3 sm:grid-cols-2"><Field label="上联接口" value={form.vlan_parent ?? ""} required onChange={(vlan_parent) => update({ vlan_parent })} /><Field label="VLAN ID" value={form.vlan_id} type="number" required onChange={(vlan_id) => update({ vlan_id })} /></div> : null}
      </> : null}
    </ActionDialog>
    <ActionDialog open={deleting !== null} title="删除网络接口" description={deleting ? t("将 {name} 标记为待删除，应用网络配置后生效。", { name: deleting.name }) : undefined} error={mutation.error} pending={mutation.pending} destructive confirmLabel="标记为待删除" onClose={close} onSubmit={remove} />
    <ActionDialog open={applying !== null} title="应用网络配置" description="应用后请检查节点连接。" error={mutation.error} pending={mutation.pending} confirmLabel="应用网络配置" onClose={close} onSubmit={apply}>
      <div className="space-y-3 text-sm">{applying?.pending?.changes.map((change) => {
        const before = applying.configuration.interfaces.find((item) => item.name === change.name);
        const fields: Array<[string, string, string]> = [
          ["接口类型", before?.kind ?? "—", change.spec?.kind ?? "—"],
          ["自动启动", before ? t(before.autostart ? "开启" : "关闭") : "—", change.spec ? t(change.spec.autostart ? "开启" : "关闭") : "—"],
          ["IPv4", before?.ipv4_method ?? "—", change.spec?.ipv4_method ?? "—"],
          ["IPv6", before?.ipv6_method ?? "—", change.spec?.ipv6_method ?? "—"],
          ["地址", before?.addresses.join(", ") || "—", change.spec?.addresses.join(", ") || "—"],
          ["IPv4 网关", before?.gateway4 || "—", change.spec?.gateway4 || "—"],
          ["IPv6 网关", before?.gateway6 || "—", change.spec?.gateway6 || "—"],
          ["成员 / 上联", [before?.members.join(", "), before?.vlan_parent].filter(Boolean).join(" · ") || "—", [change.spec?.members.join(", "), change.spec?.vlan_parent].filter(Boolean).join(" · ") || "—"],
          ["MTU", String(before?.mtu || "—"), String(change.spec?.mtu || "—")],
          ["VLAN 感知", before ? t(before.vlan_aware ? "开启" : "关闭") : "—", change.spec ? t(change.spec.vlan_aware ? "开启" : "关闭") : "—"],
          ["VLAN ID", String(before?.vlan_id || "—"), String(change.spec?.vlan_id || "—")],
          ["Bond 模式", before?.bond_mode || "—", change.spec?.bond_mode || "—"],
        ];
        return <section key={change.name} className="rounded-lg border border-separator p-3"><div className="flex justify-between gap-3"><strong className="font-mono">{change.name}</strong><span>{t(!before ? "新增" : change.spec ? "修改" : "删除")}</span></div><dl className="mt-2 space-y-2">{fields.filter(([, oldValue, newValue]) => oldValue !== newValue).map(([label, oldValue, newValue]) => <div key={label} className="grid gap-1 sm:grid-cols-[7rem_1fr_1fr]"><dt className="text-muted">{t(label)}</dt><dd className="break-all"><span className="text-muted">{t("变更前")}： </span>{oldValue}</dd><dd className="break-all font-medium"><span className="font-normal text-muted">{t("变更后")}： </span>{newValue}</dd></div>)}</dl></section>;
      })}</div>
    </ActionDialog>
  </PageCard>;
}
