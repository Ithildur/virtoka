import { Checkbox } from "@heroui/react/checkbox";
import { useDeferredValue, useState, type FormEvent } from "react";

import type { Operation } from "../api/portal";
import type { AvailabilityZone, HostSummary, InstallImageOption, InstallNetworkOption, InstallOption, InstallResources, NICEntitlement, PlanRevisionOption, ServerKind, UserOption, UserSSHKey } from "../api/types";
import { useAPI, useMutation, usePageAPI, type PageQueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { validGuestTimeZone } from "../lib/timezone";
import { ActionDialog } from "./action-dialog";
import { Field } from "./fields";
import { NICAddressFields, type NICSelection } from "./nic-address-fields";
import { SelectField, SelectOption } from "./select-field";
import { GuestTimezoneField, SSHKeyPicker } from "./server-install-fields";
import { PageContinuation, StatePanel } from "./ui";

export function CreateServerDialog({ zones, initialZone, onClose, onCreated }: {
  zones: PageQueryState<AvailabilityZone>;
  initialZone: string;
  onClose: () => void;
  onCreated: (result: { server: { id: string }; operation?: Operation["admin"] }) => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [name, setName] = useState("");
  const [zoneID, setZoneID] = useState(initialZone);
  const [ownerSearch, setOwnerSearch] = useState("");
  const [ownerID, setOwnerID] = useState("");
  const [planSearch, setPlanSearch] = useState("");
  const [planID, setPlanID] = useState("");
  const [hostID, setHostID] = useState("");
  const [pveKind, setPVEKind] = useState<ServerKind>("pve_qemu");
  const [storageID, setStorageID] = useState("");
  const [ownerInstalls, setOwnerInstalls] = useState(true);
  const [imageID, setImageID] = useState("");
  const [creationKey] = useState(() => crypto.randomUUID());
  const [timezone, setTimezone] = useState("");
  const [sshKeyIDs, setSSHKeyIDs] = useState<string[]>([]);
  const [nics, setNICs] = useState<NICSelection[]>([]);

  const zoneOptions = zones.data?.items ?? [];
  const selectedZone = zoneID || (zoneOptions.find((zone) => zone.default) ?? zoneOptions[0])?.id || "";
  const ownerTerm = useDeferredValue(ownerSearch.trim());
  const planTerm = useDeferredValue(planSearch.trim());
  const owners = useAPI<{ items: UserOption[] }>("/api/v1/options/users?" + new URLSearchParams({ q: ownerTerm }));
  const plans = useAPI<{ items: PlanRevisionOption[] }>(selectedZone ? "/api/v1/options/plan-revisions?" + new URLSearchParams({ availability_zone_id: selectedZone, q: planTerm }) : null);
  const plan = plans.data?.items.find((item) => item.id === planID);
  const hosts = usePageAPI<HostSummary>(selectedZone ? "/api/v1/hosts?" + new URLSearchParams({ limit: "200", availability_zone_id: selectedZone }) : null);
  const hostsReady = !hosts.loading && !hosts.error;
  const hostOptions = hostsReady ? (hosts.data?.items ?? []).filter((item) => item.lifecycle === "enrolled" && item.enabled && !item.maintenance && item.connected && item.capabilities.includes("server.provision")) : [];
  const host = hostOptions.find((item) => String(item.id) === hostID);
  const kind: ServerKind = host?.profile === "native_qemu" ? "native_qemu" : pveKind;
  const hostParams = host ? { host_id: String(host.id), server_kind: kind } : null;
  const resources = useAPI<InstallResources>(plan && hostParams ? "/api/v1/options/install-resources?" + new URLSearchParams(hostParams) : null);
  const storageOptions = resources.data?.storages ?? [];
  const selectedStorageID = optionID(storageOptions, storageID);
  const images = useAPI<{ items: InstallImageOption[] }>(plan && hostParams && selectedStorageID ? "/api/v1/options/install-images?" + new URLSearchParams({ ...hostParams, plan_revision_id: plan.id, storage_id: selectedStorageID }) : null);
  const imageOptions = images.data?.items ?? [];
  const selectedImageID = optionID(imageOptions, imageID);
  const image = imageOptions.find((item) => item.id === selectedImageID);
  const supportsSSHKeys = !ownerInstalls && image?.ssh_key_supported;
  const sshKeys = useAPI<{ items: UserSSHKey[] }>(ownerID && supportsSSHKeys ? "/api/v1/options/users/" + encodeURIComponent(ownerID) + "/ssh-keys" : null);
  const networks = (plan?.networks ?? []).map((entitlement, index) => networkSelection(entitlement, resources.data?.networks ?? [], kind, nics[index] ?? {}));
  const ready = Boolean(owners.data?.items.some((owner) => owner.id === ownerID) && plan && host && selectedStorageID && imageOptions.length &&
    networks.length === plan.resources.nics && networks.every((network) => network.ready) && (ownerInstalls || (image && (!image.timezone_supported || validGuestTimeZone(timezone)))));

  const resetImage = () => { setImageID(""); setTimezone(""); setSSHKeyIDs([]); };
  const resetHostResources = () => { setStorageID(""); setNICs([]); resetImage(); };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!ready || !host || !plan) return;
    const response = await mutation.run<{ server: { id: string }; operation?: Operation["admin"] }>(ownerInstalls ? "/api/v1/servers/preallocations" : "/api/v1/servers", {
      method: "POST",
      idempotencyKey: creationKey,
      body: {
        name: name.trim(), owner_id: ownerID, plan_revision_id: plan.id, server_kind: kind, host_id: host.id,
        ...(kind === "native_qemu" ? { storage_location_id: selectedStorageID } : { storage_pool_id: selectedStorageID }),
        networks: networks.map((network) => network.attachment),
        ...(!ownerInstalls ? { image_id: image?.id, ssh_key_ids: supportsSSHKeys ? sshKeyIDs : undefined,
          timezone: image?.timezone_supported ? timezone.trim() || undefined : undefined } : {}),
      },
    });
    if (response) onCreated(response);
  };
  return <ActionDialog open title="创建实例" dialogClassName="sm:max-w-2xl" error={mutation.error} pending={mutation.pending} confirmDisabled={!ready} confirmLabel={ownerInstalls ? "创建待安装实例" : "创建并安装"} onClose={onClose} onSubmit={submit}>
    <div className="grid gap-3 sm:grid-cols-2">
      <Field label="实例名称" value={name} placeholder="留空自动生成" onChange={setName} />
      <SelectField label="可用区" isRequired placeholder="选择可用区" value={selectedZone} onValueChange={(id) => { setZoneID(id); setPlanID(""); setHostID(""); resetHostResources(); }}>
        {zoneOptions.map((zone) => <SelectOption key={zone.id} value={zone.id}>{zone.default ? t("默认可用区") : zone.name}</SelectOption>)}
      </SelectField>
    </div>
    <StatePanel loading={zones.loading && !zones.data} error={zones.error} onRetry={zones.reload} />
    <PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} label="加载更多可用区" onLoad={zones.loadMore} />
    <div className="grid gap-3 sm:grid-cols-2">
      <div className="grid content-start gap-2">
        <Field label="搜索所有者" value={ownerSearch} onChange={(value) => { setOwnerSearch(value); setOwnerID(""); setSSHKeyIDs([]); }} />
        <SelectField aria-label="所有者" isRequired placeholder="选择用户" value={ownerID} onValueChange={(id) => { setOwnerID(id); setSSHKeyIDs([]); }}>
          {(owners.data?.items ?? []).map((owner) => <SelectOption key={owner.id} value={owner.id}>{`${owner.last_name} · ${owner.email}`}</SelectOption>)}
        </SelectField>
        <StatePanel loading={owners.loading} error={owners.error} onRetry={owners.reload} />
      </div>
      <div className="grid content-start gap-2">
        <Field label="搜索套餐" disabled={!selectedZone} value={planSearch} onChange={(value) => { setPlanSearch(value); setPlanID(""); setNICs([]); resetImage(); }} />
        <SelectField aria-label="套餐" isRequired isDisabled={!plans.data?.items.length} placeholder={plans.data && !plans.data.items.length ? "无可用套餐" : "选择套餐"} value={planID} onValueChange={(id) => { setPlanID(id); setNICs([]); resetImage(); }}>
          {(plans.data?.items ?? []).map((item) => <SelectOption key={item.id} value={item.id}>{`${item.plan_name} · r${item.number}`}</SelectOption>)}
        </SelectField>
        <StatePanel loading={plans.loading} error={plans.error} onRetry={plans.reload} />
      </div>
    </div>
    {plan ? <>
      <div className="grid gap-3 border-t border-separator pt-4 sm:grid-cols-2">
        <SelectField label="宿主机" isRequired isDisabled={!hostOptions.length} placeholder={hostsReady && !hostOptions.length ? "无可用宿主机" : "选择宿主机"} value={hostID} onValueChange={(id) => { setHostID(id); setPVEKind("pve_qemu"); resetHostResources(); }}>
          {hostOptions.map((item) => <SelectOption key={item.id} value={String(item.id)}>{item.name}</SelectOption>)}
        </SelectField>
        {host?.profile === "pve" ? <SelectField label="实例类型" isRequired value={pveKind} onValueChange={(value) => { setPVEKind(value as ServerKind); resetHostResources(); }}>
          <SelectOption value="pve_qemu">{t("pve_qemu")}</SelectOption><SelectOption value="pve_lxc">{t("pve_lxc")}</SelectOption>
        </SelectField> : null}
      </div>
      <StatePanel loading={hosts.loading} error={hosts.error} onRetry={hosts.reload} />
      <PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多宿主机" onLoad={hosts.loadMore} />
    </> : null}
    <Checkbox isSelected={ownerInstalls} onChange={(checked) => { setOwnerInstalls(checked); resetImage(); }}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("由所有者选择系统并安装")}</Checkbox.Content></Checkbox>
    <StatePanel loading={resources.loading} error={resources.error} onRetry={resources.reload} />
    {resources.data ? <div className="grid gap-3 sm:grid-cols-2">
      <SelectField label="存储" isRequired isDisabled={!storageOptions.length} placeholder={storageOptions.length ? "选择存储" : "无可用存储"} value={selectedStorageID} onValueChange={(id) => { setStorageID(id); resetImage(); }}>
        {storageOptions.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}
      </SelectField>
      {!ownerInstalls ? <SelectField label="系统镜像" isRequired isDisabled={!imageOptions.length} placeholder={images.data && !imageOptions.length ? "无可用系统镜像" : "选择系统镜像"} value={selectedImageID} onValueChange={(id) => { resetImage(); setImageID(id); }}>
        {imageOptions.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}
      </SelectField> : null}
    </div> : null}
    <StatePanel loading={images.loading} error={images.error} onRetry={images.reload} />
    {ownerInstalls && images.data && !imageOptions.length ? <p className="text-sm text-muted">{t("无可用系统镜像")}</p> : null}
    {!ownerInstalls && image?.timezone_supported ? <GuestTimezoneField value={timezone} defaultTimezone={resources.data?.default_timezone} onChange={setTimezone} /> : null}
    {resources.data ? networks.map((network, index) => <NICFields key={index} index={index} selection={network} onChange={(value) => setNICs((current) => Object.assign(current.slice(), { [index]: value }))} />) : null}
    {!ownerInstalls && supportsSSHKeys && ownerID ? <SSHKeyPicker query={sshKeys} selected={sshKeyIDs} onChange={setSSHKeyIDs} /> : null}
  </ActionDialog>;
}

