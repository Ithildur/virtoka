import { AlertDialog } from "@heroui/react/alert-dialog";
import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Disclosure } from "@heroui/react/disclosure";
import { Input } from "@heroui/react/input";
import { Label } from "@heroui/react/label";
import { Modal } from "@heroui/react/modal";
import { ProgressBar } from "@heroui/react/progress-bar";
import { Switch } from "@heroui/react/switch";
import { Table } from "@heroui/react/table";
import { TextField } from "@heroui/react/textfield";
import { toast } from "@heroui/react/toast";
import { ActionBar } from "@heroui-pro/react/action-bar";
import { Segment } from "@heroui-pro/react/segment";
import { CheckCircle2, CirclePause, Download, Eye, KeyRound, Pencil, RefreshCw, Wrench, X } from "lucide-react";
import { Fragment, useCallback, useDeferredValue, useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import type { Selection } from "@heroui/react";

import type { Operation } from "../api/portal";
import { adminAPI, ApiError, adminBlob, apiMessage } from "../api/client";
import type { BackendInventory, Bytes, Host, AvailabilityZone, HostHealth, HostLoadAverage, HostMeterStatus, HostNetworkConfiguration, HostNetworkInterface, HostRemovalBlocker, HostResourceOptions, HostSummary, HostVirtualization, MetricSeries, NativeImportPreview, NodePairingWindow, PVEImportPreview, Page, PlanRevisionOption, Principal, QEMUDiskPolicy, QEMUMachineFamily, StorageLocation, SystemSetting, TrafficPolicy, UserOption, VirtualizationDefaults } from "../api/types";
import { percentage } from "../api/quantity";
import { ActionDialog } from "../components/action-dialog";
import { PageHeader } from "../components/app-shell";
import { HostStatus, hostProviderLabel } from "../components/resource-status";
import { Area, Field } from "../components/fields";
import { HostNetworkCard } from "../components/host-network-card";
import { OperationReceipt } from "../components/operation-receipt";
import { MetricCharts } from "../components/metric-charts";
import { HostFirewallPolicyManagement } from "../components/network-policy-management";
import { useKSMPolicyForm } from "../components/ksm-policy";
import { SelectField, SelectOption } from "../components/select-field";
import { TrafficPolicyForm, useHostTrafficPolicyForm } from "../components/traffic-policy-editor";
import { DataTable, Detail, DetailGrid, IconButton, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, Status, formatBytes, formatDate } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { VirtualMachineSettingsForm, useHostVirtualizationDefaultsForm } from "../components/virtualization-defaults-editor";
import { useAPI, useMutation, usePageAPI, type PageQueryState, type QueryState } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n, type Translate } from "../i18n";
import { formatHostGB, formatHostMB, parseHostCapacityLimits, useHostCapacityForm } from "../lib/host-capacity";
import { isTrafficPolicy, isVirtualizationDefaults } from "../lib/host-settings";
import { parseLocalDateTime } from "../lib/timezone";
import { adminPath, navigate } from "../routes";
import { HostNetworkManagement, HostStorageManagement } from "./resource-view";
const hostTabs = ["overview", "storage", "network", "metrics", "instances"] as const;
const hostEnrollmentTabs = ["overview"] as const;
const hostEnrollmentTimeoutMilliseconds = 31 * 60_000;
const hostUsageWindowMilliseconds = 15 * 60_000;

type HostInstallState =
  | { phase: "idle" }
  | { phase: "installing"; startedAt: number }
  | { phase: "failed"; message: string };

type HostResourceUsage = {
	used: Bytes;
	total: Bytes;
	available: Bytes;
};

type HostResourceUsageSegment = {
	label: string;
	amount: Bytes;
};

type HostUsageBarContent = {
	key: "cpu" | "memory" | "storage";
	label: string;
	percentage: number | null;
	output: string;
	primaryDetail: ReactNode;
	secondaryDetail?: ReactNode;
	fillStyle?: CSSProperties;
};

function useLatestHostMetrics(hostID: number, enabled: boolean) {
	const path = useCallback(() => {
		const windowEnd = Date.now();
		const query = new URLSearchParams({
			from: new Date(windowEnd - hostUsageWindowMilliseconds).toISOString(),
			to: new Date(windowEnd + 60_000).toISOString(),
			resolution: "raw",
			max_points: "32",
		});
		return `/api/v1/hosts/${hostID}/metrics?${query}`;
	}, [hostID]);
	return useAPI<MetricSeries>(enabled ? `host:${hostID}:metrics` : null, 60_000, path);
}

function resourceUsage(totalValue: Bytes | undefined, usedValue: Bytes | undefined,
	availableValue?: Bytes): HostResourceUsage | null {
	const total = byteValue(totalValue);
	const used = byteValue(usedValue);
	const available = availableValue === undefined ? total === null || used === null ? null : total - used : byteValue(availableValue);
	if (total === null || used === null || available === null || total <= 0n || used > total || available > total) return null;
	return {
		used: used.toString() as Bytes,
		total: total.toString() as Bytes,
		available: available.toString() as Bytes,
	};
}

function isPVEDiskStorage(storage: HostResourceOptions["storages"][number]) {
	return storage.provider_kind === "pve" && storage.active && storage.enabled &&
		(storage.content.includes("images") || storage.content.includes("rootdir"));
}

function hostStorageUsage(host: Host | null, resources: HostResourceOptions | null) {
	if (!host || !resources) return null;
	const storages = host.profile === "pve" ? resources.storages.filter(isPVEDiskStorage) : resources.storages;
	if (storages.length === 0) return null;
	let total = 0n;
	let used = 0n;
	let available = 0n;
	for (const storage of storages) {
		const capacity = byteValue(storage.capacity_bytes);
		const allocated = byteValue(storage.used_bytes);
		const free = byteValue(storage.available_bytes);
		if (capacity === null || allocated === null || free === null || capacity <= 0n || allocated > capacity || free > capacity) return null;
		total += capacity;
		used += allocated;
		available += free;
	}
	return resourceUsage(total.toString() as Bytes, used.toString() as Bytes, available.toString() as Bytes);
}

function byteValue(value: Bytes | undefined) {
	return value !== undefined && /^\d+$/.test(value) ? BigInt(value) : null;
}

type ImportDialogProps = {
  target: BackendInventory | null;
  availabilityZoneID: string;
  onClose: () => void;
  onImported: () => void;
};

function useImportPlans(zoneID: string, resources: PVEImportPreview["resources"] | undefined, query: string) {
  const params = zoneID && resources ? new URLSearchParams({
    availability_zone_id: zoneID,
    vcpus: String(resources.vcpus),
    memory_bytes: resources.memory_bytes,
    storage_bytes: resources.storage_bytes,
    nics: String(resources.nics),
    q: query,
  }) : null;
  return useAPI<{ items: PlanRevisionOption[] }>(params ? "/api/v1/options/plan-revisions?" + params : null);
}

