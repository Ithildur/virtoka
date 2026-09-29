import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Plus } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { Host, HostNetworkMapping, HostResourceOptions, NativeStorageProbe, Network, NetworkSummary, Principal, StorageLocation } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatBytes } from "../components/ui";
import { useAPI, useMutation, usePageAPI, type PageQueryState, type QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";

type NetworkBindingTarget = Pick<Network, "id" | "topology"> | "select";

function eligibleNetworkTargets(targets: HostResourceOptions["networks"], topology: string) {
  return targets.filter((target) => target.active && (topology !== "vlan_trunk" || target.vlan_aware));
}

export function HostNetworkManagement({ host, principal, resources }: {
  host: Host;
  principal: Principal;
  resources: QueryState<HostResourceOptions>;
}) {
  const { t } = useI18n();
  const mappings = useAPI<{ items: HostNetworkMapping[] }>(`/api/v1/hosts/${host.id}/network-mappings`, 15000);
  const [createOpen, setCreateOpen] = useState(false);
  const [bindingTarget, setBindingTarget] = useState<NetworkBindingTarget | null>(null);
  const [unbindTarget, setUnbindTarget] = useState<HostNetworkMapping | null>(null);
  const canWrite = !host.maintenance && (principal.role === "administrator" || principal.role === "operator");
  const targets = resources.data?.networks;
  const items = mappings.data?.items ?? [];
  const loading = mappings.loading || (canWrite && resources.loading);
  const error = mappings.error || (canWrite ? resources.error : null);

  return <PageCard>
    <SectionHeader title="网络映射" action={canWrite ? <div className="flex gap-2"><Button size="sm" variant="ghost" isDisabled={!targets} onPress={() => setBindingTarget("select")}>{t("关联网络")}</Button><Button size="sm" variant="secondary" isDisabled={!targets} onPress={() => setCreateOpen(true)}><Plus className="size-4" />{t("创建网络")}</Button></div> : undefined} />
    <StatePanel loading={loading} error={error} empty={items.length === 0 ? "暂无网络映射" : undefined} onRetry={() => { mappings.reload(); resources.reload(); }} />
    {items.length ? <DataTable label="本机网络映射" minWidth="min-w-[720px]">
      <Table.Header><Table.Column isRowHeader>{t("网络")}</Table.Column><Table.Column>{t("网桥")}</Table.Column><Table.Column>{t("用途")}</Table.Column><Table.Column>VLAN</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
      <Table.Body>{items.map((mapping) => <Table.Row key={mapping.network_id}>
        <Table.Cell><span className="font-medium">{mapping.name}</span></Table.Cell>
        <Table.Cell><span className="font-mono text-xs">{mapping.bridge}</span></Table.Cell>
        <Table.Cell>{t(mapping.kind)}</Table.Cell>
        <Table.Cell>{mapping.vlan_id ?? (mapping.topology === "vlan_trunk" ? t("中继") : "—")}</Table.Cell>
        <Table.Cell>{canWrite ? <div className="flex gap-1 whitespace-nowrap">
          <Button size="sm" variant="ghost" isDisabled={!targets} onPress={() => setBindingTarget({ id: mapping.network_id, topology: mapping.topology })}>{t("映射网桥")}</Button>
          <Button size="sm" variant="ghost" onPress={() => setUnbindTarget(mapping)}>{t("解除关联")}</Button>
        </div> : "—"}</Table.Cell>
      </Table.Row>)}</Table.Body>
    </DataTable> : null}
    {targets ? <>
      <CreateNetworkDialog open={createOpen} host={host} targets={targets} onClose={() => setCreateOpen(false)} onCreated={() => { setCreateOpen(false); mappings.reload(); }} />
      <BindNetworkDialog network={bindingTarget} host={host} targets={targets} onClose={() => setBindingTarget(null)} onSaved={() => { setBindingTarget(null); mappings.reload(); }} />
    </> : null}
    {unbindTarget ? <UnbindNetworkDialog mapping={unbindTarget} host={host} onClose={() => setUnbindTarget(null)} onUnbound={mappings.reload} /> : null}
  </PageCard>;
}

function UnbindNetworkDialog({ mapping, host, onClose, onUnbound }: {
  mapping: HostNetworkMapping;
  host: Host;
  onClose: () => void;
  onUnbound: () => void;
}) {
  const mutation = useMutation();
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run(`/api/v1/networks/${encodeURIComponent(mapping.network_id)}/host-bindings/${host.id}`, { method: "DELETE" });
    if (result) {
      onClose();
      onUnbound();
    }
  };
  return <ActionDialog open title="解除关联" confirmLabel="解除关联" destructive error={mutation.error} pending={mutation.pending} onClose={onClose} onSubmit={submit}>
    <p className="text-sm">{mapping.name} → <code>{mapping.bridge}</code></p>
  </ActionDialog>;
}