function optionID(options: InstallOption[], selected?: string, allowEmpty = false) {
  if (selected && options.some((option) => option.id === selected)) return selected;
  return !allowEmpty && options.length === 1 ? options[0].id : "";
}

function networkSelection(entitlement: NICEntitlement, networks: InstallNetworkOption[], kind: ServerKind, selection: NICSelection) {
  const ipv4Mode = entitlement.ipv4_24_units ? "whole_24" : entitlement.ipv4_addresses ? "individual" : "";
  const ipv6Length = entitlement.ipv6_prefix_length;
  const networkID = optionID(networks, selection.networkID);
  const network = networks.find((choice) => choice.id === networkID);
  const ipv4 = network && ipv4Mode ? network.ipv4_prefixes.filter((pool) => pool.allocation_mode === ipv4Mode) : [];
  const delegation = network && ipv6Length && kind === "native_qemu" ? network.ipv6_delegation_prefixes.filter((pool) => pool.delegated_prefix_length === ipv6Length) : [];
  const ipv6 = network && ipv6Length ? network.ipv6_prefixes.filter((pool) => pool.prefix_length === ipv6Length || delegation.length > 0) : [];
  const ipv4ID = optionID(ipv4, selection.ipv4ID, selection.ipv4ID === "");
  const ipv6ID = optionID(ipv6, selection.ipv6ID, selection.ipv6ID === "" || entitlement.ipv6_optional);
  const delegationRequired = Boolean(ipv6ID && ipv6.find((prefix) => prefix.id === ipv6ID)?.prefix_length !== ipv6Length);
  const delegationID = ipv6ID ? optionID(delegation, selection.delegationID, !delegationRequired) : "";
  return {
    choices: networks, ipv4, ipv6, delegation, delegationRequired,
    value: { networkID, ipv4ID, ipv6ID, delegationID },
    ready: Boolean(networkID && (!delegationRequired || delegationID)),
    attachment: {
      network_id: networkID, ipv4_prefix_id: ipv4ID || undefined, ipv6_prefix_id: ipv6ID || undefined,
      ipv6_delegation_prefix_id: delegationID || undefined, firewall: true, rate: { ingress: {}, egress: {}, queues: 0 },
    },
  };
}

function NICFields({ index, selection, onChange }: { index: number; selection: ReturnType<typeof networkSelection>; onChange: (value: NICSelection) => void }) {
  const { t } = useI18n();
  const { choices, value, ipv4, ipv6, delegation, delegationRequired } = selection;
  return <fieldset className="grid gap-3 rounded-lg border border-separator p-3 sm:grid-cols-2">
    <legend className="px-1 text-sm font-medium">{t("网卡 {number}", { number: index + 1 })}</legend>
    <SelectField label="网络" isRequired isDisabled={!choices.length} placeholder={choices.length ? "选择网络" : "无可用网络"} value={value.networkID} onValueChange={(networkID) => onChange({ networkID })}>
      {choices.map((network) => <SelectOption key={network.id} value={network.id}>{network.name}</SelectOption>)}
    </SelectField>
    <NICAddressFields ipv4={ipv4} ipv6={ipv6} delegation={delegation} delegationRequired={delegationRequired} value={value} onChange={onChange} />
  </fieldset>;
}