function ImportDialog({ title, name, owner, plan, error, pending, ready, submitted, onClose, onConfirm, children }: {
  title: string;
  name: string;
  owner?: string;
  plan?: PlanRevisionOption;
  error: string | null;
  pending: boolean;
  ready: boolean;
  submitted: boolean;
  onClose: () => void;
  onConfirm: () => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const [confirming, setConfirming] = useState(false);
  const disabled = !ready || !owner || !plan || submitted || pending;
  return <>
    <ActionDialog open title={title} error={error} pending={pending} confirmLabel={submitted ? "已提交" : "接管"}
      confirmDisabled={disabled} onClose={onClose} onSubmit={(event) => {
        event.preventDefault();
        if (!disabled) setConfirming(true);
      }}>
      {children}
    </ActionDialog>
    <AlertDialog.Backdrop isOpen={confirming} onOpenChange={setConfirming}>
      <AlertDialog.Container>
        <AlertDialog.Dialog className="sm:max-w-md">
          <AlertDialog.Header>
            <AlertDialog.Heading className="wrap-anywhere">{t("确认接管 {name}？", { name })}</AlertDialog.Heading>
          </AlertDialog.Header>
          <AlertDialog.Body>
            <p className="wrap-anywhere text-sm">{t("所有者")} · {owner}</p>
            <p className="wrap-anywhere text-sm">{t("套餐版本")} · {plan?.plan_name} · r{plan?.number}</p>
          </AlertDialog.Body>
          <AlertDialog.Footer>
            <Button autoFocus variant="secondary" onPress={() => setConfirming(false)}>{t("取消")}</Button>
            <Button isDisabled={disabled} onPress={() => { setConfirming(false); onConfirm(); }}>{t("确认接管")}</Button>
          </AlertDialog.Footer>
        </AlertDialog.Dialog>
      </AlertDialog.Container>
    </AlertDialog.Backdrop>
  </>;
}

function PVEImportDialog({ target, availabilityZoneID, onClose, onImported }: ImportDialogProps) {
  const { t } = useI18n();
  const preview = useAPI<PVEImportPreview>(target ? "/api/v1/backend-inventory/" + encodeURIComponent(target.id) + "/import-preview" : null);
  const [ownerSearch, setOwnerSearch] = useState("");
  const [planSearch, setPlanSearch] = useState("");
  const owners = useAPI<{ items: UserOption[] }>(target ? "/api/v1/options/users?q=" + encodeURIComponent(ownerSearch) : null);
  const plans = useImportPlans(availabilityZoneID, preview.data?.resources, planSearch);
  const mutation = useMutation();
  const setMutationError = mutation.setError;
  const [ownerID, setOwnerID] = useState("");
  const [planID, setPlanID] = useState("");
  const [networks, setNetworks] = useState<Record<number, string>>({});
  const [storage, setStorage] = useState<Record<string, string>>({});
  const [operation, setOperation] = useState<Operation["admin"] | null>(null);

  useEffect(() => {
    setOwnerSearch(""); setPlanSearch(""); setOwnerID(""); setPlanID(""); setNetworks({}); setStorage({});
    setOperation(null); setMutationError(null);
  }, [target?.id, setMutationError]);
  useEffect(() => {
    const value = preview.data;
    if (!value) return;
    setNetworks(Object.fromEntries(value.inspection.nics.map((nic) => {
      const options = value.network_options.filter((option) => option.device_index === nic.device_index);
      return [nic.device_index, options.length === 1 ? options[0].network_id : ""];
    })));
    setStorage(Object.fromEntries(value.inspection.disks.map((disk) => {
      const options = value.storage_options.filter((option) => option.device === disk.device);
      return [disk.device, options.length === 1 ? options[0].pool_id : ""];
    })));
  }, [preview.data]);

  const close = () => { if (!mutation.pending) onClose(); };
  const submit = async () => {
    const value = preview.data;
    if (!target || !value) return;
    const result = await mutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/backend-inventory/" + encodeURIComponent(target.id) + "/import",
      { method: "POST", body: {
        owner_id: ownerID, plan_revision_id: planID,
        expected_digest: value.inspection.configuration_digest,
        network_mappings: value.inspection.nics.map((nic) => ({ device_index: nic.device_index, network_id: networks[nic.device_index] })),
        storage_mappings: value.inspection.disks.map((disk) => ({ device: disk.device, pool_id: storage[disk.device] })),
      } },
    );
    if (result) { setOperation(result.operation); onImported(); }
  };
  const missingMapping = Boolean(preview.data && (
    preview.data.inspection.nics.some((nic) => !preview.data!.network_options.some((option) => option.device_index === nic.device_index)) ||
    preview.data.inspection.disks.some((disk) => !preview.data!.storage_options.some((option) => option.device === disk.device))
  ));
  const ready = Boolean(preview.data && ownerID && plans.data?.items.some((plan) => plan.id === planID) && !missingMapping &&
    preview.data.inspection.nics.every((nic) => networks[nic.device_index]) &&
    preview.data.inspection.disks.every((disk) => storage[disk.device]));

  if (!target) return null;
  return <ImportDialog key={target.id} title="接管现有 PVE 实例" name={preview.data?.inspection.name || target.display_name}
    owner={owners.data?.items.find((owner) => owner.id === ownerID)?.email}
    plan={plans.data?.items.find((plan) => plan.id === planID)}
    error={mutation.error || preview.error || owners.error || plans.error} pending={mutation.pending}
    ready={ready} submitted={operation !== null} onClose={close} onConfirm={submit}>
    <StatePanel loading={preview.loading || owners.loading || plans.loading} error={null} />
    {preview.data ? <>
      <DetailGrid><Detail label="实例">{preview.data.inspection.name}</Detail><Detail label="类型">{t(preview.data.candidate.kind)} · VMID {preview.data.candidate.pve.vmid}</Detail><Detail label="宿主机">{preview.data.inspection.node_name}</Detail><Detail label="状态"><Status value={preview.data.inspection.power} /></Detail><Detail label="资源">{preview.data.resources.vcpus} vCPU · {formatBytes(preview.data.resources.memory_bytes)} RAM</Detail><Detail label="存储">{formatBytes(preview.data.resources.storage_bytes)}</Detail></DetailGrid>
      <Field label="搜索所有者" value={ownerSearch} onChange={(value) => { setOwnerSearch(value); setOwnerID(""); }} />
      <SelectField aria-label="所有者" isRequired placeholder="选择所有者" value={ownerID} onValueChange={setOwnerID}>{(owners.data?.items ?? []).map((owner) => <SelectOption key={owner.id} value={owner.id}>{owner.last_name} · {owner.email}</SelectOption>)}</SelectField>
      <Field label="搜索套餐" value={planSearch} onChange={(value) => { setPlanSearch(value); setPlanID(""); }} />
      <SelectField aria-label="套餐版本" isRequired placeholder="选择可容纳当前资源的套餐" value={planID} onValueChange={setPlanID}>{(plans.data?.items ?? []).map((plan) => <SelectOption key={plan.id} value={plan.id}>{plan.plan_name} · r{plan.number}</SelectOption>)}</SelectField>
      <div className="grid gap-3"><p className="text-xs font-medium text-muted">{t("网卡映射")}</p>{preview.data.inspection.nics.map((nic) => { const options = preview.data!.network_options.filter((option) => option.device_index === nic.device_index); return <div key={nic.device_index} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"><div className="rounded-lg border border-border p-3 text-sm"><strong>net{nic.device_index}</strong><p className="mt-1 text-xs text-muted">{nic.bridge}{nic.vlan_id ? ` · VLAN ${nic.vlan_id}` : ""} · {nic.mac}</p></div><SelectField aria-label={`net${nic.device_index} ${t("网络")}`} placeholder="选择精确匹配的网络" value={networks[nic.device_index] ?? ""} onValueChange={(value) => setNetworks((current) => ({ ...current, [nic.device_index]: value }))}>{options.map((option) => <SelectOption key={option.network_id} value={option.network_id}>{option.name} · {t(option.kind)}</SelectOption>)}</SelectField></div>; })}</div>
      <div className="grid gap-3"><p className="text-xs font-medium text-muted">{t("磁盘映射")}</p>{preview.data.inspection.disks.map((disk) => { const options = preview.data!.storage_options.filter((option) => option.device === disk.device); return <div key={disk.device} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"><div className="rounded-lg border border-border p-3 text-sm"><strong>{disk.device}</strong><p className="mt-1 text-xs text-muted">{disk.storage} · {t(disk.role)} · {formatBytes(disk.size_bytes)}</p></div><SelectField aria-label={`${disk.device} ${t("存储池")}`} placeholder="选择精确匹配的存储池" value={storage[disk.device] ?? ""} onValueChange={(value) => setStorage((current) => ({ ...current, [disk.device]: value }))}>{options.map((option) => <SelectOption key={option.pool_id} value={option.pool_id}>{option.name}{option.shared ? ` · ${t("共享")}` : ""}</SelectOption>)}</SelectField></div>; })}</div>
      {missingMapping ? <Alert status="warning"><Alert.Content><Alert.Description>{t("网卡缺少平台网络，或磁盘所在 PVE 存储当前不可用。")}</Alert.Description></Alert.Content></Alert> : null}
      {operation ? <OperationReceipt operation={operation} /> : null}
    </> : null}
  </ImportDialog>;
}

function NativeImportDialog({ target, availabilityZoneID, onClose, onImported }: ImportDialogProps) {
  const { t } = useI18n();
  const preview = useAPI<NativeImportPreview>(target ? "/api/v1/backend-inventory/" + encodeURIComponent(target.id) + "/import-preview" : null);
  const [ownerSearch, setOwnerSearch] = useState("");
  const [planSearch, setPlanSearch] = useState("");
  const owners = useAPI<{ items: UserOption[] }>(target ? "/api/v1/options/users?q=" + encodeURIComponent(ownerSearch) : null);
  const mutation = useMutation();
  const setMutationError = mutation.setError;
  const [name, setName] = useState("");
  const [createdAt, setCreatedAt] = useState("");
  const [ownerID, setOwnerID] = useState("");
  const [planID, setPlanID] = useState("");
  const [networks, setNetworks] = useState<Record<number, string>>({});
  const [diskRoles, setDiskRoles] = useState<Record<string, "system" | "data">>({});
  const [operation, setOperation] = useState<Operation["admin"] | null>(null);
  const plans = useImportPlans(availabilityZoneID, preview.data?.resources, planSearch);

  useEffect(() => {
    setName(""); setCreatedAt(""); setOwnerSearch(""); setPlanSearch("");
    setOwnerID(""); setPlanID(""); setNetworks({}); setDiskRoles({}); setOperation(null);
    setMutationError(null);
  }, [target?.id, setMutationError]);
  useEffect(() => {
    const value = preview.data;
    if (!value) return;
    setName(value.candidate.observation.name);
    setNetworks(Object.fromEntries(value.candidate.observation.nics.map((nic) => {
      const options = value.network_options.filter((option) => option.device_index === nic.device_index);
      return [nic.device_index, options.length === 1 ? options[0].network_id : ""];
    })));
    setDiskRoles(Object.fromEntries(value.candidate.observation.disks.map((disk, index) => [disk.device, index === 0 ? "system" : "data"])));
  }, [preview.data]);

  const close = () => { if (!mutation.pending) onClose(); };
  const submit = async () => {
    const value = preview.data;
    if (!target || !value || !createdAt) return;
    const createdAtValue = parseLocalDateTime(createdAt);
    if (Number.isNaN(createdAtValue.valueOf())) return;
    const result = await mutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/backend-inventory/" + encodeURIComponent(target.id) + "/import",
      { method: "POST", body: {
        candidate_id: value.candidate.id, name, created_at: createdAtValue.toISOString(),
        owner_id: ownerID, plan_revision_id: planID,
        network_mappings: value.candidate.observation.nics.map((nic) => ({
          device_index: nic.device_index, network_id: networks[nic.device_index],
        })),
        disk_mappings: value.candidate.observation.disks.map((disk) => ({ device: disk.device, role: diskRoles[disk.device] })),
      } },
    );
    if (result) { setOperation(result.operation); onImported(); }
  };
  const observation = preview.data?.candidate.observation;
  const missingMapping = Boolean(observation && (
    observation.nics.some((nic) => nic.source_kind !== "bridge" || !preview.data!.network_options.some((option) => option.device_index === nic.device_index)) ||
    observation.disks.some((disk) => disk.source_kind !== "file" || !disk.location_id || !disk.object_path || !disk.capacity_bytes || !["qcow2", "raw"].includes(disk.format ?? ""))
  ));
  const systemDisks = Object.values(diskRoles).filter((role) => role === "system").length;
  const blockedAllowanceNICs = observation?.nics.filter((nic) => {
    const selected = preview.data?.network_options.find((option) =>
      option.device_index === nic.device_index && option.network_id === networks[nic.device_index]);
    return selected?.counts_toward_allowance && nic.meter.state === "blocked";
  }) ?? [];
  const ready = Boolean(observation && name && createdAt && ownerID && plans.data?.items.some((plan) => plan.id === planID) && !missingMapping &&
    systemDisks === 1 && observation.nics.every((nic) => networks[nic.device_index]) &&
    observation.disks.every((disk) => diskRoles[disk.device]));

  if (!target) return null;
  return <ImportDialog key={target.id} title="接管现有 Native 实例" name={name}
    owner={owners.data?.items.find((owner) => owner.id === ownerID)?.email}
    plan={plans.data?.items.find((plan) => plan.id === planID)}
    error={mutation.error || preview.error || owners.error || plans.error} pending={mutation.pending}
    ready={ready} submitted={operation !== null} onClose={close} onConfirm={submit}>
    <StatePanel loading={preview.loading || owners.loading || plans.loading} error={null} />
    {preview.data ? <>
      <DetailGrid><Detail label="实例">{observation?.name}</Detail><Detail label="类型">{t("native_qemu")}</Detail><Detail label="状态"><Status value={observation?.power ?? "unknown"} /></Detail><Detail label="管理级别"><Status value={target?.management_level ?? "unknown"} /></Detail><Detail label="资源">{preview.data.resources.vcpus} vCPU · {formatBytes(preview.data.resources.memory_bytes)} {t("内存")}</Detail><Detail label="存储">{formatBytes(preview.data.resources.storage_bytes)}</Detail><Detail label="源配置表达式"><Status value={observation?.source_expression.state ?? "source_expression_unavailable"} /></Detail></DetailGrid>
      <Field label="平台实例名称" value={name} required onChange={setName} />
      <Field label="虚拟机创建时间" type="datetime-local" value={createdAt} required onChange={setCreatedAt} />
      <Field label="搜索所有者" value={ownerSearch} onChange={(value) => { setOwnerSearch(value); setOwnerID(""); }} />
      <SelectField aria-label="所有者" isRequired placeholder="选择所有者" value={ownerID} onValueChange={setOwnerID}>{(owners.data?.items ?? []).map((owner) => <SelectOption key={owner.id} value={owner.id}>{owner.last_name} · {owner.email}</SelectOption>)}</SelectField>
      <Field label="搜索套餐" value={planSearch} onChange={(value) => { setPlanSearch(value); setPlanID(""); }} />
      <SelectField aria-label="套餐版本" isRequired placeholder="选择套餐" value={planID} onValueChange={setPlanID}>{(plans.data?.items ?? []).map((plan) => <SelectOption key={plan.id} value={plan.id}>{plan.plan_name} · r{plan.number}</SelectOption>)}</SelectField>
      <div className="grid gap-3"><p className="text-xs font-medium text-muted">{t("网卡映射")}</p>{observation?.nics.map((nic) => { const options = preview.data!.network_options.filter((option) => option.device_index === nic.device_index); return <div key={nic.device_index} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"><div className="rounded-lg border border-border p-3 text-sm"><strong>net{nic.device_index}</strong><p className="mt-1 text-xs text-muted">{nic.bridge || nic.source_kind}{nic.vlan_id ? ` · VLAN ${nic.vlan_id}` : ""} · {nic.mac}</p><p className="mt-1 text-xs text-muted">{t("流量计量")} · <Status value={nic.meter.state} /></p></div><SelectField aria-label={`net${nic.device_index} ${t("网络")}`} placeholder="选择精确匹配的网络" value={networks[nic.device_index] ?? ""} onValueChange={(value) => setNetworks((current) => ({ ...current, [nic.device_index]: value }))}>{options.map((option) => <SelectOption key={option.network_id} value={option.network_id}>{option.name} · {t(option.kind)}</SelectOption>)}</SelectField></div>; })}</div>
      <div className="grid gap-3"><p className="text-xs font-medium text-muted">{t("磁盘角色")}</p>{observation?.disks.map((disk) => <div key={disk.device} className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"><div className="rounded-lg border border-border p-3 text-sm"><strong>{disk.device}</strong><p className="mt-1 break-all text-xs text-muted">{disk.object_path || disk.source_kind} · {formatBytes(disk.capacity_bytes)}</p></div><SelectField aria-label={`${disk.device} ${t("磁盘角色")}`} value={diskRoles[disk.device] ?? "data"} onValueChange={(value) => setDiskRoles((current) => ({ ...current, [disk.device]: value as "system" | "data" }))}><SelectOption value="system">{t("系统盘")}</SelectOption><SelectOption value="data">{t("数据盘")}</SelectOption></SelectField></div>)}</div>
      {(observation?.media?.length ?? 0) > 0 ? <div className="grid gap-3"><p className="text-xs font-medium text-muted">{t("已挂载媒体")}</p>{observation!.media!.map((media) => <div key={`${media.bus}:${media.device}`} className="rounded-lg border border-border p-3 text-sm"><strong>{media.device}</strong><p className="mt-1 break-all text-xs text-muted">{media.bus} · {media.object_path || t("上游资源")}</p></div>)}</div> : null}
      {missingMapping ? <Alert status="warning"><Alert.Content><Alert.Description>{t("补齐磁盘或网卡映射后重试。")}</Alert.Description></Alert.Content></Alert> : null}
      {systemDisks !== 1 ? <Alert status="warning"><Alert.Content><Alert.Description>{t("请选择一块系统盘。")}</Alert.Description></Alert.Content></Alert> : null}
      {blockedAllowanceNICs.length > 0 ? <Alert status="warning"><Alert.Content><Alert.Description>{t("{count} 张网卡缺少有效计量点。计量恢复前，普通用户无法访问实例。", { count: blockedAllowanceNICs.length })}</Alert.Description></Alert.Content></Alert> : null}
      {observation?.observed.security.artifact_only ? <Alert status="warning"><Alert.Content><Alert.Description>{t("接管后仅支持运行操作。")}</Alert.Description></Alert.Content></Alert> : null}
      {operation ? <OperationReceipt operation={operation} /> : null}
    </> : null}
  </ImportDialog>;
}

function NodePairingCard({ host, onChanged }: { host: Host; onChanged: () => void }) {
	const { t } = useI18n();
	const repair = host.lifecycle !== "pending";
	const status = useAPI<{ pairing: NodePairingWindow | null }>("/api/v1/hosts/" + host.id + "/pairing", 5000);
	const mutation = useMutation();
	const setMutationError = mutation.setError;
	const [architecture, setArchitecture] = useState<"amd64" | "arm64">(
		host.architecture === "arm64" ? "arm64" : "amd64",
	);
	const [allowExperimentalARM64, setAllowExperimentalARM64] = useState(false);
	const [issuedCode, setIssuedCode] = useState<{ code: string; expiresAt: string } | null>(null);
	const [downloading, setDownloading] = useState(false);
	const [downloadError, setDownloadError] = useState<string | null>(null);
	const [now, setNow] = useState(Date.now());
	const pairingResult = useRef<HTMLDivElement>(null);
	const reported = status.data?.pairing;
	const expiresAt = reported?.expires_at;
	const pairing = reported && Date.parse(reported.expires_at) > now ? reported : null;
	const code = pairing && issuedCode?.expiresAt === pairing.expires_at ? issuedCode.code : undefined;

	useEffect(() => {
		setArchitecture(host.architecture === "arm64" ? "arm64" : "amd64");
		setAllowExperimentalARM64(false);
		setIssuedCode(null);
		setDownloadError(null);
		setMutationError(null);
	}, [host.architecture, host.id, setMutationError]);
	useEffect(() => {
		if (status.data?.pairing === null) setIssuedCode(null);
	}, [status.data]);
	useEffect(() => {
		if (!expiresAt) return;
		setNow(Date.now());
		const timer = window.setInterval(() => setNow(Date.now()), 1000);
		return () => window.clearInterval(timer);
	}, [expiresAt]);
	useEffect(() => {
		if (!code) return;
		const frame = window.requestAnimationFrame(() => pairingResult.current?.focus());
		return () => window.cancelAnimationFrame(frame);
	}, [code]);

	const options = repair ? {} : {
		architecture,
		allow_experimental_arm64: host.profile === "native_qemu" && architecture === "arm64" && allowExperimentalARM64,
	};
	const busy = mutation.pending || downloading;

	const start = async () => {
		setDownloadError(null);
		const result = await mutation.run<{ pairing: NodePairingWindow & { code: string } }>("/api/v1/hosts/" + host.id + "/pairing", {
			method: "POST",
			body: options,
		});
		if (result) {
			setIssuedCode({ code: result.pairing.code, expiresAt: result.pairing.expires_at });
			status.reload();
		}
	};
	const cancel = async () => {
		const cancelled = await mutation.runVoid("/api/v1/hosts/" + host.id + "/pairing", { method: "DELETE" });
		if (cancelled) {
			setIssuedCode(null);
			status.reload();
			onChanged();
		}
	};
	const download = async () => {
		setDownloading(true);
		setDownloadError(null);
		setMutationError(null);
		try {
			const blob = await adminBlob("/api/v1/hosts/" + host.id + "/manual-package", {
				method: "POST",
				body: options,
				timeoutMilliseconds: 5 * 60_000,
			});
			const url = URL.createObjectURL(blob);
			const link = document.createElement("a");
			link.href = url;
			link.download = `virtoka-node-host-${host.id}-${architecture}.tar.gz`;
			document.body.append(link);
			link.click();
			link.remove();
			window.setTimeout(() => URL.revokeObjectURL(url), 0);
		} catch (cause) {
			setDownloadError(apiMessage(cause));
		} finally {
			setDownloading(false);
		}
	};

	return <PageCard>
			<SectionHeader
				title={repair ? "重新连接节点" : "手动安装"}
				description={repair ? "节点无法连接 Panel 时使用。" : "目标机无法通过 SSH 接入时使用。"}
			/>
			<div className="grid gap-4 p-4 pt-2">
				<StatePanel loading={status.loading && !status.data} error={status.error} onRetry={status.reload} />
				<StatePanel loading={false} error={mutation.error} />
				<StatePanel loading={false} error={downloadError} onRetry={() => void download()} />
				{!repair && !pairing ? <p className="text-sm text-muted">{t("在目标机安装节点代理后生成配对码。")}</p> : null}
			{!repair ? <div className="grid items-start gap-3 sm:grid-cols-2">
				<SelectField label="架构" value={architecture} onValueChange={(value) => {
					setArchitecture(value as typeof architecture);
					setAllowExperimentalARM64(false);
				}}><SelectOption value="amd64">{t("AMD64")}</SelectOption><SelectOption value="arm64">{t("ARM64")}</SelectOption></SelectField>
				{host.profile === "native_qemu" && architecture === "arm64" ? <Checkbox isSelected={allowExperimentalARM64} onChange={setAllowExperimentalARM64}>
					<Checkbox.Content className="items-start gap-2 text-sm"><Checkbox.Control className="mt-0.5"><Checkbox.Indicator /></Checkbox.Control><span>{t("确认使用实验性 ARM64 Native 支持")}</span></Checkbox.Content>
				</Checkbox> : null}
			</div> : null}
			{pairing ? <div ref={pairingResult} aria-live="polite" className="grid gap-3 rounded-xl bg-surface-secondary p-4 focus-visible:outline-2 focus-visible:outline-accent" tabIndex={-1}>
				<div className="flex flex-wrap items-start justify-between gap-3">
					<div className="min-w-0">
						<p className="text-xs font-medium text-muted">{t(code ? "配对码" : "配对已开启")}</p>
						{code ? <p aria-label={t("Node 配对码")} className="mt-2 break-all font-mono text-2xl font-semibold tracking-[0.14em] tabular-nums sm:text-3xl">{code}</p> : <p className="mt-1 text-sm text-muted">{t("配对码只显示一次；取消后可重新开启。")}</p>}
						<p className="mt-2 text-xs text-muted">{t("剩余时间：{time}", { time: formatPairingRemaining(pairing.expires_at, now) })}</p>
					</div>
					<Button isDisabled={busy} size="sm" variant="danger-soft" onPress={() => void cancel()}>{t("取消配对")}</Button>
				</div>
				{repair ? <code className="break-all rounded-lg bg-surface px-3 py-2 text-xs">sudo virtoka-node-cli pairing repair --panel-origin {window.location.origin}</code> : null}
			</div> : <div className="flex flex-wrap gap-2">
				{!repair ? <Button isDisabled={busy} isPending={downloading} variant="secondary" onPress={() => void download()}><Download className="size-4" />{t("下载安装包")}</Button> : null}
				<Button isDisabled={busy || status.loading || (!repair && host.profile === "native_qemu" && architecture === "arm64" && !allowExperimentalARM64)} isPending={mutation.pending} onPress={() => void start()}><KeyRound className="size-4" />{t(repair ? "重新连接" : "生成配对码")}</Button>
			</div>}
		</div>
	</PageCard>;
}

function NodePairingDisclosure({ host, label, onChanged }: { host: Host; label: string; onChanged: () => void }) {
	const { t } = useI18n();
	const [expanded, setExpanded] = useState(false);
	useEffect(() => setExpanded(false), [host.id]);
	return <Disclosure isExpanded={expanded} onExpandedChange={setExpanded}>
		<Disclosure.Heading>
			<Button className="justify-between" slot="trigger" size="sm" variant="ghost">
				{t(label)}
				<Disclosure.Indicator />
			</Button>
		</Disclosure.Heading>
		<Disclosure.Content>
			<Disclosure.Body className="pt-2">{expanded ? <NodePairingCard host={host} onChanged={onChanged} /> : null}</Disclosure.Body>
		</Disclosure.Content>
	</Disclosure>;
}

function formatPairingRemaining(expiresAt: string, now: number) {
	const seconds = Math.max(0, Math.ceil((new Date(expiresAt).valueOf() - now) / 1000));
	return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

type HostBatchAction = "enable" | "disable" | "enter-maintenance" | "exit-maintenance";

type HostBatchResult = {
	host_id: number;
	host?: HostSummary;
	error_code?: string;
};

export function HostsView({ principal }: { principal: Principal }) {
	const { t } = useI18n();
	const [params, updateQuery] = useRouteQuery(adminPath("/hosts"));
	const search = params.get("q") ?? "";
	const zoneFilter = params.get("group") ?? "";
	const setSearch = (q: string) => updateQuery({ q });
	const listQuery = listSearchParams(useDeferredValue(search.trim()), t);
	listQuery.set("limit", "200");
	if (zoneFilter) listQuery.set("availability_zone_id", zoneFilter);
	const query = usePageAPI<HostSummary>("/api/v1/hosts?" + listQuery, 15000);
	const zones = usePageAPI<AvailabilityZone>("/api/v1/availability-zones?limit=200", 30000);
	const mutation = useMutation();
	const zoneMutation = useMutation();
	const endpointMutation = useMutation();
	const batchMutation = useMutation();
	const [open, setOpen] = useState(false);
	const [name, setName] = useState("");
	const [address, setAddress] = useState("");
	const [port, setPort] = useState("22");
	const [providerProfile, setProviderProfile] = useState<HostSummary["provider_profile"]>("pve");
	const [zoneID, setZoneID] = useState("");
	const [enrollmentMethod, setEnrollmentMethod] = useState<"ssh" | "manual">("ssh");
	const filters = JSON.stringify([search, zoneFilter]);
	const [selection, setSelection] = useState({ filters, ids: new Set<string>() });
	const selected = selection.filters === filters ? selection.ids : new Set<string>();
	if (selection.filters !== filters) setSelection({ filters, ids: selected });
	const setSelected = (ids: Set<string>) => setSelection({ filters, ids });
	const [batchAction, setBatchAction] = useState<HostBatchAction | null>(null);
	const [batchResult, setBatchResult] = useState<HostBatchResult[] | null>(null);
	const [movingHost, setMovingHost] = useState<HostSummary | null>(null);
	const [moveZoneID, setMoveZoneID] = useState("");
	const [editingEndpoint, setEditingEndpoint] = useState<HostSummary | null>(null);
	const [endpointAddress, setEndpointAddress] = useState("");
	const [endpointPort, setEndpointPort] = useState("22");
	const zoneItems = useMemo(() => [...(zones.data?.items ?? [])]
		.sort((left, right) => Number(right.default) - Number(left.default) || left.name.localeCompare(right.name)), [zones.data]);
	const items = query.data?.items ?? [];
	const canWrite = principal.role === "administrator" || principal.role === "operator";

	useEffect(() => {
		if (zoneID || zoneItems.length === 0) return;
		setZoneID((zoneItems.find((zone) => zone.default) ?? zoneItems[0]).id);
	}, [zoneID, zoneItems]);

	const create = async (event: FormEvent) => {
		event.preventDefault();
		const result = await mutation.run<{ host: HostSummary }>("/api/v1/hosts", { method: "POST", body: {
			name, provider_profile: providerProfile, availability_zone_id: zoneID,
			ssh_address: enrollmentMethod === "ssh" ? address.trim() : "",
			ssh_port: enrollmentMethod === "ssh" ? Number(port) : 0,
		} });
		if (result) { setOpen(false); setName(""); setAddress(""); setPort("22"); setEnrollmentMethod("ssh"); navigate(adminPath("/hosts/" + result.host.id)); }
	};
	const moveHost = async (event: FormEvent) => {
		event.preventDefault();
		if (!movingHost || !moveZoneID) return;
		const result = await zoneMutation.run<{ host: HostSummary }>(`/api/v1/hosts/${movingHost.id}/availability-zone`, {
			method: "PATCH", body: { availability_zone_id: moveZoneID },
		});
		if (result) {
			setMovingHost(null);
			setMoveZoneID("");
			query.reload();
			zones.reload();
		}
	};
	const openEndpointEditor = (host: HostSummary) => {
		setEditingEndpoint(host);
		setEndpointAddress(host.ssh_address);
		setEndpointPort(String(host.ssh_port || 22));
		endpointMutation.setError(null);
	};
	const changeEndpoint = async (event: FormEvent) => {
		event.preventDefault();
		if (!editingEndpoint) return;
		const result = await endpointMutation.run<{ host: HostSummary }>(`/api/v1/hosts/${editingEndpoint.id}/management-endpoint`, {
			method: "PATCH",
			body: { ssh_address: endpointAddress.trim(), ssh_port: Number(endpointPort) },
		});
		if (result) {
			setEditingEndpoint(null);
			setEndpointAddress("");
			setEndpointPort("22");
			query.reload();
		}
	};
	const changeSelection = (keys: Selection) => {
		const next = keys === "all"
			? items.filter((host) => host.lifecycle === "enrolled").slice(0, 50).map((host) => String(host.id))
			: [...keys].map(String).slice(0, 50);
		setSelected(new Set(next));
	};
	const disabledSelection = items.filter((host) => host.lifecycle !== "enrolled" ||
		selected.size >= 50 && !selected.has(String(host.id))).map((host) => String(host.id));
	const openBatch = (action: HostBatchAction) => {
		setBatchAction(action);
		setBatchResult(null);
		batchMutation.setError(null);
	};
	const submitBatch = async (event: FormEvent) => {
		event.preventDefault();
		if (!batchAction || selected.size === 0) return;
		const result = await batchMutation.run<{ items: HostBatchResult[] }>("/api/v1/host-batches/" + batchAction, {
			method: "POST",
			body: { host_ids: [...selected].map(Number) },
		});
		if (result) {
			setBatchResult(result.items);
			query.reload();
			zones.reload();
		}
	};
	const closeBatch = () => {
		if (batchMutation.pending) return;
		if (batchResult?.every((result) => !result.error_code)) setSelected(new Set());
		setBatchAction(null);
		setBatchResult(null);
		batchMutation.setError(null);
	};

	return <div className="grid min-w-0 gap-3">
		<PageCard>
			<PageToolbar search={search} searchLabel="搜索宿主机" pending={mutation.pending} onSearch={setSearch} onRefresh={query.reload} onAction={canWrite ? () => setOpen(true) : undefined} actionLabel={canWrite ? "接入宿主机" : undefined} action={<SelectField aria-label="可用区筛选" className="w-44 max-w-full" value={zoneFilter} onValueChange={(group) => updateQuery({ group })}><SelectOption value="">{t("全部可用区")}</SelectOption>{zoneItems.map((zone) => <SelectOption key={zone.id} value={zone.id}>{zone.default ? t("默认可用区") : zone.name}</SelectOption>)}</SelectField>} />
			<StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无宿主机" : undefined} onRetry={query.reload} />
			{items.length > 0 ? <DataTable label="宿主机清单" minWidth="min-w-[1040px]" selectedKeys={canWrite ? selected : undefined} disabledKeys={disabledSelection} onSelectionChange={canWrite ? changeSelection : undefined}>
				<Table.Header>
					{canWrite ? <Table.Column className="pe-0"><Checkbox aria-label={t("选择当前列表")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}
					<Table.Column className="w-20">ID</Table.Column>
					<Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("可用区")}</Table.Column><Table.Column>{t("接入类型")}</Table.Column><Table.Column>{t("管理地址")}</Table.Column><Table.Column>{t("版本")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("最近在线")}</Table.Column>
				</Table.Header>
				<Table.Body>{items.map((item) => <Table.Row id={String(item.id)} key={item.id}>
					{canWrite ? <Table.Cell className="pe-0"><Checkbox aria-label={t("选择 {name}", { name: item.name })} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
					<Table.Cell className="tabular-nums text-muted">{item.id}</Table.Cell>
					<Table.Cell><a className="font-medium text-accent" href={adminPath("/hosts/" + item.id)}>{item.name}</a></Table.Cell>
					<Table.Cell><span className="inline-flex items-center gap-1.5"><span>{item.availability_zone_id === "availability_zone_default" ? t("默认可用区") : item.availability_zone_name}</span>{canWrite ? <IconButton label={t("更改可用区")} size="sm" variant="ghost" onPress={() => { setMovingHost(item); setMoveZoneID(item.availability_zone_id); zoneMutation.setError(null); }}><Pencil className="size-3.5" /></IconButton> : null}</span></Table.Cell>
					<Table.Cell>{t(hostProviderLabel(item.provider_profile))}</Table.Cell>
					<Table.Cell><span className="inline-flex items-center gap-1.5"><span>{item.ssh_address ? <span className="font-mono text-xs">{item.ssh_address}:{item.ssh_port}</span> : <span className="text-sm text-muted">{t("仅主动出站")}</span>}</span>{canWrite ? <IconButton label={t("更改管理地址")} size="sm" variant="ghost" onPress={() => openEndpointEditor(item)}><Pencil className="size-3.5" /></IconButton> : null}</span></Table.Cell>
					<Table.Cell>{item.version || "-"}</Table.Cell>
					<Table.Cell><HostStatus host={item} /></Table.Cell><Table.Cell>{formatDate(item.last_heartbeat_at)}</Table.Cell>
				</Table.Row>)}</Table.Body>
			</DataTable> : null}
			<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
		</PageCard>

		<ActionBar aria-label={t("宿主机批量操作")} isOpen={canWrite && selected.size > 0}>
			<ActionBar.Prefix><span className="hidden text-sm font-medium sm:inline">{t("已选择 {count} 台宿主机", { count: selected.size })}</span></ActionBar.Prefix>
			<ActionBar.Content>
				<Button aria-label={t("启用")} size="sm" variant="secondary" onPress={() => openBatch("enable")}><CheckCircle2 className="size-4" /><span className="hidden sm:inline">{t("启用")}</span></Button>
				<Button aria-label={t("禁用")} size="sm" variant="secondary" onPress={() => openBatch("disable")}><CirclePause className="size-4" /><span className="hidden sm:inline">{t("禁用")}</span></Button>
				<Button aria-label={t("进入维护")} size="sm" variant="secondary" onPress={() => openBatch("enter-maintenance")}><Wrench className="size-4" /><span className="hidden sm:inline">{t("进入维护")}</span></Button>
				<Button aria-label={t("退出维护")} size="sm" variant="secondary" onPress={() => openBatch("exit-maintenance")}><CheckCircle2 className="size-4" /><span className="hidden sm:inline">{t("退出维护")}</span></Button>
			</ActionBar.Content>
			<ActionBar.Suffix><IconButton label={t("清除选择")} size="sm" variant="ghost" onPress={() => setSelected(new Set())}><X className="size-4" /></IconButton></ActionBar.Suffix>
		</ActionBar>

		<ActionDialog open={open} title="接入宿主机" error={mutation.error || zones.error} pending={mutation.pending} confirmDisabled={!name.trim() || !zoneID || (enrollmentMethod === "ssh" && !address.trim())} confirmLabel="开始接入" onClose={() => { setOpen(false); setEnrollmentMethod("ssh"); setProviderProfile("pve"); mutation.setError(null); }} onSubmit={create}>
			<Field label="显示名称" value={name} required onChange={setName} />
			<SelectField label="可用区" isRequired placeholder="选择可用区" value={zoneID} onValueChange={setZoneID}>{zoneItems.map((zone) => <SelectOption key={zone.id} value={zone.id}>{availabilityZoneLabel(zone, t)}</SelectOption>)}</SelectField>
			<PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} label="加载更多可用区" onLoad={zones.loadMore} />
			<SelectField label="接入方式" value={enrollmentMethod} onValueChange={(value) => setEnrollmentMethod(value as typeof enrollmentMethod)}><SelectOption value="ssh">{t("SSH（推荐）")}</SelectOption><SelectOption value="manual">{t("手动安装包")}</SelectOption></SelectField>
			{enrollmentMethod === "ssh" ? <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_110px]"><Field label="SSH 地址" value={address} required onChange={setAddress} /><Field label="端口" value={port} type="number" required onChange={setPort} /></div> : null}
			<div className="grid gap-2">
				<span className="text-sm font-medium">{t("接入类型")}</span>
				<Segment aria-label={t("接入类型")} className="w-full" selectedKey={providerProfile} onSelectionChange={(key) => setProviderProfile(String(key) as HostSummary["provider_profile"])}>
					<Segment.Item className="min-w-0 flex-1" id="pve">PVE</Segment.Item>
					<Segment.Item className="min-w-0 flex-1 whitespace-nowrap" id="native_qemu">Native QEMU</Segment.Item>
					<Segment.Item className="min-w-0 flex-1 whitespace-nowrap" id="virtfusion">{t("VF 兼容")}</Segment.Item>
				</Segment>
			</div>
		</ActionDialog>
		<ActionDialog open={movingHost !== null} title="更改可用区" error={zoneMutation.error} pending={zoneMutation.pending} confirmDisabled={!moveZoneID || moveZoneID === movingHost?.availability_zone_id} confirmLabel="更改" onClose={() => { setMovingHost(null); setMoveZoneID(""); zoneMutation.setError(null); }} onSubmit={moveHost}><SelectField label="可用区" isRequired value={moveZoneID} onValueChange={setMoveZoneID}>{zoneItems.map((zone) => <SelectOption key={zone.id} value={zone.id}>{availabilityZoneLabel(zone, t)}</SelectOption>)}</SelectField><PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} label="加载更多可用区" onLoad={zones.loadMore} /></ActionDialog>
		<ActionDialog open={editingEndpoint !== null} title="更改管理地址" error={endpointMutation.error} pending={endpointMutation.pending} confirmDisabled={!endpointAddress.trim() || !Number.isInteger(Number(endpointPort)) || Number(endpointPort) < 1 || Number(endpointPort) > 65535 || endpointAddress.trim() === editingEndpoint?.ssh_address && Number(endpointPort) === editingEndpoint.ssh_port} confirmLabel="更改" onClose={() => { setEditingEndpoint(null); setEndpointAddress(""); setEndpointPort("22"); endpointMutation.setError(null); }} onSubmit={changeEndpoint}><div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_110px]"><Field label="SSH 地址" value={endpointAddress} required onChange={setEndpointAddress} /><Field label="端口" value={endpointPort} type="number" required step={1} onChange={setEndpointPort} /></div></ActionDialog>
		<ActionDialog open={batchAction !== null} title={hostBatchTitle(batchAction)} error={batchMutation.error} pending={batchMutation.pending} confirmDisabled={batchResult !== null} confirmLabel={batchResult ? "已完成" : hostBatchConfirmLabel(batchAction)} onClose={closeBatch} onSubmit={submitBatch}>
			{batchResult ? <div className="grid gap-2">{batchResult.map((result) => <div className="flex items-center justify-between gap-3 rounded-lg border border-border p-3 text-sm" key={result.host_id}><span className="min-w-0 truncate">{items.find((host) => host.id === result.host_id)?.name || t("宿主机")}</span><div className="flex min-w-0 flex-col items-end gap-1"><Status value={result.error_code ? "failed" : "succeeded"} />{result.error_code ? <span className="text-xs text-danger [overflow-wrap:anywhere]">{t(result.error_code)}</span> : null}</div></div>)}</div> : <p className="text-sm text-muted">{t("已选择 {count} 台宿主机", { count: selected.size })}</p>}
		</ActionDialog>
	</div>;
}

function availabilityZoneLabel(zone: AvailabilityZone, t: ReturnType<typeof useI18n>["t"]) {
	return zone.default ? t("默认可用区") : zone.name;
}

function hostBatchTitle(action: HostBatchAction | null) {
	switch (action) {
	case "enable": return "批量启用";
	case "disable": return "批量禁用";
	case "enter-maintenance": return "批量进入维护模式";
	case "exit-maintenance": return "批量退出维护模式";
	default: return "批量操作宿主机";
	}
}

function hostBatchConfirmLabel(action: HostBatchAction | null) {
	if (action === "disable") return "禁用";
	if (action === "enable") return "启用";
	if (action === "enter-maintenance") return "进入维护";
	if (action === "exit-maintenance") return "退出维护";
	return "确认";
}

function validGuestTimezone(value: string) {
	if (!value.trim() || value.trim() === "Local") return false;
	try { new Intl.DateTimeFormat("en", { timeZone: value.trim() }); return true; } catch { return false; }
}

export function HostView({ id, principal }: { id: number; principal: Principal }) {
  const { t } = useI18n();
  const hostPath = `/api/v1/hosts/${id}`;
  const query = useAPI<Host & { guest_timezone: string }>(hostPath, 15000);
  const host = query.data;
  const enrolled = host?.lifecycle === "enrolled";
  const visibleHostTabs = host && !enrolled ? hostEnrollmentTabs : hostTabs;
  const [tab, selectTab] = useWorkspaceTab("virtoka.host.tab", visibleHostTabs, "overview");
  const overview = enrolled && tab === "overview";
  const storage = enrolled && tab === "storage";
  const network = enrolled && tab === "network";
  const pve = host?.profile === "pve";
  const settings = useAPI<{ settings: SystemSetting[] }>(overview || network ? "/api/v1/hosts/settings" : null, 30_000);
  const health = useAPI<HostHealth>(enrolled ? hostPath + "/health" : null, 10000);
	const virtualization = useAPI<HostVirtualization>(enrolled ? "/api/v1/hosts/" + id + "/virtualization" : null, 15000);
	const resources = useAPI<HostResourceOptions>(overview || network || (storage && pve) ? "/api/v1/hosts/" + id + "/resource-options" : null, 15000);
	const networkConfigurationPath = hostPath + "/network-configuration";
	const networkConfiguration = useAPI<HostNetworkConfiguration>(network ? networkConfigurationPath : null, 5_000);
	const networkInterfaces = useAPI<Page<HostNetworkInterface>>(network ? hostPath + "/network-interfaces" : null, 15_000);
  const meter = useAPI<HostMeterStatus>(enrolled && tab === "metrics" ? "/api/v1/hosts/" + id + "/meter" : null, 10000);
  const blockers = useAPI<{ blockers: Array<HostRemovalBlocker & { operations?: Array<{ id: string; type: string; state: string }> }> }>(overview && principal.role === "administrator" ? "/api/v1/hosts/" + id + "/removal-blockers" : null, 15000);
  const mutation = useMutation();
  const [removalPending, setRemovalPending] = useState(false);
  const [removalError, setRemovalError] = useState<string | null>(null);
  const [confirmOffline, setConfirmOffline] = useState(false);
  const renameMutation = useMutation();
  const endpointMutation = useMutation();
  const capacityMutation = useMutation();
  const virtualizationMutation = useMutation();
  const trafficMutation = useMutation();
  const ksmMutation = useMutation();
  const setMutationError = mutation.setError;
  const setRenameError = renameMutation.setError;
  const setEndpointError = endpointMutation.setError;
  const setCapacityError = capacityMutation.setError;
  const setVirtualizationError = virtualizationMutation.setError;
  const setTrafficError = trafficMutation.setError;
  const setKSMError = ksmMutation.setError;
  const [installState, setInstallState] = useState<HostInstallState>({ phase: "idle" });
  const [installElapsedSeconds, setInstallElapsedSeconds] = useState(0);
  const installController = useRef<AbortController | null>(null);
  const [removeOpen, setRemoveOpen] = useState(false);
  const [renameOpen, setRenameOpen] = useState(false);
  const [hostName, setHostName] = useState("");
  const [endpointOpen, setEndpointOpen] = useState(false);
  const [endpointAddress, setEndpointAddress] = useState("");
  const [endpointPort, setEndpointPort] = useState("22");
  const [submitted, setSubmitted] = useState<Operation["admin"] | null>(null);
	const [guestTimezone, setGuestTimezone] = useState<{ hostID: number; base: string; value: string } | null>(null);
	const [importTarget, setImportTarget] = useState<BackendInventory | null>(null);
	const [importQueue, setImportQueue] = useState<BackendInventory[]>([]);
  const [password, setPassword] = useState("");
  const [privateKey, setPrivateKey] = useState("");
  const [authentication, setAuthentication] = useState<"password" | "private-key">("password");
	const [allowExperimentalARM64, setAllowExperimentalARM64] = useState(false);
	const hostGuestTimezone = host?.guest_timezone;
	useEffect(() => {
		if (!hostGuestTimezone) return;
		setGuestTimezone((current) => !current || current.hostID !== id || current.base === current.value ? { hostID: id, base: hostGuestTimezone, value: hostGuestTimezone } : current);
	}, [hostGuestTimezone, id]);
	const virtualizationSetting = settings.data?.settings.find((setting) => setting.key === "virtualization_defaults");
	const trafficSetting = settings.data?.settings.find((setting) => setting.key === "traffic_policy_defaults");
	const ksmSetting = settings.data?.settings.find((setting) => setting.key === "ksm_enabled");
	const virtualizationDefaults: VirtualizationDefaults | null = virtualizationSetting && isVirtualizationDefaults(virtualizationSetting.value) ? virtualizationSetting.value : null;
	const trafficPolicy: TrafficPolicy | null = trafficSetting && isTrafficPolicy(trafficSetting.value) ? trafficSetting.value : null;
	const globalKSMEnabled = typeof ksmSetting?.value === "boolean" ? ksmSetting.value : null;
	const settingsValid = overview ? virtualizationDefaults !== null && globalKSMEnabled !== null : trafficPolicy !== null;
	const settingsError = settings.error
		? t("读取全局宿主机设置失败：{error}", { error: settings.error })
		: !settings.loading && !settingsValid ? t("全局宿主机设置无效") : null;
	const settingsStatus = <StatePanel loading={settings.loading && !settings.data} error={settingsError} onRetry={settings.reload} />;
	const physicalCapacity = virtualization.data?.capacity;
	const awaitingHealth = !health.data && (!health.error || health.errorCode === "not_found");
	const syncing = Boolean(enrolled && host?.connected && (awaitingHealth || virtualization.data && !physicalCapacity));
	useEffect(() => {
		if (!syncing) return;
		const key = toast.info(t("同步数据中"), { timeout: 0 });
		return () => toast.close(key);
	}, [id, syncing, t]);
  const virtualizationForm = useHostVirtualizationDefaultsForm(
    "host:" + id,
    host?.virtualization_overrides ?? null,
    host?.virtualization_defaults_revision ?? null,
    virtualizationDefaults,
  );
  const capacityForm = useHostCapacityForm(
    "host:" + id,
    host?.capacity_limits ?? null,
    host?.capacity_policy_revision ?? null,
  );
  const trafficForm = useHostTrafficPolicyForm(
    "host:" + id,
    host?.traffic_policy_overrides ?? null,
    host?.traffic_policy_revision ?? null,
    trafficPolicy,
  );
  const ksmForm = useKSMPolicyForm(
    "host:" + id,
    host ? host.ksm.override === null ? "global" : host.ksm.override ? "enabled" : "disabled" : null,
    host?.ksm.revision ?? null,
  );
	const latestMetrics = useLatestHostMetrics(id, overview);
	const storageLocations = usePageAPI<StorageLocation>((overview || storage) && host?.profile === "native_qemu" ? `/api/v1/storage-locations?host_id=${id}&limit=200` : null, 30_000);
	const latestHostMetric = latestMetrics.data?.points.at(-1)?.average;
	const memoryUsage = resourceUsage(physicalCapacity?.physical_memory_bytes, latestHostMetric?.memory_used_bytes);
	const storageUsage = hostStorageUsage(host ?? null, resources.data);
	const configuredStorage = host?.profile === "pve"
		? (resources.data?.storages ?? []).filter(isPVEDiskStorage)
			.map((storage) => `${storage.name} · ${formatHostGB(storage.capacity_bytes)}`)
		: (storageLocations.data?.items ?? [])
			.filter((location) => location.host_id === host?.id && location.lifecycle === "active")
			.map((location) => `${location.root_path} · ${formatHostGB(location.capacity_bytes)}`);
	const physicalStorageLabel = configuredStorage.length > 0
		? configuredStorage.join("；")
		: resources.error || storageLocations.error ? t("读取失败")
			: resources.loading || storageLocations.loading ? t("正在读取")
				: t(host?.profile === "pve" ? "暂无可用存储" : "尚未配置");
	const inventory = usePageAPI<BackendInventory>(query.data?.lifecycle === "enrolled" && tab === "instances" ? "/api/v1/hosts/" + id + "/inventory?limit=200" : null, 15000);
  const installPending = installState.phase === "installing";
  const installError = installState.phase === "failed" ? installState.message : null;
  useEffect(() => {
    setPassword("");
    setPrivateKey("");
    setAllowExperimentalARM64(false);
  }, [host?.ssh_address, host?.ssh_port, host?.provider_profile, host?.host_key_state]);
  useEffect(() => {
    if (installState.phase !== "installing") return;
    const update = () => setInstallElapsedSeconds(Math.floor((Date.now() - installState.startedAt) / 1000));
    update();
    const timer = window.setInterval(update, 1000);
    return () => window.clearInterval(timer);
  }, [installState]);
  useEffect(() => () => installController.current?.abort(), []);
  useEffect(() => {
    installController.current?.abort();
    installController.current = null;
    setInstallState({ phase: "idle" });
    setInstallElapsedSeconds(0);
    setRemoveOpen(false);
    setRenameOpen(false);
    setHostName("");
    setEndpointOpen(false);
    setEndpointAddress("");
    setEndpointPort("22");
    setPassword("");
    setPrivateKey("");
		setAuthentication("password");
		setAllowExperimentalARM64(false);
		setImportTarget(null);
		setImportQueue([]);
    setMutationError(null);
    setRenameError(null);
    setEndpointError(null);
    setCapacityError(null);
    setVirtualizationError(null);
    setTrafficError(null);
    setKSMError(null);
  }, [id, setCapacityError, setEndpointError, setKSMError, setMutationError, setRenameError, setTrafficError, setVirtualizationError]);
	const canWrite = principal.role === "administrator" || principal.role === "operator";
	const hostWritable = canWrite && !host?.maintenance;
	const openRename = () => {
		if (!host || host.lifecycle === "removed") return;
		setHostName(host.name);
		renameMutation.setError(null);
		setRenameOpen(true);
	};
	const renameHost = async (event: FormEvent) => {
		event.preventDefault();
		if (!host || host.lifecycle === "removed") return;
		const result = await renameMutation.run<{ host: HostSummary }>(`/api/v1/hosts/${host.id}`, {
			method: "PATCH",
			body: { name: hostName.trim() },
		});
		if (result) {
			setRenameOpen(false);
			query.reload();
		}
	};
		const openEndpointEditor = () => {
		if (!host || host.lifecycle !== "enrolled") return;
		setEndpointAddress(host.ssh_address);
		setEndpointPort(String(host.ssh_port || 22));
		endpointMutation.setError(null);
		setEndpointOpen(true);
	};
	const changeEndpoint = async (event: FormEvent) => {
		event.preventDefault();
		if (!host || host.lifecycle !== "enrolled") return;
		const result = await endpointMutation.run<{ host: Host }>(`/api/v1/hosts/${host.id}/management-endpoint`, {
			method: "PATCH",
			body: { ssh_address: endpointAddress.trim(), ssh_port: Number(endpointPort) },
		});
		if (result) {
			setEndpointOpen(false);
			query.reload();
		}
	};
	const openImport = (item: BackendInventory) => {
		setImportQueue([]);
		setImportTarget(item);
	};
	const openImportBatch = (items: BackendInventory[]) => {
		setImportTarget(items[0] ?? null);
		setImportQueue(items.slice(1));
	};
	const closeImport = () => {
		setImportTarget(importQueue[0] ?? null);
		setImportQueue((current) => current.slice(1));
	};
	const refreshHost = async (includeNetwork: boolean) => {
		const refreshed = await mutation.run<HostHealth>(hostPath + "/refresh", { method: "POST", body: { network: includeNetwork } });
		if (!refreshed) return;
		health.replaceData(refreshed);
		query.reload();
		resources.reload();
		meter.reload();
		if (includeNetwork) {
			networkConfiguration.reload();
			networkInterfaces.reload();
		}
	};
	const setMaintenance = async (maintenance: boolean) => {
		const result = await mutation.run<Host>("/api/v1/hosts/" + id + "/maintenance", {
			method: "PATCH",
			body: { maintenance },
		});
		if (result) {
			query.reload();
			blockers.reload();
		}
	};
	const probeHostKey = () => mutation.run<{ host: Host }>(hostPath + "/enrollment/host-key/probe", { method: "POST", body: {} });
	const probe = async () => {
		if (await probeHostKey()) query.reload();
	};
	const confirmHostKey = async () => {
		if (!host?.pending_host_key_fingerprint) return;
		const result = await mutation.run<{ host: Host }>("/api/v1/hosts/" + id + "/enrollment/host-key/confirm", {
			method: "POST",
			body: { fingerprint: host.pending_host_key_fingerprint },
		});
		if (result) {
			query.reload();
		}
	};
  const clearInstallCredentials = () => {
    setInstallState({ phase: "idle" });
    setInstallElapsedSeconds(0);
    setPassword("");
    setPrivateKey("");
    setAllowExperimentalARM64(false);
  };
  const changeEnrollment = async (profile: Host["provider_profile"], address: string, port: number) => {
    const changed = await mutation.run<{ host: Host }>(`/api/v1/hosts/${id}/enrollment`, {
      method: "PATCH",
      body: { provider_profile: profile, ssh_address: address, ssh_port: port },
    });
    if (!changed) return;
    await probeHostKey();
    query.reload();
  };
  const install = async (event: FormEvent) => {
    event.preventDefault();
    if (installPending || host?.host_key_state !== "confirmed" || !canWrite || (!password && !privateKey.trim())) return;
    installController.current?.abort();
    const controller = new AbortController();
    installController.current = controller;
    setInstallElapsedSeconds(0);
    setInstallState({ phase: "installing", startedAt: Date.now() });
    const request = adminAPI<{ host: Host }>("/api/v1/hosts/" + id + "/enrollment/install", {
      method: "POST",
      body: {
        password,
        private_key: privateKey,
        allow_experimental_arm64: host?.profile === "native_qemu" && allowExperimentalARM64,
      },
      signal: controller.signal,
      timeoutMilliseconds: hostEnrollmentTimeoutMilliseconds,
    });
    setPassword("");
    setPrivateKey("");
    try {
      await request;
      if (controller.signal.aborted) return;
      setAllowExperimentalARM64(false);
      setInstallState({ phase: "idle" });
      query.reload();
      health.reload();
      virtualization.reload();
      resources.reload();
      latestMetrics.reload();
    } catch (cause) {
      if (!controller.signal.aborted) {
        setInstallState({ phase: "failed", message: hostInstallError(cause, t) });
      }
    } finally {
      if (installController.current === controller) installController.current = null;
    }
  };
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (host?.lifecycle === "enrolled" && !host.connected && !confirmOffline) {
      setConfirmOffline(true);
      return;
    }
    setRemovalPending(true);
    setRemovalError(null);
    try {
      const result = await adminAPI<Operation["admin"]>("/api/v1/hosts/" + id + "/remove", {
        method: "POST", body: { confirm_offline: confirmOffline },
      });
      setRemoveOpen(false);
      setConfirmOffline(false);
      if (result.state === "succeeded") {
        navigate(adminPath("/hosts"));
        return;
      }
      setSubmitted(result);
      query.reload();
      blockers.reload();
    } catch (cause) {
      if (cause instanceof ApiError && cause.code === "host_offline_confirmation_required") {
        setConfirmOffline(true);
      } else {
        setRemovalError(apiMessage(cause));
		blockers.reload();
      }
    } finally {
      setRemovalPending(false);
    }
  };
	const updateVirtualizationSettings = async (event: FormEvent<HTMLFormElement>) => {
		event.preventDefault();
		if (!host || !virtualizationForm.draft || virtualizationForm.expectedRevision === null || virtualizationForm.stale ||
			!ksmForm.draft || ksmForm.expectedRevision === null || ksmForm.stale ||
			!capacityForm.draft || capacityForm.expectedRevision === null || capacityForm.stale) return;
		if (guestTimezone && !validGuestTimezone(guestTimezone.value)) return;
		const capacityLimits = parseHostCapacityLimits(capacityForm.draft.vcpus, capacityForm.draft.memoryMB, capacityForm.draft.storageGB);
		if (capacityForm.dirty && !capacityLimits) {
			capacityMutation.setError(t("容量上限必须是 0 或正整数，内存单位为 MB，存储单位为 GB。"));
			return;
		}
		const result = await virtualizationMutation.run<Host & { guest_timezone: string }>("/api/v1/hosts/" + id + "/settings", {
			method: "PATCH",
			body: {
				...(capacityForm.dirty ? { capacity: { expected_revision: capacityForm.expectedRevision, limits: capacityLimits } } : {}),
				...(virtualizationForm.dirty ? { virtualization: { expected_revision: virtualizationForm.expectedRevision, overrides: virtualizationForm.draft } } : {}),
				...(ksmForm.dirty ? { ksm: { expected_revision: ksmForm.expectedRevision, override: ksmForm.draft === "global" ? null : ksmForm.draft === "enabled" } } : {}),
				...(guestTimezone && guestTimezone.value !== guestTimezone.base ? { timezone: { expected: guestTimezone.base, value: guestTimezone.value.trim() } } : {}),
			},
		});
		if (result) {
			capacityForm.commit(result.capacity_limits, result.capacity_policy_revision);
			virtualizationForm.commit(result.virtualization_overrides, result.virtualization_defaults_revision);
			ksmForm.commit(result.ksm.override === null ? "global" : result.ksm.override ? "enabled" : "disabled", result.ksm.revision);
			setGuestTimezone({ hostID: id, base: result.guest_timezone, value: result.guest_timezone });
			health.reload(); query.reload();
		}
	};
	const updateTrafficPolicy = async (event: FormEvent<HTMLFormElement>) => {
		event.preventDefault();
		if (!host || !trafficForm.draft || trafficForm.expectedRevision === null || trafficForm.stale) return;
		const result = await trafficMutation.run<Host>("/api/v1/hosts/" + id + "/traffic-policy", {
			method: "PATCH",
			body: { expected_revision: trafficForm.expectedRevision, overrides: trafficForm.draft },
		});
		if (result) {
			trafficForm.commit(result.traffic_policy_overrides, result.traffic_policy_revision);
			query.reload();
		}
	};
	const selectedMachineFamily = virtualizationForm.value?.qemu.machine_family;
	const selectedNativeMachines = virtualization.data?.profile === "native_qemu" && selectedMachineFamily
		? (virtualization.data.native?.machines ?? []).filter((machine) => qemuMachineFamily(machine.machine) === selectedMachineFamily)
		: [];
	const defaultCPUTypes = virtualization.data?.profile === "pve"
		? virtualization.data.pve?.cpu_types ?? []
		: selectedNativeMachines.flatMap((machine) => machine.cpu_types);
	const machineFamilies: QEMUMachineFamily[] = virtualization.data?.profile === "pve"
		? ["q35", "i440fx"]
		: [...new Set((virtualization.data?.profile === "native_qemu" ? virtualization.data.native?.machines ?? [] : []).map((machine) => qemuMachineFamily(machine.machine)).filter((family): family is QEMUMachineFamily => Boolean(family)))];
	const diskBuses: QEMUDiskPolicy["bus"][] = virtualization.data?.profile === "native_qemu"
		? [...new Set(selectedNativeMachines.flatMap((machine) => machine.disk_buses).filter((bus): bus is QEMUDiskPolicy["bus"] => bus === "virtio" || bus === "scsi" || bus === "sata"))]
		: ["virtio", "scsi", "sata"];
	const ioThreadSupported = virtualization.data?.profile !== "native_qemu" || selectedNativeMachines.some((machine) => machine.io_threads);
	const ksmSettings = host?.lifecycle === "enrolled" && ksmForm.draft && globalKSMEnabled !== null ? {
		value: ksmForm.draft,
		globalEnabled: globalKSMEnabled,
		effectiveEnabled: host.ksm.enabled,
		actual: health.data?.ksm,
		onChange: ksmForm.setDraft,
	} : undefined;
	const capacitySettings = host?.lifecycle === "enrolled" && capacityForm.draft ? {
		value: capacityForm.draft,
		logicalCPUs: physicalCapacity ? String(physicalCapacity.physical_vcpus) : t("尚未探测"),
		physicalMemory: physicalCapacity ? formatHostMB(physicalCapacity.physical_memory_bytes) : t("尚未探测"),
		zfsARC: physicalCapacity?.zfs_arc ? {
			size: formatHostMB(physicalCapacity.zfs_arc.size_bytes),
			maximum: formatHostMB(physicalCapacity.zfs_arc.max_bytes),
		} : undefined,
		physicalStorage: physicalStorageLabel,
		onChange: capacityForm.setDraft,
	} : undefined;
	const removalReady = Boolean(host && (host.lifecycle === "pending" || host.lifecycle === "enrolled"));
	let hostActions: ReactNode;
	if (enrolled && canWrite) {
		hostActions = <div className="flex flex-wrap items-center gap-2">
			<Button isDisabled={host.maintenance || mutation.pending} size="sm" variant="secondary" onPress={() => void refreshHost(false)}><RefreshCw className="size-4" />{t("刷新状态")}</Button>
			<Button isDisabled={host.maintenance || mutation.pending} size="sm" variant="secondary" onPress={() => void refreshHost(true)}><RefreshCw className="size-4" />{t("重新探测网络")}</Button>
				<Switch aria-label={t("维护模式")} isDisabled={mutation.pending} isSelected={host.maintenance} size="sm" onChange={(maintenance) => void setMaintenance(maintenance)}>
				<Switch.Content><Switch.Control><Switch.Thumb /></Switch.Control>{t("维护模式")}</Switch.Content>
			</Switch>
		</div>;
	} else if (host?.lifecycle === "pending" && principal.role === "administrator") {
		hostActions = <Button isDisabled={mutation.pending || removalPending} size="sm" variant="danger-soft" onPress={() => setRemoveOpen(true)}>{t("取消接入")}</Button>;
  }
	const pageError = query.error || mutation.error;
	const retryPageError = query.error
		? query.reload
		: host?.lifecycle === "pending" && host.host_key_state === "unprobed"
			? probe
			: () => {
				mutation.setError(null);
				query.reload();
			};
  return (
    <div className="grid gap-4">
	      <PageHeader
	        title={host?.name ?? t("宿主机详情")}
	        titleAction={host && host.lifecycle !== "removed" && canWrite ? <IconButton label={t("重命名宿主机")} size="sm" variant="ghost" onPress={openRename}><Pencil className="size-4" /></IconButton> : undefined}
	        action={hostActions}
	      />
      {pageError ? <StatePanel loading={false} error={pageError} onRetry={retryPageError} /> : null}
      {enrolled ? <PageCard>
        <HostGeneralDetails host={host} virtualization={virtualization.data ?? undefined} onEditEndpoint={canWrite ? openEndpointEditor : undefined} />
        {virtualization.error ? <StatePanel loading={false} error={virtualization.error} onRetry={virtualization.reload} /> : null}
      </PageCard> : null}
      {submitted ? <OperationReceipt className="min-w-0" operation={submitted} onDismiss={() => setSubmitted(null)} /> : null}
      <WorkspaceTabs ariaLabel={t("宿主机详情")} items={visibleHostTabs.map((item) => ({ id: item, label: t(hostTabLabel(item)) }))} selectedKey={tab} onSelectionChange={selectTab}>
		{tab === "overview" ? <>
		{host?.lifecycle === "enrolled" ? <HostResourceUsageCard
			cpuBasisPoints={latestHostMetric?.cpu_basis_points}
			loadAverage={health.data?.load_average}
			loadPlaceholder={health.loading ? t("正在读取") : "-"}
			memory={memoryUsage}
			memoryPlaceholder={latestMetrics.loading || virtualization.loading ? t("正在读取") : t("暂无用量数据")}
			zfsARC={physicalCapacity?.zfs_arc?.size_bytes}
			storage={storageUsage}
			storagePlaceholder={resources.loading || (!pve && storageLocations.loading)
				? t("正在读取") : configuredStorage.length === 0
					? t(pve ? "暂无可用存储" : "尚未配置") : t("暂无用量数据")}
		/> : null}
		{host?.lifecycle === "pending" && host.ssh_address ? <SSHEnrollmentCard key={JSON.stringify([host.id, host.ssh_address, host.ssh_port, host.provider_profile])} host={host} canWrite={canWrite} pending={mutation.pending} installing={installPending} onProbe={probe} onConfirm={() => void confirmHostKey()} onSave={changeEnrollment} onEdit={clearInstallCredentials}>
          {!installPending ? <form aria-label={t("节点安装凭据")} className="grid gap-4" onSubmit={install}>
            {installError ? <Alert className="whitespace-pre-line" role="alert" status="danger"><Alert.Indicator /><Alert.Content><Alert.Description>{installError}</Alert.Description></Alert.Content></Alert> : null}
            <div className="grid gap-2">
              <span className="text-sm font-medium">{t("认证方式")}</span>
              <Segment aria-label={t("认证方式")} className="w-full" selectedKey={authentication} onSelectionChange={(key) => { setAuthentication(String(key) as typeof authentication); setPassword(""); setPrivateKey(""); }}>
                <Segment.Item className="flex-1" id="password">{t("root 密码")}</Segment.Item>
                <Segment.Item className="flex-1" id="private-key">{t("root 私钥")}</Segment.Item>
              </Segment>
            </div>
            {authentication === "password" ? <Field label="root 密码" value={password} type="password" autoComplete="new-password" required disabled={!canWrite} description="凭据仅用于本次安装，不会保存。" onChange={setPassword} /> : <Area label="root 私钥" value={privateKey} required description="凭据仅用于本次安装，不会保存。" onChange={setPrivateKey} />}
            {host.profile === "native_qemu" ? <Checkbox isDisabled={!canWrite} isSelected={allowExperimentalARM64} onChange={setAllowExperimentalARM64}>
              <Checkbox.Content className="items-start gap-2 text-sm"><Checkbox.Control className="mt-0.5"><Checkbox.Indicator /></Checkbox.Control><span><span className="font-medium">{t("允许实验性 ARM64 Native 支持")}</span><span className="mt-1 block text-xs leading-5 text-muted">{t("仅适用于 ARM64 Native 宿主机。")}</span></span></Checkbox.Content>
            </Checkbox> : null}
            <div><Button type="submit" isDisabled={!canWrite || mutation.pending || (authentication === "password" ? !password : !privateKey.trim())}>{t("上传并安装")}</Button></div>
          </form> : null}
        </SSHEnrollmentCard> : null}
		{host?.lifecycle === "pending" && canWrite ? host.ssh_address ? <NodePairingDisclosure host={host} label="无法使用 SSH？改用手动安装" onChanged={query.reload} /> : <NodePairingCard host={host} onChanged={query.reload} /> : null}
		{host?.lifecycle === "enrolled" && !awaitingHealth ? <HostHealthCard health={health} /> : null}
		{overview ? settingsStatus : null}
		{host?.lifecycle === "enrolled" && host.profile === "pve" ? <HostNodeDiscoveryCard current={host} virtualization={virtualization} canWrite={hostWritable} /> : null}
		{host?.lifecycle === "enrolled" && virtualizationForm.draft && virtualizationForm.value && virtualizationDefaults && ksmSettings && capacitySettings ? (
			<VirtualMachineSettingsForm
				capacity={capacitySettings}
				canEdit={hostWritable}
				cpuTypes={defaultCPUTypes}
				dirty={capacityForm.dirty || virtualizationForm.dirty || ksmForm.dirty || Boolean(guestTimezone && guestTimezone.base !== guestTimezone.value)}
				hostSettings={guestTimezone ? <div className="px-4 py-3 sm:px-5 lg:px-6"><Field label="客户机默认时区" value={guestTimezone.value} disabled={!hostWritable} required error={guestTimezone.value && !validGuestTimezone(guestTimezone.value) ? "请输入有效的 IANA 时区。" : undefined} onChange={(value) => setGuestTimezone({ ...guestTimezone, value })} placeholder="Asia/Hong_Kong" /></div> : null}
				diskBuses={diskBuses}
				error={capacityMutation.error || virtualizationMutation.error || ksmMutation.error}
				inheritance={{ global: virtualizationDefaults, overrides: virtualizationForm.draft, onChange: virtualizationForm.setDraft }}
				ioThreadSupported={ioThreadSupported}
				ksmPolicy={ksmSettings}
				machineFamilies={machineFamilies}
				pending={capacityMutation.pending || virtualizationMutation.pending || ksmMutation.pending}
				showLXC={host.profile === "pve"}
				stale={capacityForm.stale || virtualizationForm.stale || ksmForm.stale || Boolean(guestTimezone && guestTimezone.base !== host.guest_timezone)}
				title="虚拟机设置"
				value={virtualizationForm.value}
				onChange={() => {}}
				onClearError={() => { capacityMutation.setError(null); virtualizationMutation.setError(null); ksmMutation.setError(null); }}
				onReset={() => { capacityForm.reset(); virtualizationForm.reset(); ksmForm.reset(); if (host) setGuestTimezone({ hostID: id, base: host.guest_timezone, value: host.guest_timezone }); }}
				onSubmit={updateVirtualizationSettings}
			/>
		) : null}
		{host?.lifecycle === "enrolled" && principal.role === "administrator" ? <NodePairingDisclosure host={host} label="连接问题？重新连接节点" onChanged={query.reload} /> : null}
			{host?.lifecycle === "enrolled" && principal.role === "administrator" ? <PageCard><SectionHeader title="移除宿主机" description={(blockers.data?.blockers.length ?? 0) > 0 ? "请先处理阻塞项。" : undefined} action={<Button isDisabled={removalPending || !removalReady || blockers.loading || Boolean(blockers.error) || !blockers.data || (blockers.data?.blockers.length ?? 0) !== 0} size="sm" variant="danger-soft" onPress={() => setRemoveOpen(true)}>{t("移除")}</Button>} /><StatePanel loading={blockers.loading} error={blockers.error} onRetry={blockers.reload} />{blockers.data?.blockers.length ? <div className="grid gap-3 p-4 pt-2">{blockers.data.blockers.map((blocker) => <div key={blocker.kind} className="rounded-lg bg-surface-secondary p-3"><div className="flex items-center justify-between gap-3"><strong className="text-sm">{t(blocker.kind === "operations" ? "进行中的任务" : blocker.kind === "pending_installations" ? "待安装实例" : "当前实例")}</strong><Status value={t("{count} 项", { count: blocker.count })} /></div>{blocker.kind === "operations" ? <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1">{blocker.operations?.map((operation) => <a key={operation.id} className="flex min-w-0 items-center gap-2 text-sm text-accent hover:underline" href={adminPath("/tasks/" + encodeURIComponent(operation.id))}><span>{t(operation.type)}</span><Status value={operation.state} /><span className="break-all text-xs text-muted">{operation.id}</span></a>)}</div> : null}</div>)}</div> : null}</PageCard> : null}
		</> : null}
		{tab === "storage" && host?.lifecycle === "enrolled" ? <HostStorageManagement host={host} principal={principal} resources={resources} locations={storageLocations} /> : null}
      {tab === "metrics" && host?.lifecycle === "enrolled" ? <><PageCard><MetricCharts endpoint={"/api/v1/hosts/" + id + "/metrics"} title="宿主机指标" /></PageCard><HostMeterCard meter={meter} /></> : null}
		{network ? <>
			<HostNetworkCard path={networkConfigurationPath} configuration={networkConfiguration} inventory={networkInterfaces} canWrite={hostWritable && host.capabilities.includes("network.write")} />
			{settingsStatus}
			{trafficForm.draft && trafficForm.value && trafficPolicy ? <TrafficPolicyForm
				title="流量统计与超额策略"
				value={trafficForm.value}
				inheritance={{ global: trafficPolicy, overrides: trafficForm.draft, onChange: trafficForm.setDraft }}
				canEdit={hostWritable}
				dirty={trafficForm.dirty}
				stale={trafficForm.stale}
				pending={trafficMutation.pending}
				error={trafficMutation.error}
				onChange={() => {}}
				onReset={trafficForm.reset}
				onClearError={() => trafficMutation.setError(null)}
				onSubmit={updateTrafficPolicy}
			/> : null}
			{host.profile === "native_qemu" ? <HostFirewallPolicyManagement host={host} principal={principal} /> : null}
			<HostNetworkManagement host={host} principal={principal} resources={resources} />
		</> : null}
		{tab === "instances" && host?.lifecycle === "enrolled" ? <HostInventoryCard inventory={inventory} canWrite={hostWritable} onImport={openImport} onImportBatch={openImportBatch} /> : null}
      </WorkspaceTabs>
      <Modal.Backdrop isOpen={installPending} isDismissable={false} isKeyboardDismissDisabled>
        <Modal.Container placement="center" size="sm">
          <Modal.Dialog className="host-install-dialog">
            <Modal.Header><Modal.Heading>{t("安装节点代理")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              <div aria-live="polite" className="grid gap-4 py-2" role="status">
                <div className="flex flex-wrap items-center justify-between gap-2"><p className="text-sm font-medium">{t("正在安装并初始化节点代理")}</p><span className="text-xs tabular-nums text-muted">{t("已等待 {duration}", { duration: hostInstallElapsed(installElapsedSeconds, t) })}</span></div>
                <ProgressBar isIndeterminate aria-label={t("节点代理安装进度")}><ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track></ProgressBar>
                <p className="text-sm leading-6 text-muted">{t("正在通过 SSH 安装节点代理。")}</p>
                <p className="text-xs leading-5 text-muted">{t("安装将在后台继续。")}</p>
              </div>
            </Modal.Body>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
      <ActionDialog open={removeOpen} title={confirmOffline ? "节点已离线，仍要移除吗？" : host?.lifecycle === "pending" ? "取消接入" : "移除宿主机"} description={confirmOffline ? undefined : host?.lifecycle === "pending" ? "删除这次未完成的接入。" : "从 Panel 中移除这台宿主机并断开管理连接。"} error={removalError} pending={removalPending} destructive confirmLabel={confirmOffline ? "仍要移除" : host?.lifecycle === "pending" ? "取消接入" : "移除宿主机"} onClose={() => { setRemoveOpen(false); setConfirmOffline(false); setRemovalError(null); }} onSubmit={remove}><p className="text-sm">{t("目标宿主机：")}<strong>{host?.name}</strong></p></ActionDialog>
		      <ActionDialog open={renameOpen} title="重命名宿主机" error={renameMutation.error} pending={renameMutation.pending} confirmDisabled={!hostName.trim() || hostName.trim() === host?.name} confirmLabel="保存" onClose={() => { setRenameOpen(false); renameMutation.setError(null); }} onSubmit={renameHost}><Field label="宿主机名称" value={hostName} required onChange={setHostName} /></ActionDialog>
		      <ActionDialog open={endpointOpen} title="更改管理地址" error={endpointMutation.error} pending={endpointMutation.pending} confirmDisabled={!endpointAddress.trim() || !Number.isInteger(Number(endpointPort)) || Number(endpointPort) < 1 || Number(endpointPort) > 65535 || endpointAddress.trim() === host?.ssh_address && Number(endpointPort) === host?.ssh_port} confirmLabel="更改" onClose={() => { setEndpointOpen(false); endpointMutation.setError(null); }} onSubmit={changeEndpoint}><div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_110px]"><Field label="SSH 地址" value={endpointAddress} required onChange={setEndpointAddress} /><Field label="端口" value={endpointPort} type="number" required step={1} onChange={setEndpointPort} /></div></ActionDialog>
		<PVEImportDialog target={importTarget?.pve ? importTarget : null} availabilityZoneID={host?.availability_zone_id ?? ""} onClose={closeImport} onImported={inventory.reload} />
		<NativeImportDialog target={importTarget?.native ? importTarget : null} availabilityZoneID={host?.availability_zone_id ?? ""} onClose={closeImport} onImported={inventory.reload} />
    </div>
  );
}

function HostInventoryCard({ inventory, canWrite, onImport, onImportBatch }: {
	inventory: PageQueryState<BackendInventory>;
	canWrite: boolean;
	onImport: (item: BackendInventory) => void;
	onImportBatch: (items: BackendInventory[]) => void;
}) {
	const { t } = useI18n();
	const items = inventory.data?.items ?? [];
	const [selected, setSelected] = useState<Set<string>>(new Set());
	const [detailID, setDetailID] = useState("");
	const detail = items.find((item) => item.id === detailID) ?? null;
	const eligible = items.filter((item) => item.native && item.classification === "unclaimed");
	const eligibleIDs = new Set(eligible.map((item) => item.id));
	const selectedItems = eligible.filter((item) => selected.has(item.id));
	const nativeSelection = canWrite && eligible.length > 0;
	const disabledKeys = nativeSelection ? [
		...items.filter((item) => !eligibleIDs.has(item.id)).map((item) => item.id),
		...(detail ? [`${detail.id}:detail`] : []),
	] : undefined;
	const changeSelection = (keys: Selection) => {
		setSelected(new Set(keys === "all" ? eligible.map((item) => item.id) : [...keys].map(String).filter((id) => eligibleIDs.has(id))));
	};
	const beginBatch = () => {
		if (selectedItems.length === 0) return;
		onImportBatch(selectedItems);
		setSelected(new Set());
	};
	return <PageCard>
		<SectionHeader title="宿主机实例" />
		<StatePanel loading={inventory.loading} error={inventory.error} empty={!inventory.loading && items.length === 0 ? "暂无实例" : undefined} onRetry={inventory.reload} />
		{selectedItems.length ? <div className="flex flex-wrap items-center gap-2 border-y border-separator px-4 py-2"><span className="mr-auto text-xs text-muted">{t("已选择 {count} 台未接管实例", { count: selectedItems.length })}</span><Button size="sm" variant="secondary" onPress={beginBatch}>{t("逐台准备接管")}</Button><Button size="sm" variant="ghost" onPress={() => setSelected(new Set())}>{t("清除选择")}</Button></div> : null}
		{items.length ? <DataTable label="宿主机后端实例" minWidth="min-w-[720px]" selectedKeys={nativeSelection ? selected : undefined} disabledKeys={disabledKeys} onSelectionChange={nativeSelection ? changeSelection : undefined}>
			<Table.Header>{nativeSelection ? <Table.Column className="pe-0"><Checkbox aria-label={t("选择未接管实例")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}<Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("观测时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
			<Table.Body>{items.map((item) => {
				const expanded = detail?.id === item.id;
				const panelID = `inventory-detail-${item.id}`;
				return <Fragment key={item.id}>
					<Table.Row id={item.id} data-inventory-row={item.id} textValue={item.display_name}>
						{nativeSelection ? <Table.Cell className="pe-0"><Checkbox aria-label={t("选择 {name}", { name: item.display_name || t("实例") })} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
						<Table.Cell><span className="inline-block min-w-32 font-medium">{item.display_name || "-"}</span></Table.Cell>
						<Table.Cell><span className="whitespace-nowrap text-xs">{backendLabel(item, t)}</span></Table.Cell>
						<Table.Cell><div className="flex min-w-40 flex-col items-start gap-1"><Status value={item.classification} />{item.drift_kinds?.length ? <span className="text-xs text-muted">{item.drift_kinds.map((kind) => t(kind)).join(" · ")}</span> : null}</div></Table.Cell>
						<Table.Cell><span className="inline-block min-w-28">{formatDate(item.observed_at)}</span></Table.Cell>
						<Table.Cell><div className="flex min-w-32 items-center gap-1"><Button aria-controls={panelID} aria-expanded={expanded} size="sm" variant="ghost" onPress={() => setDetailID(expanded ? "" : item.id)}><Eye className="size-4" />{t(expanded ? "收起" : "详情")}</Button>{canWrite && item.classification === "unclaimed" ? <Button size="sm" onPress={() => onImport(item)}>{t("接管")}</Button> : item.server_id ? <a className="px-2 text-sm text-accent" href={adminPath("/servers/" + encodeURIComponent(item.server_id))}>{t("查看实例")}</a> : null}</div></Table.Cell>
					</Table.Row>
					{expanded ? <Table.Row id={`${item.id}:detail`} data-inventory-detail-for={item.id}>
						<Table.Cell className="bg-surface-secondary/40 align-top" colSpan={nativeSelection ? 6 : 5} style={{ padding: 0 }}>
							<div id={panelID} className="table-detail-panel sticky left-0 w-[100cqw]">
								<SectionHeader title="实例详情" />
								<DetailGrid><Detail label="名称">{item.display_name || "-"}</Detail><Detail label="类型">{backendLabel(item, t)}</Detail><Detail label="状态"><Status value={item.classification} /></Detail><Detail label="观测时间">{formatDate(item.observed_at)}</Detail>{item.native ? <Detail label="Domain UUID" technical>{item.native.domain_uuid}</Detail> : item.pve ? <Detail label="VMID">{item.pve.vmid}</Detail> : null}</DetailGrid>
							</div>
						</Table.Cell>
					</Table.Row> : null}
				</Fragment>;
			})}</Table.Body>
		</DataTable> : null}
		<PageContinuation hasMore={Boolean(inventory.data?.next_cursor)} loading={inventory.loadingMore} onLoad={inventory.loadMore} />
	</PageCard>;
}

function backendLabel(item: BackendInventory, t: Translate) {
	if (item.pve) return `${t(item.kind)} · VMID ${item.pve.vmid}`;
	return t(item.kind);
}

type DiscoveredNodeResult = { host?: HostSummary; error?: string };

function HostNodeDiscoveryCard({ current, virtualization, canWrite }: {
	current: Host;
	virtualization: QueryState<HostVirtualization>;
	canWrite: boolean;
}) {
	const { t } = useI18n();
	const pve = virtualization.data?.profile === "pve" ? virtualization.data.pve : null;
	const nodes = useMemo(() => pve?.nodes ?? [], [pve]);
	const hosts = usePageAPI<HostSummary>(nodes.length > 1 ? "/api/v1/hosts?limit=200" : null, 15_000);
	const [selected, setSelected] = useState<Set<string>>(new Set());
	const [addresses, setAddresses] = useState<Record<string, string>>({});
	const [results, setResults] = useState<Record<string, DiscoveredNodeResult>>({});
	const [creating, setCreating] = useState(false);
	const clusterID = hosts.data?.items.find((host) => host.id === current.id)?.pve_cluster_identity;
	const existing = useMemo(() => {
		const byNodeName = new Map<string, HostSummary>();
		for (const host of hosts.data?.items ?? []) {
			if (clusterID && host.lifecycle === "enrolled" && host.pve_cluster_identity === clusterID && host.pve_node_name) {
				byNodeName.set(host.pve_node_name, host);
			}
		}
		return byNodeName;
	}, [clusterID, hosts.data]);

	useEffect(() => {
		setAddresses((value) => {
			const next = { ...value };
			for (const node of nodes) if (!(node.name in next)) next[node.name] = node.name;
			return next;
		});
	}, [nodes]);

	const available = (name: string, online: boolean) =>
		hosts.data !== null && name !== pve?.node_name && online && !existing.has(name) && !results[name]?.host;
	const selectedNodes = nodes.filter((node) => selected.has(node.name) && available(node.name, node.online));
	const ready = selectedNodes.length > 0 && selectedNodes.every((node) => addresses[node.name]?.trim());
	const toggle = (name: string, enabled: boolean) => {
		setSelected((value) => {
			const next = new Set(value);
			if (enabled) next.add(name); else next.delete(name);
			return next;
		});
	};
	const create = async () => {
		if (!ready) return;
		setCreating(true);
		for (const node of selectedNodes) {
			try {
				const result = await adminAPI<{ host: HostSummary }>("/api/v1/hosts", {
					method: "POST",
					body: { name: node.name, availability_zone_id: current.availability_zone_id, ssh_address: addresses[node.name].trim(), ssh_port: 22, provider_profile: "pve" },
				});
				setResults((value) => ({ ...value, [node.name]: { host: result.host } }));
				setSelected((value) => { const next = new Set(value); next.delete(node.name); return next; });
			} catch (error) {
				setResults((value) => ({ ...value, [node.name]: { error: apiMessage(error) } }));
			}
		}
		setCreating(false);
		hosts.reload();
	};

	if (!virtualization.loading && !virtualization.error && nodes.length <= 1) return null;
	return <PageCard>
		<SectionHeader title="导入 PVE 节点" action={canWrite && nodes.length > 1 ? <Button isDisabled={!ready || creating} isPending={creating} size="sm" variant="secondary" onPress={() => void create()}>{t("接入选中节点")}{selectedNodes.length ? ` · ${selectedNodes.length}` : ""}</Button> : undefined} />
		<StatePanel loading={virtualization.loading || hosts.loading} error={virtualization.error || hosts.error} onRetry={() => { virtualization.reload(); hosts.reload(); }} />
		{nodes.length ? <div className="divide-y divide-separator border-t border-separator">
			<div className="hidden min-h-9 grid-cols-[32px_minmax(9rem,1fr)_110px_minmax(14rem,1.4fr)_minmax(10rem,1fr)] items-center gap-3 px-4 text-xs font-medium text-muted md:grid">
				<span /><span>{t("节点")}</span><span>{t("状态")}</span><span>{t("SSH 地址")}</span><span>{t("接入")}</span>
			</div>
			{nodes.map((node) => {
				const host = existing.get(node.name) ?? results[node.name]?.host;
				const isCurrent = node.name === pve?.node_name;
				const enabled = available(node.name, node.online);
				return <div key={node.name} className="grid min-h-14 grid-cols-[32px_minmax(0,1fr)] items-center gap-x-3 gap-y-2 px-4 py-2.5 md:grid-cols-[32px_minmax(9rem,1fr)_110px_minmax(14rem,1.4fr)_minmax(10rem,1fr)] md:py-2">
					<Checkbox aria-label={t("选择 {name}", { name: node.name })} isDisabled={!canWrite || !enabled || creating} isSelected={selected.has(node.name)} onChange={(value) => toggle(node.name, value)}><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox>
					<div className="min-w-0"><p className="truncate font-medium">{node.name}</p></div>
					<div className="col-start-2 flex items-center md:col-start-auto"><Status value={node.online ? "online" : "offline"} /></div>
					<TextField aria-label={t("{name} 的 SSH 地址", { name: node.name })} className="col-start-2 min-w-0 md:col-start-auto" isDisabled={!enabled || creating} value={addresses[node.name] ?? node.name} onChange={(value) => setAddresses((current) => ({ ...current, [node.name]: value }))}>
						<Label className="sr-only">{t("SSH 地址")}</Label><Input className="h-9 font-mono text-xs" />
					</TextField>
					<div className="col-start-2 min-w-0 text-xs md:col-start-auto">{isCurrent ? <span className="text-muted">{t("当前宿主机")}</span> : host ? <a className="font-medium text-accent" href={adminPath("/hosts/" + host.id)}>{t("继续接入")}</a> : results[node.name]?.error ? <span className="break-words text-danger">{results[node.name].error}</span> : !node.online ? <span className="text-muted">{t("节点离线")}</span> : <span className="text-muted">{t("待选择")}</span>}</div>
				</div>;
			})}
		</div> : null}
		<PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多已接入宿主机" onLoad={hosts.loadMore} />
	</PageCard>;
}

function HostResourceUsageCard({ cpuBasisPoints, loadAverage, loadPlaceholder, memory, memoryPlaceholder, zfsARC, storage, storagePlaceholder }: {
	cpuBasisPoints?: number;
	loadAverage?: HostLoadAverage;
	loadPlaceholder: string;
	memory: HostResourceUsage | null;
	memoryPlaceholder: string;
	zfsARC?: Bytes;
	storage: HostResourceUsage | null;
	storagePlaceholder: string;
}) {
	const { t } = useI18n();
	const cpuPercentage = cpuBasisPoints === undefined ? null : Math.min(100, Math.max(0, cpuBasisPoints / 100));
	const bars: HostUsageBarContent[] = [
		{
			key: "cpu",
			label: t("CPU 使用率"),
			percentage: cpuPercentage,
			output: cpuPercentage === null ? "-" : `${cpuPercentage}%`,
			primaryDetail: t("负载（1 / 5 / 15 分钟）"),
			secondaryDetail: loadAverage ? formatLoadAverage(loadAverage) : loadPlaceholder,
		},
		hostResourceUsageContent(t, "memory", "内存", memory, memoryPlaceholder, formatHostMB,
			zfsARC === undefined ? undefined : { label: "ZFS ARC 占用", amount: zfsARC }),
		hostResourceUsageContent(t, "storage", "存储", storage, storagePlaceholder, formatHostGB),
	];
	return <PageCard>
		<div className="grid gap-x-8 gap-y-5 p-4 lg:grid-cols-3">
			{bars.map((bar) => <HostUsageBar key={bar.key} content={bar} />)}
		</div>
	</PageCard>;
}

function HostUsageBar({ content }: { content: HostUsageBarContent }) {
	return <div className="min-w-0">
		<ProgressBar aria-label={content.label} isIndeterminate={content.percentage === null} value={content.percentage ?? 0}>
			<Label>{content.label}</Label>
			<ProgressBar.Output>{content.output}</ProgressBar.Output>
			<ProgressBar.Track>
				{content.percentage === null ? null : <ProgressBar.Fill style={content.fillStyle} />}
			</ProgressBar.Track>
		</ProgressBar>
		<div className="mt-2 flex flex-wrap justify-between gap-x-4 gap-y-1 text-xs tabular-nums text-muted">
			<span>{content.primaryDetail}</span>
			{content.secondaryDetail === undefined ? null : <span>{content.secondaryDetail}</span>}
		</div>
	</div>;
}

function formatLoadAverage(average: HostLoadAverage) {
	return [average.one_minute, average.five_minutes, average.fifteen_minutes]
		.map((value) => value.toFixed(2))
		.join(" / ");
}

function hostResourceUsageContent(t: Translate, key: "memory" | "storage", label: string,
	usage: HostResourceUsage | null, placeholder: string, format: (value: Bytes) => string,
	segment?: HostResourceUsageSegment): HostUsageBarContent {
	const value = usage ? percentage(usage.used, usage.total) : null;
	const segmentShare = usage && segment ? resourceSegmentShare(usage, segment.amount) : null;
	const segmentStart = segmentShare === null ? null : Math.max(0, 100 - segmentShare);
	return {
		key,
		label: t(label),
		percentage: value,
		output: value === null ? "-" : `${Math.round(value)}%`,
		primaryDetail: usage ? <>{t("已用")} {format(usage.used)}{segment ? <>（{t(segment.label)}：{format(segment.amount)}）</> : null} / {t("总计")} {format(usage.total)}</> : placeholder,
		secondaryDetail: usage ? <>{t("可用")} {format(usage.available)}</> : undefined,
		fillStyle: segmentStart === null ? undefined : {
			backgroundImage: `linear-gradient(to right, var(--accent) 0%, var(--accent) ${segmentStart}%, var(--chart-2) ${segmentStart}%, var(--chart-2) 100%)`,
		},
	};
}

function resourceSegmentShare(usage: HostResourceUsage, amountValue: Bytes) {
	const used = byteValue(usage.used);
	const amount = byteValue(amountValue);
	if (used === null || amount === null || used <= 0n || amount < 0n) return null;
	const bounded = amount > used ? used : amount;
	return percentage(bounded.toString() as Bytes, usage.used);
}

function HostGeneralDetails({ host, virtualization, onEditEndpoint }: { host: Host; virtualization?: HostVirtualization; onEditEndpoint?: () => void }) {
  const { t } = useI18n();
  const native = virtualization?.profile === "native_qemu" ? virtualization.native : null;
  const pve = virtualization?.profile === "pve" ? virtualization.pve : null;
  const capacity = virtualization?.capacity;
  const operatingSystem = native
    ? [native.operating_system.id, native.operating_system.version_id, host.architecture].filter(Boolean).join(" · ")
    : [host.operating_system, host.architecture].filter(Boolean).join(" · ");
  const cpu = (native ?? pve)?.cpu_model || "-";
  const backend = pve
    ? `PVE ${pve.version}`
    : native ? `libvirt ${native.libvirt_version} · QEMU ${native.qemu_version}` : "-";
  return <DetailGrid>
    <Detail label="管理连接"><span className="relative inline-flex items-center pr-8"><span>{host.ssh_address ? `${host.ssh_address}:${host.ssh_port}` : t("仅主动出站")}</span>{onEditEndpoint ? <IconButton className="absolute -right-1 top-1/2 -translate-y-1/2" label={t("更改管理地址")} size="sm" variant="ghost" onPress={onEditEndpoint}><Pencil className="size-3.5" /></IconButton> : null}</span></Detail>
    <Detail label="可用区">{host.availability_zone_id === "availability_zone_default" ? t("默认可用区") : host.availability_zone_name}</Detail>
    <Detail label="系统">{operatingSystem || "-"}</Detail>
    <Detail label="状态"><HostStatus host={host} /></Detail>
    <Detail label="CPU">{cpu}</Detail>
    <Detail label="逻辑处理器">{capacity?.physical_vcpus ?? "-"}</Detail>
    <Detail label="物理内存">{capacity ? formatHostMB(capacity.physical_memory_bytes) : "-"}</Detail>
    <Detail label="虚拟化软件">{backend}</Detail>
    <Detail label="代理版本">{host.version || "-"}</Detail>
    <Detail label="最近在线">{formatDate(host.last_seen_at)}</Detail>
  </DetailGrid>;
}

function hostTabLabel(tab: (typeof hostTabs)[number]) {
  return ({ overview: "概览", storage: "存储", network: "网络", metrics: "统计", instances: "宿主机实例" } as const)[tab];
}

function qemuMachineFamily(machine: string): QEMUMachineFamily | "" {
  if (machine.startsWith("pc-q35-")) return "q35";
  if (machine.startsWith("pc-i440fx-")) return "i440fx";
  if (machine === "virt" || machine.startsWith("virt-")) return "virt";
  return "";
}

function HostMeterCard({ meter }: { meter: QueryState<HostMeterStatus> }) {
  const { t } = useI18n();
  const abnormal = meter.data?.series.filter((item) => item.state === "incomplete" || item.state === "missing" || item.state === "stale") ?? [];
  const hasProblems = Boolean(meter.data && (meter.data.unresolved_gaps.length || meter.data.integrity_events.length || abnormal.length));
  if (!meter.error && (!meter.data || !hasProblems)) return null;
  return <PageCard>
    <SectionHeader title="计量异常" />
    <StatePanel loading={meter.loading} error={meter.error} onRetry={meter.reload} />
    {meter.data && hasProblems ? <DataTable label="计量异常" minWidth="min-w-[720px]">
        <Table.Header><Table.Column isRowHeader>{t("类型")}</Table.Column><Table.Column>{t("状态 / 范围")}</Table.Column><Table.Column>{t("原因")}</Table.Column><Table.Column>{t("时间")}</Table.Column></Table.Header>
        <Table.Body>
          {meter.data.unresolved_gaps.map((gap) => <Table.Row key={gap.id}><Table.Cell>{t("序列缺口")}</Table.Cell><Table.Cell>{gap.first_missing_sequence + "–" + gap.last_missing_sequence}</Table.Cell><Table.Cell>{gap.reason}</Table.Cell><Table.Cell>{formatDate(gap.detected_at)}</Table.Cell></Table.Row>)}
          {meter.data.integrity_events.map((event) => <Table.Row key={event.id}><Table.Cell>{t("完整性")}</Table.Cell><Table.Cell><Status value="incomplete" /></Table.Cell><Table.Cell>{event.reason}</Table.Cell><Table.Cell>{formatDate(event.detected_at)}</Table.Cell></Table.Row>)}
          {abnormal.map((item) => <Table.Row key={item.source_id}><Table.Cell><a className="text-accent" href={adminPath("/servers/" + encodeURIComponent(item.server_id))}>{item.server_name || t("实例")}</a></Table.Cell><Table.Cell><Status value={item.state} /></Table.Cell><Table.Cell>{item.problem || "-"}</Table.Cell><Table.Cell>{formatDate(item.last_observed_at || item.started_at)}</Table.Cell></Table.Row>)}
        </Table.Body>
      </DataTable> : null}
  </PageCard>;
}

function hostInstallElapsed(seconds: number, t: Translate) {
  if (seconds < 60) return t("{count} 秒", { count: seconds });
  return t("{count} 分钟", { count: Math.floor(seconds / 60) });
}

function hostInstallError(cause: unknown, t: Translate) {
	if (cause instanceof ApiError && cause.code === "conflict") {
		switch (cause.message) {
		case "manual pairing is active for this Host":
			return t("取消手动配对后再通过 SSH 安装。");
		case "Host is already enrolled":
			return t("宿主机已接入。重新接入前，请移除原记录并在目标机执行 sudo virtoka-node-cli reset。");
		case "target machine is already managed":
			return t("此机器已关联其他宿主机。请先移除原记录。");
		case "Host has been removed":
			return t("宿主机已移除。重新添加后再安装。");
		case "Host SSH key is not confirmed":
			return t("请确认目标机的 SSH 指纹后再安装。");
		default:
			return t("宿主机状态与安装要求冲突。");
		}
	}
	return cause instanceof ApiError && (cause.code === "node_reenrollment_required" || cause.code === "node_start_failed" || cause.code === "node_state_incompatible" || cause.code === "node_release_incompatible" || cause.code === "node_initialization_failed" || cause.code === "ssh_authentication_failed")
    ? apiMessage(cause)
    : t("节点代理安装失败：{reason}", { reason: apiMessage(cause) });
}

function SSHEnrollmentCard({ host, canWrite, pending, installing, onProbe, onConfirm, onSave, onEdit, children }: {
  host: Host;
  canWrite: boolean;
  pending: boolean;
  installing: boolean;
  onProbe: () => void;
  onConfirm: () => void;
  onSave: (profile: Host["provider_profile"], address: string, port: number) => Promise<void>;
  onEdit: () => void;
  children: ReactNode;
}) {
  const { t } = useI18n();
  const [address, setAddress] = useState(host.ssh_address);
  const [port, setPort] = useState(String(host.ssh_port));
  const [profile, setProfile] = useState(host.provider_profile);
  const dirty = address.trim() !== host.ssh_address || Number(port) !== host.ssh_port || profile !== host.provider_profile;
  const disabled = !canWrite || pending || installing;
  const valid = address.trim() && Number.isInteger(Number(port)) && Number(port) > 0 && Number(port) <= 65535;
  const confirmed = host.host_key_state === "confirmed";
  const unprobed = host.host_key_state === "unprobed";
  const fingerprint = host.pending_host_key_fingerprint || host.host_key_fingerprint;
  return <PageCard className="host-enrollment-card">
    <SectionHeader title="通过 SSH 接入" />
    <div className="grid gap-6 p-5 pt-2">
      <form aria-label={t("接入信息")} className="grid gap-4" onSubmit={(event) => { event.preventDefault(); if (!disabled && dirty && valid) void onSave(profile, address.trim(), Number(port)); }}>
        <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_110px]">
          <Field label="SSH 地址" value={address} required disabled={disabled} onChange={(value) => { onEdit(); setAddress(value); }} />
          <Field label="端口" value={port} type="number" step={1} required disabled={disabled} onChange={(value) => { onEdit(); setPort(value); }} />
        </div>
        <div className="grid gap-2">
          <span className="text-sm font-medium">{t("虚拟化类型")}</span>
          <Segment aria-label={t("虚拟化类型")} className="w-full" isDisabled={disabled} selectedKey={profile} onSelectionChange={(key) => { onEdit(); setProfile(String(key) as Host["provider_profile"]); }}>
            <Segment.Item className="min-w-0 flex-1" id="pve">PVE</Segment.Item>
            <Segment.Item className="min-w-0 flex-1 whitespace-nowrap" id="native_qemu">Native QEMU</Segment.Item>
            <Segment.Item className="min-w-0 flex-1 whitespace-nowrap" id="virtfusion">{t("VF 兼容")}</Segment.Item>
          </Segment>
        </div>
        {dirty ? <div><Button type="submit" isPending={pending} isDisabled={disabled || !valid}>{t("保存并检查 SSH 连接")}</Button></div> : null}
      </form>
      {!dirty && fingerprint ? <div className="grid gap-2 rounded-lg bg-surface-secondary p-4">
        <div className="flex flex-wrap items-center justify-between gap-2"><span className="text-sm font-medium">{t(confirmed ? "主机指纹已确认" : "确认目标机")}</span>{confirmed ? <CheckCircle2 aria-hidden="true" className="size-4 text-success" /> : null}</div>
        <code className="break-all text-sm">{fingerprint}</code>
        {!confirmed ? <p className="text-xs leading-5 text-muted">{t("请与目标主机的 SSH 指纹核对。")}</p> : null}
      </div> : null}
      {!dirty && !confirmed ? <div className="flex flex-wrap gap-2">
        <Button isDisabled={disabled} isPending={pending} variant={unprobed ? "primary" : "secondary"} onPress={onProbe}>{t(unprobed ? "检查 SSH 连接" : "重新探测")}</Button>
        {!unprobed ? <Button isDisabled={disabled || !fingerprint} onPress={onConfirm}>{t("确认并继续")}</Button> : null}
      </div> : null}
      {!dirty && confirmed ? children : null}
    </div>
  </PageCard>;
}

function HostHealthCard({ health }: { health: QueryState<HostHealth> }) {
	const { t } = useI18n();
	const value = health.data;
	const problems = value ? hostHealthProblems(value, t) : [];
	if (!health.error && (!value || problems.length === 0)) return null;
	return <PageCard>
		<SectionHeader title="运行异常" />
		<div className="grid gap-3 p-4 pt-2">
			<StatePanel loading={false} error={health.error} onRetry={health.reload} />
			{problems.map((problem) => <Alert key={problem.key} status={problem.warning ? "warning" : "danger"}>
					<Alert.Indicator />
					<Alert.Content>
						<Alert.Title>{problem.label}</Alert.Title>
						<Alert.Description>{problem.message}</Alert.Description>
					</Alert.Content>
				</Alert>)}
		</div>
	</PageCard>;
}

function hostHealthProblems(health: HostHealth, t: Translate) {
	return [
		{ key: "control", label: t("节点连接异常"), state: health.control, message: t("节点代理无法连接。请检查节点服务和网络。") },
		{ key: "daemon", label: t("节点代理异常"), state: health.daemon, message: t("节点代理未正常运行，请检查服务日志。") },
		{ key: "driver", label: t("虚拟化服务异常"), state: health.driver, message: t("虚拟化服务不可用，请检查 PVE 或 libvirt。") },
		{ key: "meter", label: t("流量统计异常"), state: health.meter, message: t("流量统计未就绪或存在积压。"), warning: health.meter === "backlogged" },
		{ key: "clock", label: t("系统时间异常"), state: health.clock, message: t("宿主机系统时间未同步。") },
	].filter(({ state }) => state !== "ready" && state !== "unknown");
}
