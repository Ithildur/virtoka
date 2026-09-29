import { Chip } from "@heroui/react/chip";
import { Button } from "@heroui/react/button";
import { Table } from "@heroui/react/table";
import { useMemo, useState, type FormEvent } from "react";

import type {
	AvailabilityZone,
	IPGroupSummary,
	NetworkPrefix,
	NetworkSummary,
	Principal,
} from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { useAreaPath } from "../components/route-area";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, PageCard, PageContinuation, PageToolbar, StatePanel } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI, type PageQueryState } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { sortedZones, zoneLabel } from "../lib/availability-zones";

const tabs = ["ipv4", "ipv6"] as const;

export function IPView({ principal }: { principal: Principal }) {
	const { t } = useI18n();
	const [tab, selectTab] = useWorkspaceTab("virtoka.ip.tab", tabs, "ipv4");
	const zones = usePageAPI<AvailabilityZone>("/api/v1/availability-zones?limit=200", 30_000);
	const canWrite = principal.role === "administrator" || principal.role === "operator";
	return <WorkspaceTabs ariaLabel={t("IP")} items={[{ id: "ipv4", label: "IPv4" }, { id: "ipv6", label: "IPv6" }]}
		selectedKey={tab} onSelectionChange={selectTab}>
		<IPGroupList key={tab} family={tab === "ipv4" ? 4 : 6} zones={zones} canWrite={canWrite} onChanged={zones.reload} />
	</WorkspaceTabs>;
}