function CreateNetworkDialog({ open, host, targets, onClose, onCreated }: {
	open: boolean;
	host: Host;
	targets: HostResourceOptions["networks"];
	onClose: () => void;
	onCreated: () => void;
}) {
	const { t } = useI18n();
	const mutation = useMutation();
	const [name, setName] = useState("");
	const [kind, setKind] = useState("public");
	const [topology, setTopology] = useState("bridge");
	const [targetKey, setTargetKey] = useState("");
	const [vlan, setVLAN] = useState("");
	const [dns, setDNS] = useState("");
	const [migration, setMigration] = useState(true);
	const [metering, setMetering] = useState(true);
	const [countsTowardAllowance, setCountsTowardAllowance] = useState(true);
	const eligibleTargets = eligibleNetworkTargets(targets, topology);
	const selectedTarget = eligibleTargets.find((target) => target.target.bridge_name === targetKey);
	const reset = () => { setName(""); setKind("public"); setTopology("bridge"); setTargetKey(""); setVLAN(""); setDNS(""); setMigration(true); setMetering(true); setCountsTowardAllowance(true); mutation.setError(null); };
	const close = () => { if (mutation.pending) return; reset(); onClose(); };
	const submit = async (event: FormEvent) => {
		event.preventDefault();
		if (!selectedTarget) return;
		const result = await mutation.run("/api/v1/networks", {
			method: "POST",
			body: {
				provider_id: host.provider_id,
				name: name.trim(), kind, topology,
				...(vlan && topology !== "vlan_trunk" ? { vlan_id: Number(vlan) } : {}),
				dns: dns.split(",").map((value) => value.trim()).filter(Boolean),
				counts_toward_allowance: countsTowardAllowance,
				capabilities: { anti_spoofing: true, firewall: true, migration, metering },
				prefixes: [], delegations: [],
				bindings: [{ host_id: host.id, target: selectedTarget.target }],
			},
		});
		if (result) { reset(); onCreated(); }
	};

	return <ActionDialog open={open} title="创建网络" error={mutation.error} pending={mutation.pending} confirmLabel="创建" confirmDisabled={!name.trim() || !selectedTarget || countsTowardAllowance && !metering} onClose={close} onSubmit={submit} dialogClassName="sm:max-w-2xl">
		<div className="grid gap-3 sm:grid-cols-2"><Field label="名称" value={name} required onChange={setName} /><SelectField label="网桥" isRequired placeholder="选择网桥" value={selectedTarget?.target.bridge_name ?? ""} onValueChange={setTargetKey}>{eligibleTargets.map((target) => <SelectOption key={target.target.bridge_name} value={target.target.bridge_name}>{target.name}</SelectOption>)}</SelectField></div>
		<div className="grid gap-3 sm:grid-cols-3"><SelectField label="用途" value={kind} onValueChange={setKind}><SelectOption value="public">{t("public")}</SelectOption><SelectOption value="private">{t("private")}</SelectOption><SelectOption value="management">{t("management")}</SelectOption><SelectOption value="transfer">{t("transfer")}</SelectOption></SelectField><SelectField label="拓扑" value={topology} onValueChange={(value) => { setTopology(value); if (value === "vlan_trunk") setVLAN(""); }}><SelectOption value="bridge">{t("网桥")}</SelectOption>{host.profile === "native_qemu" ? <SelectOption value="routed">{t("路由")}</SelectOption> : null}<SelectOption value="vlan_trunk">{t("VLAN 中继")}</SelectOption></SelectField><Field label="VLAN ID" value={vlan} type="number" disabled={topology === "vlan_trunk"} onChange={setVLAN} /></div>
		<Field label="DNS（逗号分隔）" value={dns} onChange={setDNS} />
		<div className="grid gap-2 rounded-xl border border-separator p-3 sm:grid-cols-3"><Checkbox isSelected={migration} onChange={setMigration}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("迁移")}</Checkbox.Content></Checkbox><Checkbox isSelected={metering} onChange={(value) => { setMetering(value); if (!value) setCountsTowardAllowance(false); }}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("计量")}</Checkbox.Content></Checkbox><Checkbox isSelected={countsTowardAllowance} onChange={(value) => { setCountsTowardAllowance(value); if (value) setMetering(true); }}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("计入流量额度")}</Checkbox.Content></Checkbox></div>
	</ActionDialog>;
}

