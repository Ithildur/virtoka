import { Button } from "@heroui/react/button";
import { Chip } from "@heroui/react/chip";
import { Link } from "@heroui/react/link";
import { SearchField } from "@heroui/react/search-field";
import { Table } from "@heroui/react/table";
import { Pencil, Plus, RefreshCw } from "lucide-react";
import { useDeferredValue, useMemo, useState, type FormEvent } from "react";

import type { AvailabilityZone, Principal } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { useAreaPath } from "../components/route-area";
import { DataTable, IconButton, PageCard, PageContinuation, StatePanel } from "../components/ui";
import { useMutation, usePageAPI, type PageQueryState } from "../hooks/use-api";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { sortedZones, zoneLabel } from "../lib/availability-zones";

export function AvailabilityZonesView({ principal }: { principal: Principal }) {
	const { t } = useI18n();
	const path = useAreaPath();
	const [params, updateQuery] = useRouteQuery(path("/availability-zones"));
	const search = params.get("q") ?? "";
	const zones = usePageAPI<AvailabilityZone>("/api/v1/availability-zones?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 30_000);
	const canWrite = principal.role === "administrator" || principal.role === "operator";
	return <AvailabilityZoneList zones={zones} canWrite={canWrite} search={search} onSearch={(q) => updateQuery({ q })} />;
}

function AvailabilityZoneList({ zones, canWrite, search, onSearch: setSearch }: {
	zones: PageQueryState<AvailabilityZone>;
	canWrite: boolean;
	search: string;
	onSearch: (value: string) => void;
}) {
	const { t } = useI18n();
	const path = useAreaPath();
	const mutation = useMutation();
	const [dialog, setDialog] = useState<AvailabilityZone | "create" | null>(null);
	const [name, setName] = useState("");
	const items = useMemo(() => sortedZones(zones.data?.items ?? []), [zones.data]);
	const close = () => { setDialog(null); setName(""); mutation.setError(null); };
	const save = async (event: FormEvent) => {
		event.preventDefault();
		if (!dialog) return;
		const creating = dialog === "create";
		const result = await mutation.run<{ availability_zone: AvailabilityZone }>(creating
			? "/api/v1/availability-zones"
			: `/api/v1/availability-zones/${encodeURIComponent(dialog.id)}`, {
			method: creating ? "POST" : "PATCH",
			body: { name: name.trim() },
		});
		if (result) { close(); zones.reload(); }
	};

	return <PageCard className="availability-zone-list">
		<div className="availability-zone-toolbar">
			<SearchField aria-label={t("搜索可用区")} className="availability-zone-search" name="search" value={search} onChange={setSearch}>
				<SearchField.Group><SearchField.SearchIcon /><SearchField.Input autoComplete="off" placeholder={t("搜索可用区") + "…"} /><SearchField.ClearButton /></SearchField.Group>
			</SearchField>
			<IconButton label={t("刷新")} isPending={zones.loading} variant="secondary" onPress={zones.reload}><RefreshCw className="size-4" /></IconButton>
			{canWrite ? <Button className="availability-zone-create" isDisabled={mutation.pending} onPress={() => { setDialog("create"); setName(""); mutation.setError(null); }}><Plus className="size-4" />{t("创建可用区")}</Button> : null}
		</div>
		<StatePanel loading={zones.loading && !zones.data} error={zones.error} empty={!zones.loading && !zones.error && items.length === 0 ? search ? "没有匹配的可用区" : "暂无可用区" : undefined} onRetry={zones.reload} />
		{items.length > 0 ? <DataTable label="可用区清单" minWidth="availability-zone-table min-w-[800px]">
			<Table.Header><Table.Column className="w-24">ID</Table.Column><Table.Column className="w-[30%]" isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("宿主机")}</Table.Column><Table.Column>{t("实例")}</Table.Column><Table.Column>{t("IPv4 网段")}</Table.Column><Table.Column>{t("IPv6 网段")}</Table.Column><Table.Column className="w-24">{t("操作")}</Table.Column></Table.Header>
			<Table.Body>{items.map((zone) => {
				const label = zoneLabel(zone, t);
				const group = new URLSearchParams({ group: zone.id });
				return <Table.Row key={zone.id}>
					<Table.Cell><span className="font-mono text-muted tabular-nums [overflow-wrap:anywhere]">{zone.number ?? "—"}</span></Table.Cell>
					<Table.Cell><span className="flex flex-wrap items-center gap-2.5"><span className="min-w-0 font-semibold [overflow-wrap:anywhere]">{label}</span>{zone.default ? <Chip color="success" size="sm" variant="soft"><Chip.Label>{t("默认")}</Chip.Label></Chip> : null}</span></Table.Cell>
					<Table.Cell><Link className="availability-zone-count" href={path("/hosts?" + group)} aria-label={label + " · " + t("宿主机") + " " + zone.host_count}>{zone.host_count}</Link></Table.Cell>
					<Table.Cell><Link className="availability-zone-count" href={path("/servers?" + group)} aria-label={label + " · " + t("实例") + " " + zone.server_count}>{zone.server_count}</Link></Table.Cell>
					<Table.Cell><Link className="availability-zone-count" href={path("/ip?tab=ipv4&" + group)} aria-label={label + " · " + t("IPv4 网段") + " " + zone.ipv4_group_count}>{zone.ipv4_group_count}</Link></Table.Cell>
					<Table.Cell><Link className="availability-zone-count" href={path("/ip?tab=ipv6&" + group)} aria-label={label + " · " + t("IPv6 网段") + " " + zone.ipv6_group_count}>{zone.ipv6_group_count}</Link></Table.Cell>
					<Table.Cell>{canWrite && !zone.default ? <IconButton label={t("重命名可用区")} size="sm" variant="ghost" onPress={() => { setDialog(zone); setName(zone.name); mutation.setError(null); }}><Pencil className="size-4" /></IconButton> : <span className="text-muted">—</span>}</Table.Cell>
				</Table.Row>;
			})}</Table.Body>
		</DataTable> : null}
		<PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} onLoad={zones.loadMore} />
		<ActionDialog open={dialog !== null} title={dialog === "create" ? "创建可用区" : "重命名可用区"} error={mutation.error} pending={mutation.pending} confirmDisabled={!name.trim() || dialog !== null && dialog !== "create" && name.trim() === dialog.name} confirmLabel={dialog === "create" ? "创建" : "保存"} onClose={close} onSubmit={save}><Field label="名称" value={name} required onChange={setName} /></ActionDialog>
	</PageCard>;
}