function IPGroupList({ family, zones, canWrite, onChanged }: {
	family: 4 | 6;
	zones: PageQueryState<AvailabilityZone>;
	canWrite: boolean;
	onChanged: () => void;
}) {
	const { t } = useI18n();
	const moveMutation = useMutation();
	const deleteMutation = useMutation();
	const [deleteTarget, setDeleteTarget] = useState<IPGroupSummary | null>(null);
	const [search, setSearch] = useState("");
	const path = useAreaPath();
	const [params, updateQuery] = useRouteQuery(path("/ip"));
	const zoneFilter = params.get("group") ?? "";
	const setZoneFilter = (group: string) => updateQuery({ group });
	const ipGroups = usePageAPI<IPGroupSummary>(`/api/v1/ip-groups?family=${family}&limit=200&availability_zone_id=${encodeURIComponent(zoneFilter)}&` + listSearchParams(search, t), 30_000);
	const [createOpen, setCreateOpen] = useState(false);
	const [manageTarget, setManageTarget] = useState<IPGroupSummary | null>(null);
	const [shareTarget, setShareTarget] = useState<IPGroupSummary | null>(null);
	const [moveTarget, setMoveTarget] = useState<IPGroupSummary | null>(null);
	const [moveZoneID, setMoveZoneID] = useState("");
	const zoneItems = useMemo(() => sortedZones(zones.data?.items ?? []), [zones.data]);
	const moveTitle = family === 4 ? "迁移 IPv4 网段" : "迁移 IPv6 网段";
	const zoneNames = useMemo(() => new Map(zoneItems.map((zone) => [zone.id, zoneLabel(zone, t)])), [t, zoneItems]);
	const items = ipGroups.data?.items ?? [];
	const reload = () => { ipGroups.reload(); onChanged(); };
	const deletePrefix = async (event: FormEvent) => {
		event.preventDefault();
		if (!deleteTarget) return;
		const result = await deleteMutation.run(`/api/v1/networks/${encodeURIComponent(deleteTarget.network_id)}/prefixes/${encodeURIComponent(deleteTarget.id)}`, { method: "DELETE" });
		if (result) { setDeleteTarget(null); reload(); }
	};
	const closeMove = () => {
		if (moveMutation.pending) return;
		setMoveTarget(null); setMoveZoneID(""); moveMutation.setError(null);
	};
	const move = async (event: FormEvent) => {
		event.preventDefault();
		if (!moveTarget || !moveZoneID) return;
		const result = await moveMutation.run<{ ip_group: NetworkPrefix }>(`/api/v1/ip-groups/${encodeURIComponent(moveTarget.id)}/availability-zone`, {
			method: "PATCH",
			body: { availability_zone_id: moveZoneID },
		});
		if (result) { setMoveTarget(null); setMoveZoneID(""); moveMutation.setError(null); reload(); }
	};

	return <PageCard>
		<PageToolbar search={search} searchLabel={family === 4 ? "搜索 IPv4" : "搜索 IPv6"} pending={moveMutation.pending} onSearch={setSearch} onRefresh={reload} onAction={canWrite ? () => setCreateOpen(true) : undefined} actionLabel={canWrite ? family === 4 ? "导入 IPv4 网段" : "导入 IPv6 网段" : undefined} action={<SelectField aria-label="可用区筛选" className="w-44" value={zoneFilter} onValueChange={setZoneFilter}><SelectOption value="">{t("全部可用区")}</SelectOption>{zoneItems.map((zone) => <SelectOption key={zone.id} value={zone.id}>{zoneLabel(zone, t)}</SelectOption>)}</SelectField>} />
		<StatePanel loading={ipGroups.loading || zones.loading} error={ipGroups.error || zones.error} empty={!ipGroups.loading && items.length === 0 ? family === 4 ? "暂无 IPv4 网段" : "暂无 IPv6 网段" : undefined} onRetry={reload} />
		{items.length > 0 ? <DataTable label={family === 4 ? "IPv4 网段" : "IPv6 网段"} minWidth="min-w-[1120px]">
			<Table.Header><Table.Column isRowHeader>CIDR</Table.Column><Table.Column>{t("网络")}</Table.Column><Table.Column>{t("可用区")}</Table.Column><Table.Column>{t("分配方式")}</Table.Column><Table.Column>{t("网关")}</Table.Column><Table.Column>{t("地址范围 / 保留")}</Table.Column><Table.Column>{t("占用")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
			<Table.Body>{items.map((item) => {
				const delegated = item.allocation_mode === "prefix_delegation";
				const whole24 = item.address_assignment_mode === "whole_24";
				return <Table.Row key={item.id}>
					<Table.Cell><code className="font-medium">{item.prefix}</code></Table.Cell>
					<Table.Cell>{item.networks.map((network) => network.name).join(" · ")}</Table.Cell>
					<Table.Cell><Chip size="sm" variant="soft">{zoneNames.get(item.availability_zone_id) ?? item.availability_zone_id}</Chip></Table.Cell>
					<Table.Cell>{delegated ? t("委派 /{length}", { length: item.delegated_prefix_length ?? "-" }) : whole24 ? t("整段 /24") : t("单个 IP")}</Table.Cell>
					<Table.Cell>{whole24 ? t("每段 .1") : item.gateway || "-"}</Table.Cell>
					<Table.Cell>{delegated ? "-" : `${item.range_count} / ${item.reservation_count}`}</Table.Cell>
					<Table.Cell>{delegated
						? t("{allocated} / {total} 个子网，{available} 个可用", { allocated: item.delegated_prefix_count, total: item.delegated_prefix_capacity ?? "-", available: item.available_delegated_prefix_count ?? "-" })
						: whole24 ? t("{allocated} / {total} 个 /24，{available} 个可用", { allocated: item.allocated_ipv4_24_units ?? 0, total: item.total_ipv4_24_units ?? 0, available: item.available_ipv4_24_units ?? 0 })
						: t("{count} 个 IP", { count: item.assigned_address_count })}</Table.Cell>
					<Table.Cell>{canWrite ? <div className="flex flex-wrap gap-1">
						{delegated
							? <Button size="sm" variant="ghost" onPress={() => setShareTarget(item)}>{t("共享地址池")}</Button>
							: <Button size="sm" variant="ghost" onPress={() => setManageTarget(item)}>{t("管理")}</Button>}
						<Button size="sm" variant="ghost" onPress={() => { setMoveTarget(item); setMoveZoneID(item.availability_zone_id); moveMutation.setError(null); }}>{t("迁移")}</Button>
						<Button size="sm" variant="danger-soft" onPress={() => { setDeleteTarget(item); deleteMutation.setError(null); }}>{t("删除")}</Button>
					</div> : "-"}</Table.Cell>
				</Table.Row>;
			})}</Table.Body>
		</DataTable> : null}
		<PageContinuation hasMore={Boolean(ipGroups.data?.next_cursor)} loading={ipGroups.loadingMore} onLoad={ipGroups.loadMore} />
		<PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} label="加载更多可用区" onLoad={zones.loadMore} />
		{createOpen ? <ImportIPGroupDialog family={family} zoneQuery={zones} onClose={() => setCreateOpen(false)} onCreated={() => { setCreateOpen(false); reload(); }} /> : null}
		{manageTarget ? <ManageIPGroupDialog target={manageTarget} onClose={() => setManageTarget(null)} onSaved={reload} onShare={(target) => { setManageTarget(null); setShareTarget(target); }} /> : null}
		{shareTarget ? <ShareIPGroupDialog target={shareTarget} onClose={() => setShareTarget(null)} onSaved={() => { setShareTarget(null); reload(); }} /> : null}
		<ActionDialog open={deleteTarget !== null} title="删除资源池 CIDR" description={deleteTarget?.prefix} error={deleteMutation.error} pending={deleteMutation.pending} destructive confirmLabel="删除" onClose={() => { setDeleteTarget(null); deleteMutation.setError(null); }} onSubmit={deletePrefix}><p className="text-sm text-muted">{t("仅可删除未使用的地址池。")}</p></ActionDialog>
		<ActionDialog open={moveTarget !== null} title={moveTitle} error={moveMutation.error} pending={moveMutation.pending} confirmDisabled={!moveZoneID || moveZoneID === moveTarget?.availability_zone_id} confirmLabel="迁移" onClose={closeMove} onSubmit={move}><SelectField label="目标可用区" isRequired value={moveZoneID} onValueChange={setMoveZoneID}>{zoneItems.map((zone) => <SelectOption key={zone.id} value={zone.id}>{zoneLabel(zone, t)}</SelectOption>)}</SelectField></ActionDialog>
	</PageCard>;
}