function BindNetworkDialog({ network, host, targets, onClose, onSaved }: {
	network: NetworkBindingTarget | null;
	host: Host;
	targets: HostResourceOptions["networks"];
	onClose: () => void;
	onSaved: () => void;
}) {
	const { t } = useI18n();
	const mutation = useMutation();
	const selectingNetwork = network === "select";
	const networks = usePageAPI<NetworkSummary>(selectingNetwork ? `/api/v1/networks?host_id=${host.id}&limit=200` : null);
	const availableNetworks = networks.data?.items ?? [];
	const [selectedNetworkID, setSelectedNetworkID] = useState("");
	const selectedNetwork = selectingNetwork ? availableNetworks.find((item) => item.id === selectedNetworkID) : network;
	const networkID = selectedNetwork?.id;
	const [targetKey, setTargetKey] = useState("");
	const eligibleTargets = selectedNetwork ? eligibleNetworkTargets(targets, selectedNetwork.topology) : [];
	const selectedTarget = eligibleTargets.find((target) => target.target.bridge_name === targetKey);
	const close = () => { if (mutation.pending) return; setTargetKey(""); setSelectedNetworkID(""); mutation.setError(null); onClose(); };
	const submit = async (event: FormEvent) => {
		event.preventDefault();
		if (!networkID || !selectedTarget) return;
		const result = await mutation.run(`/api/v1/networks/${encodeURIComponent(networkID)}/host-bindings/${host.id}`, {
			method: "PUT",
			body: { target: selectedTarget.target },
		});
		if (result) { setTargetKey(""); setSelectedNetworkID(""); onSaved(); }
	};
	return <ActionDialog open={network !== null} title={selectingNetwork ? "关联网络" : "映射网桥"} error={mutation.error} pending={mutation.pending} confirmLabel="保存" confirmDisabled={!selectedTarget || !networkID} onClose={close} onSubmit={submit}>
		{selectingNetwork ? <>
			<StatePanel loading={networks.loading} error={networks.error} onRetry={networks.reload} />
			<SelectField label="网络" isRequired isDisabled={availableNetworks.length === 0} placeholder="选择网络" value={selectedNetworkID} onValueChange={setSelectedNetworkID}>
				{availableNetworks.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}
			</SelectField>
			{networks.data?.next_cursor ? <Button size="sm" variant="ghost" isPending={networks.loadingMore} onPress={() => void networks.loadMore()}>{t("加载更多")}</Button> : null}
		</> : null}
		<SelectField label="网桥" isRequired isDisabled={!selectedNetwork} placeholder="选择网桥" value={selectedTarget?.target.bridge_name ?? ""} onValueChange={setTargetKey}>
			{eligibleTargets.map((target) => <SelectOption key={target.target.bridge_name} value={target.target.bridge_name}>{target.name}</SelectOption>)}
		</SelectField>
	</ActionDialog>;
}