function ImportIPGroupDialog({ family, zoneQuery, onClose, onCreated }: {
	family: 4 | 6;
	zoneQuery: PageQueryState<AvailabilityZone>;
	onClose: () => void;
	onCreated: () => void;
}) {
	const { t } = useI18n();
	const mutation = useMutation();
	const networkQuery = usePageAPI<NetworkSummary>("/api/v1/networks?limit=200");
	const [selectedZoneID, setSelectedZoneID] = useState("");
	const [selectedNetworkID, setSelectedNetworkID] = useState("");
	const [prefix, setPrefix] = useState("");
	const [gateway, setGateway] = useState("");
	const [mode, setMode] = useState<"individual" | "whole_24" | "prefix_delegation">("individual");
	const [delegatedLength, setDelegatedLength] = useState("64");
	const delegated = mode === "prefix_delegation";
	const zones = useMemo(() => sortedZones(zoneQuery.data?.items ?? []), [zoneQuery.data]);
	const activeNetworks = useMemo(() => (networkQuery.data?.items ?? []).filter((network) => network.lifecycle === "active" &&
		(!delegated || network.topology === "routed" && network.provider_kind === "native_qemu")),
	[delegated, networkQuery.data]);
	const zoneID = (zones.find((zone) => zone.id === selectedZoneID) ?? zones.find((zone) => zone.default) ?? zones[0])?.id ?? "";
	const selectedNetwork = activeNetworks.find((network) => network.id === selectedNetworkID) ?? activeNetworks[0];
	const submit = async (event: FormEvent) => {
		event.preventDefault();
		if (disabled || !selectedNetwork) return;
		const base = `/api/v1/networks/${encodeURIComponent(selectedNetwork.id)}`;
		const pool = { availability_zone_id: zoneID, prefix: prefix.trim() };
		const result = await mutation.run(delegated ? `${base}/delegation-prefixes` : `${base}/prefixes`, {
			method: "POST",
			body: delegated ? { ...pool, delegated_prefix_length: childLength }
				: { ...pool, address_assignment_mode: mode, ...(gateway.trim() ? { gateway: gateway.trim() } : {}) },
		});
		if (result) onCreated();
	};
	const parentLength = cidrPrefixLength(prefix, family);
	const childLength = Number(delegatedLength);
	const invalidSubnet = delegated && parentLength !== null && (!Number.isInteger(childLength) || childLength <= parentLength || childLength > 128);
	const invalidWhole24 = mode === "whole_24" && parentLength !== null && (parentLength < 18 || parentLength > 24);
	const prefixError = prefix && parentLength === null ? family === 4 ? "请输入 IPv4 CIDR。" : "请输入 IPv6 CIDR。"
		: invalidWhole24 ? "IPv4 整段地址池需为 /18 至 /24。" : undefined;
	const gatewayError = gateway.trim() ? validateGateway(gateway.trim(), family, prefix, parentLength) : undefined;
	const disabled = !zoneID || !selectedNetwork || parentLength === null || invalidSubnet || invalidWhole24 || Boolean(gatewayError);

	return <ActionDialog open title={family === 4 ? "导入 IPv4 网段" : "导入 IPv6 网段"} error={mutation.error} pending={mutation.pending} confirmDisabled={disabled} confirmLabel="导入" onClose={onClose} onSubmit={submit} dialogClassName="sm:max-w-2xl">
		<StatePanel loading={networkQuery.loading} error={networkQuery.error} onRetry={networkQuery.reload} />
		<SelectField label="分配方式" value={mode} onValueChange={(value) => { setMode(value as typeof mode); setGateway(""); }}>
			<SelectOption value="individual">{t("单个 IP")}</SelectOption>
			{family === 4 ? <SelectOption value="whole_24">{t("整段 /24")}</SelectOption> : <SelectOption value="prefix_delegation">{t("IPv6 前缀委派")}</SelectOption>}
		</SelectField>
		<div className="grid gap-3 sm:grid-cols-2">
			<SelectField label="可用区" isRequired value={zoneID} onValueChange={setSelectedZoneID}>
				{zones.map((zone) => <SelectOption key={zone.id} value={zone.id}>{zoneLabel(zone, t)}</SelectOption>)}
			</SelectField>
			<SelectField label="网络" isRequired isDisabled={activeNetworks.length === 0} placeholder="选择网络" value={selectedNetwork?.id ?? ""} onValueChange={setSelectedNetworkID}>
				{activeNetworks.map((network) => <SelectOption key={network.id} value={network.id}>{network.name}</SelectOption>)}
			</SelectField>
		</div>
		<div className="grid gap-3 sm:grid-cols-2">
			<Field label={delegated ? "父级 CIDR" : "CIDR"} value={prefix} required onChange={setPrefix} error={prefixError} />
			{delegated ? <Field label="分配前缀" value={delegatedLength} type="number" required onChange={setDelegatedLength} error={delegatedLength && invalidSubnet ? "分配前缀必须大于父级前缀，且不超过 128。" : undefined} />
				: <Field label="网关" value={gateway} disabled={mode === "whole_24"} error={gatewayError} onChange={setGateway} />}
		</div>
		<PageContinuation hasMore={Boolean(zoneQuery.data?.next_cursor)} loading={zoneQuery.loadingMore} label="加载更多可用区" onLoad={zoneQuery.loadMore} />
		<PageContinuation hasMore={Boolean(networkQuery.data?.next_cursor)} loading={networkQuery.loadingMore} label="加载更多网络" onLoad={networkQuery.loadMore} />
	</ActionDialog>;
}

function ManageIPGroupDialog({ target, onClose, onSaved, onShare }: {
	target: IPGroupSummary;
	onClose: () => void;
	onSaved: () => void;
	onShare: (group: IPGroupSummary) => void;
}) {
	const { t } = useI18n();
	const path = `/api/v1/networks/${encodeURIComponent(target.network_id)}/prefixes/${encodeURIComponent(target.id)}`;
	const detail = useAPI<NetworkPrefix>(path);
	const mutation = useMutation();
	const [action, setAction] = useState<"all" | "single" | "range" | "reservation">("single");
	const [assignmentMode, setAssignmentMode] = useState(target.address_assignment_mode);
	const [first, setFirst] = useState("");
	const [last, setLast] = useState("");
	const [reason, setReason] = useState("");
	const prefix = detail.data;
	const clear = () => { setFirst(""); setLast(""); setReason(""); };
	const saveAssignmentMode = async () => {
		if (assignmentMode === target.address_assignment_mode) return;
		const result = await mutation.run<{ ip_group: NetworkPrefix }>(`/api/v1/ip-groups/${encodeURIComponent(target.id)}/assignment-mode`, {
			method: "PATCH",
			body: { address_assignment_mode: assignmentMode },
		});
		if (result) { onClose(); onSaved(); }
	};
	const submit = async (event: FormEvent) => {
		event.preventDefault();
		if (!prefix) return;
		const result = await mutation.run(action === "reservation" ? `${path}/reservations` : `${path}/ranges`, {
			method: "POST",
			body: action === "all" ? { all: true } : action === "single" ? { start: first, end: first } : action === "range" ? { start: first, end: last } : { start: first, end: last, reason },
		});
		if (result) { clear(); detail.reload(); onSaved(); }
	};
	const release = async (reservationID: string) => {
		const result = await mutation.run(`${path}/reservations/${encodeURIComponent(reservationID)}`, {
			method: "DELETE",
		});
		if (result) { detail.reload(); onSaved(); }
	};
	const wrongFamily = [first, last].some((address) => address && !validAddress(address, target.family));
	const confirmLabel = action === "all" ? "导入全部地址" : action === "reservation" ? "保留地址" : "导入";
	const disabled = !prefix || action === "single" && !first ||
		action === "range" && (!first || !last) ||
		action === "reservation" && (!first || !last || !reason.trim()) || wrongFamily;

	return <ActionDialog open title={target.family === 4 ? "管理 IPv4 地址" : "管理 IPv6 地址"} error={mutation.error || detail.error} pending={mutation.pending} confirmLabel={confirmLabel} confirmDisabled={disabled} onClose={onClose} onSubmit={submit}>
		<div><Button type="button" size="sm" variant="secondary" onPress={() => onShare(target)}>{t("共享地址池")}</Button></div>
		{target.family === 4 ? <div className="grid gap-2 rounded-xl border border-separator p-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-end">
			<SelectField label="分配方式" value={assignmentMode} onValueChange={(value) => setAssignmentMode(value as typeof assignmentMode)}><SelectOption value="individual">{t("单个 IP")}</SelectOption><SelectOption value="whole_24">{t("整段 /24")}</SelectOption></SelectField>
			<Button type="button" isDisabled={mutation.pending || assignmentMode === target.address_assignment_mode} isPending={mutation.pending} size="sm" variant="secondary" onPress={() => void saveAssignmentMode()}>{t("保存分配方式")}</Button>
		</div> : null}
		{prefix ? <IPGroupFacts prefix={prefix} onRelease={release} /> : null}
		<SelectField label="操作" value={action} onValueChange={(value) => { setAction(value as typeof action); clear(); }}><SelectOption value="single">{t("导入单个 IP")}</SelectOption><SelectOption value="range">{t("导入地址范围")}</SelectOption><SelectOption value="all">{t("导入全部地址")}</SelectOption><SelectOption value="reservation">{t("保留地址")}</SelectOption></SelectField>
		{action === "single" ? <Field label="IP 地址" value={first} required onChange={setFirst} /> : null}
		{action === "reservation" || action === "range" ? <div className="grid gap-3 sm:grid-cols-2"><Field label="起始地址" value={first} required onChange={setFirst} /><Field label="结束地址" value={last} required onChange={setLast} /></div> : null}
		{action === "reservation" ? <Field label="保留原因" value={reason} required onChange={setReason} /> : null}
	</ActionDialog>;
}