export function HostStorageManagement({ host, principal, resources, locations }: {
	host: Host;
	principal: Principal;
	resources: QueryState<HostResourceOptions>;
	locations: PageQueryState<StorageLocation>;
}) {
	const { t } = useI18n();
	const [locationOpen, setLocationOpen] = useState(false);
	const canWrite = !host.maintenance && (principal.role === "administrator" || principal.role === "operator");
	const pveStorages = (resources.data?.storages ?? []).filter((item) => item.provider_kind === "pve" &&
		(item.content.includes("images") || item.content.includes("rootdir")));
	const hostLocations = (locations.data?.items ?? []).filter((item) => item.host_id === host.id);

	return <>
		{host.profile === "pve" ? <PageCard>
			<SectionHeader title="虚拟机磁盘存储" />
			<StatePanel loading={resources.loading} error={resources.error} empty={!resources.loading && pveStorages.length === 0 ? "暂无虚拟机磁盘存储" : undefined} onRetry={resources.reload} />
			{pveStorages.length ? <DataTable label="虚拟机磁盘存储" minWidth="min-w-[820px]"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("容量")}</Table.Column><Table.Column>{t("已用")}</Table.Column><Table.Column>{t("可用")}</Table.Column><Table.Column>{t("范围")}</Table.Column><Table.Column>{t("状态")}</Table.Column></Table.Header><Table.Body>{pveStorages.map((item) => <Table.Row key={item.backend_identity}><Table.Cell><div className="font-medium">{item.name}</div></Table.Cell><Table.Cell>{item.storage_kind}</Table.Cell><Table.Cell>{formatBytes(item.capacity_bytes)}</Table.Cell><Table.Cell>{formatBytes(item.used_bytes)}</Table.Cell><Table.Cell>{formatBytes(item.available_bytes)}</Table.Cell><Table.Cell>{item.shared ? t("PVE 共享存储") : t("当前宿主机")}</Table.Cell><Table.Cell>{item.active && item.enabled ? "-" : <Status value={item.enabled ? "unavailable" : "disabled"} />}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
		</PageCard> : <PageCard>
			<SectionHeader title="存储位置" action={canWrite && principal.role === "administrator" ? <Button size="sm" variant="secondary" onPress={() => setLocationOpen(true)}><Plus className="size-4" />{t("创建存储位置")}</Button> : undefined} />
			<StatePanel loading={locations.loading} error={locations.error} empty={!locations.loading && hostLocations.length === 0 ? "暂无存储位置" : undefined} onRetry={locations.reload} />
			{hostLocations.length ? <DataTable label="宿主机存储位置" minWidth="min-w-[980px]"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("根路径")}</Table.Column><Table.Column>{t("文件系统")}</Table.Column><Table.Column>I/O</Table.Column><Table.Column>{t("容量")}</Table.Column><Table.Column>{t("可用")}</Table.Column><Table.Column>{t("状态")}</Table.Column></Table.Header><Table.Body>{hostLocations.map((item) => <Table.Row key={item.id}><Table.Cell><div className="font-medium">{item.name}</div></Table.Cell><Table.Cell><code className="text-xs">{item.root_path}</code></Table.Cell><Table.Cell>{item.filesystem}</Table.Cell><Table.Cell>{item.qualification.io_engines.join(", ")}</Table.Cell><Table.Cell>{formatBytes(item.capacity_bytes)}</Table.Cell><Table.Cell>{formatBytes(item.available_bytes)}</Table.Cell><Table.Cell>{item.lifecycle !== "active" ? <Status value={item.lifecycle} /> : item.active ? "-" : <Status value="unavailable" />}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
			<PageContinuation hasMore={Boolean(locations.data?.next_cursor)} loading={locations.loadingMore} onLoad={locations.loadMore} />
		</PageCard>}
		{locationOpen ? <CreateLocationDialog host={host} onClose={() => setLocationOpen(false)} onCreated={() => { setLocationOpen(false); locations.reload(); }} /> : null}
	</>;
}

function CreateLocationDialog({ host, onClose, onCreated }: { host: Host; onClose: () => void; onCreated: () => void }) {
	const { t } = useI18n();
	const probeMutation = useMutation();
	const createMutation = useMutation();
	const hostID = String(host.id);
	const [name, setName] = useState("");
	const [rootPath, setRootPath] = useState("");
	const [probed, setProbed] = useState<{ rootPath: string; result: NativeStorageProbe } | null>(null);
	const probe = probed?.rootPath === rootPath ? probed.result : null;
	const submit = async (event: FormEvent) => {
		event.preventDefault();
		if (!probe) {
			const result = await probeMutation.run<NativeStorageProbe>(`/api/v1/hosts/${hostID}/storage-location-probes`, { method: "POST", body: { root_path: rootPath } });
			if (result) setProbed({ rootPath, result });
			return;
		}
		const result = await createMutation.run("/api/v1/storage-locations", { method: "POST", body: { host_id: Number(hostID), name, root_path: rootPath, confirmed_root_path: probe.root_path, confirmed_mount_identity: probe.mount_identity } });
		if (result) onCreated();
	};
	return <ActionDialog open title="创建存储位置" error={probeMutation.error || createMutation.error} pending={probeMutation.pending || createMutation.pending} confirmLabel={probe ? "验证并保存" : "探测路径"} confirmDisabled={!hostID || !name.trim() || !rootPath.trim()} onClose={onClose} onSubmit={submit}>
		<Field label="显示名称" value={name} required onChange={setName} />
		<Field label="绝对根路径" value={rootPath} required onChange={setRootPath} />
		{probe ? <div className="grid gap-2 rounded-xl border border-border bg-surface-subtle p-3 text-sm"><div className="grid gap-1"><span className="text-xs text-muted">{t("规范路径")}</span><code>{probe.root_path}</code></div><div className="grid gap-2 sm:grid-cols-2"><div><span className="text-xs text-muted">{t("文件系统")}</span><p>{probe.filesystem}</p></div><div><span className="text-xs text-muted">{t("设备")}</span><p>{probe.device}</p></div><div><span className="text-xs text-muted">{t("容量")}</span><p>{formatBytes(probe.capacity_bytes)}</p></div><div><span className="text-xs text-muted">{t("可用")}</span><p>{formatBytes(probe.available_bytes)}</p></div></div><div className="grid gap-1"><span className="text-xs text-muted">{t("挂载标识")}</span><code className="break-all text-xs">{probe.mount_identity}</code></div></div> : null}
	</ActionDialog>;
}