function ShareIPGroupDialog({ target, onClose, onSaved }: { target: IPGroupSummary; onClose: () => void; onSaved: () => void }) {
	const { t } = useI18n();
	const networks = usePageAPI<NetworkSummary>("/api/v1/networks?limit=200");
	const [networkID, setNetworkID] = useState("");
	const mutation = useMutation();
	const available = (networks.data?.items ?? []).filter((network) => network.lifecycle === "active" && network.provider_kind === target.provider_kind &&
		(target.allocation_mode !== "prefix_delegation" || network.topology === "routed") && !target.networks.some((member) => member.id === network.id));
	const share = async (event: FormEvent) => {
		event.preventDefault();
		if (!available.some((network) => network.id === networkID)) return;
		const result = await mutation.run(`/api/v1/networks/${encodeURIComponent(networkID)}/prefixes/${encodeURIComponent(target.id)}`, { method: "PUT" });
		if (result) onSaved();
	};
	return <ActionDialog open title="共享地址池" description={target.prefix} error={mutation.error || networks.error} pending={mutation.pending || networks.loading}
		confirmDisabled={!networkID} confirmLabel="关联网络" onClose={onClose} onSubmit={share}>
		<SelectField label="目标网络" isRequired value={networkID} onValueChange={setNetworkID}>
			{available.map((network) => <SelectOption key={network.id} value={network.id}>{network.name} · {network.provider_name}</SelectOption>)}
		</SelectField>
		{!networks.loading && available.length === 0 ? <p className="text-sm text-muted">{t("没有可关联的网络")}</p> : null}
		<PageContinuation hasMore={Boolean(networks.data?.next_cursor)} loading={networks.loadingMore} label="加载更多网络" onLoad={networks.loadMore} />
	</ActionDialog>;
}

function IPGroupFacts({ prefix, onRelease }: { prefix: NetworkPrefix; onRelease: (reservationID: string) => void }) {
	const { t } = useI18n();
	return <div className="grid max-h-64 min-w-0 gap-2 overflow-y-auto wrap-anywhere rounded-xl border border-border p-3 text-sm">
		<div className="flex flex-wrap items-center justify-between gap-2"><code className="font-medium">{prefix.prefix}</code><span className="text-xs text-muted">{prefix.address_assignment_mode === "whole_24" ? t("每段 .1") : prefix.gateway || "-"}</span></div>
		{prefix.ranges.map((range) => <code key={range.id} className="text-xs text-muted">{range.start} - {range.end}</code>)}
		{prefix.reservations.filter((reservation) => !reservation.released_at).map((reservation) => <div key={reservation.id} className="flex items-center justify-between gap-3 border-t border-separator pt-2 text-xs"><span className="text-muted">{reservation.start}{reservation.end !== reservation.start ? ` - ${reservation.end}` : ""} · {reservation.reason}</span>{reservation.created_by !== "system" ? <Button type="button" size="sm" variant="ghost" onPress={() => onRelease(reservation.id)}>{t("释放")}</Button> : null}</div>)}
	</div>;
}

function validAddress(address: string, family: number) {
	if (family === 4) return ipv4Number(address) !== null;
	if (!/^[\da-f:.]+$/i.test(address) || !address.includes(":")) return false;
	try { new URL(`http://[${address}]/`); return true; } catch { return false; }
}

function validateGateway(gateway: string, family: 4 | 6, prefix: string, length: number | null) {
	if (family === 6) return validAddress(gateway, family) ? undefined : "请输入 IPv6 网关地址。";
	const address = ipv4Number(gateway);
	if (address === null) return "请输入 IPv4 网关地址。";
	const network = ipv4Number(prefix.trim().split("/")[0]);
	if (network !== null && length !== null) {
		const size = 2 ** (32 - length);
		if (Math.floor(address / size) !== Math.floor(network / size)) return "网关须在此网段内。";
	}
}

function ipv4Number(value: string) {
	const octets = value.split(".");
	if (octets.length !== 4 || octets.some((octet) => !/^(0|[1-9]\d{0,2})$/.test(octet) || Number(octet) > 255)) return null;
	return octets.reduce((address, octet) => address * 256 + Number(octet), 0);
}

function cidrPrefixLength(cidr: string, family: 4 | 6) {
	const match = /^([^/]+)\/(\d{1,3})$/.exec(cidr.trim());
	if (!match) return null;
	const [, address, bits] = match;
	const length = Number(bits);
	return length <= (family === 4 ? 32 : 128) && validAddress(address, family) ? length : null;
}
