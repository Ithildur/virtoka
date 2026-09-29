import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
import { Radio } from "@heroui/react/radio";
import { RadioGroup } from "@heroui/react/radio-group";
import { ScrollShadow } from "@heroui/react/scroll-shadow";
import { Separator } from "@heroui/react/separator";
import type { FormEvent, ReactNode } from "react";

import type { HostKSMStatus, HostVirtualizationOverrides, QEMUDiskPolicy, QEMUMachineFamily, VirtualizationDefaults } from "../api/types";
import { useI18n } from "../i18n";
import { cpuModelGroups } from "../lib/cpu-models";
import { resolveVirtualizationDefaults } from "../lib/host-settings";
import { parseHostCapacityLimits, type HostCapacityFormValue } from "../lib/host-capacity";
import { useVersionedDraft } from "../lib/versioned-draft";
import { CPUTypeSelect } from "./cpu-type-select";
import { Field } from "./fields";
import { ksmStatusIssue, type KSMPolicyMode } from "./ksm-policy";
import { SelectField, SelectOption } from "./select-field";
import { HelpTip, PageCard, SectionHeader } from "./ui";

const allMachineFamilies: QEMUMachineFamily[] = ["q35", "i440fx", "virt"];
const allDiskBuses: QEMUDiskPolicy["bus"][] = ["virtio", "scsi", "sata"];
const allIOEngines: QEMUDiskPolicy["io"][] = ["threads", "native", "io_uring"];
const followGlobalValue = "__follow_global__";
const settingHelp = {
  balloon: "动态调整分配内存，需来宾支持内存气球驱动。",
  cpuType: "迁移目标必须支持所选 CPU 模型。",
  discard: "回收来宾已释放的存储块。",
  diskBus: "设置新建系统盘使用的默认磁盘总线。",
  diskCache: "unsafe 缓存模式可能造成数据丢失。",
  guestAgent: "来宾系统须安装 QEMU Guest Agent。",
  ioEngine: "I/O 后端受宿主机和缓存模式限制。",
  ioThread: "为系统盘分配独立的 I/O 线程。",
  ksm: "合并相同的内存页以降低宿主机内存占用。",
  lxcOnBoot: "宿主机启动后自动启动容器。",
  machineFamily: "仅可选择宿主机支持的芯片组。",
  networkQueues: "自动模式使用虚拟化后端默认值。",
  qemuOnBoot: "宿主机启动后自动启动虚拟机。",
  ssd: "向客户机报告非旋转磁盘。VirtIO Block 不支持此项。",
} as const;

type VirtualizationInheritance = {
  global: VirtualizationDefaults;
  overrides: HostVirtualizationOverrides;
  onChange: (overrides: HostVirtualizationOverrides) => void;
};

type KSMPolicyControl = {
  value: KSMPolicyMode;
  globalEnabled?: boolean;
  effectiveEnabled: boolean;
  actual?: HostKSMStatus | null;
  onChange: (value: KSMPolicyMode) => void;
};

type SchedulingCapacityControl = {
  value: HostCapacityFormValue;
  logicalCPUs: string;
  physicalMemory: string;
  zfsARC?: { size: string; maximum: string };
  physicalStorage: string;
  onChange: (value: HostCapacityFormValue) => void;
};

export function useVirtualizationDefaultsForm(
  sourceKey: string,
  value: VirtualizationDefaults | null,
  revision: number | null,
) {
  return useVersionedDraft(sourceKey, value, revision, sameDefaults);
}

export function useHostVirtualizationDefaultsForm(
  sourceKey: string,
  overrides: HostVirtualizationOverrides | null,
  revision: number | null,
  global: VirtualizationDefaults | null,
) {
  const form = useVersionedDraft(sourceKey, overrides, revision, sameOverrides);
  return {
    ...form,
    value: form.draft && global ? resolveVirtualizationDefaults(global, form.draft) : null,
  };
}

export function VirtualMachineSettingsForm({
  title = "虚拟机默认设置",
  capacity,
  ksmPolicy,
  hostSettings,
  value,
  inheritance,
  canEdit,
  dirty,
  stale,
  pending,
  error,
  cpuTypes,
  machineFamilies,
  diskBuses,
  ioEngines,
  ioThreadSupported,
  showLXC,
  onChange,
  onReset,
  onClearError,
  onSubmit,
}: {
  title?: string;
  capacity?: SchedulingCapacityControl;
  ksmPolicy?: KSMPolicyControl;
  hostSettings?: ReactNode;
  value: VirtualizationDefaults;
  inheritance?: VirtualizationInheritance;
  canEdit: boolean;
  dirty: boolean;
  stale: boolean;
  pending: boolean;
  error: string | null;
  cpuTypes?: readonly string[];
  machineFamilies?: QEMUMachineFamily[];
  diskBuses?: QEMUDiskPolicy["bus"][];
  ioEngines?: QEMUDiskPolicy["io"][];
  ioThreadSupported?: boolean;
  showLXC?: boolean;
  onChange: (value: VirtualizationDefaults) => void;
  onReset: () => void;
  onClearError: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}) {
  const { t } = useI18n();
  const issue = defaultsIssue(value, cpuTypes, machineFamilies, diskBuses, ioEngines, ioThreadSupported);
  const capacityIssue = capacity && !parseHostCapacityLimits(capacity.value.vcpus, capacity.value.memoryMB, capacity.value.storageGB)
    ? "容量上限必须是 0 或正整数，内存单位为 MB，存储单位为 GB。"
    : null;
  const ksmIssue = ksmPolicy ? ksmStatusIssue(ksmPolicy.actual, ksmPolicy.effectiveEnabled) : null;
  const change = (next: VirtualizationDefaults) => {
    onClearError();
    onChange(next);
  };
  const reset = () => {
    onClearError();
    onReset();
  };

  return (
    <PageCard>
      <SectionHeader title={title} />
      <form className="min-w-0" onSubmit={(event) => {
        if (issue || capacityIssue) {
          event.preventDefault();
          return;
        }
        onSubmit(event);
      }}>
        {stale || error || issue || capacityIssue || ksmIssue ? (
          <div className="grid gap-2 p-4 pb-0">
            {stale ? <p className="rounded-lg bg-warning-soft px-3 py-2 text-sm text-warning-soft-foreground" role="alert">{t("配置已在其他位置更新。放弃本地更改后可载入最新值。")}</p> : null}
            {error ? <p className="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger-soft-foreground" role="alert">{error}</p> : null}
            {issue ? <p className="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger-soft-foreground" role="alert">{t(issue)}</p> : null}
            {capacityIssue ? <p className="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger-soft-foreground" role="alert">{t(capacityIssue)}</p> : null}
            {ksmIssue ? <p className="rounded-lg bg-warning-soft px-3 py-2 text-sm text-warning-soft-foreground" role="status">{t(ksmIssue)}</p> : null}
          </div>
        ) : null}
        {capacity ? (
          <>
            <SchedulingCapacityEditor capacity={{ ...capacity, onChange: (next) => { onClearError(); capacity.onChange(next); } }} disabled={!canEdit || pending || stale} />
            <Separator variant="tertiary" />
          </>
        ) : null}
        {hostSettings}
        <VirtualizationDefaultsEditor
          value={value}
          issue={issue}
          inheritance={inheritance ? { ...inheritance, onChange: (next) => { onClearError(); inheritance.onChange(next); } } : undefined}
          cpuTypes={cpuTypes}
          machineFamilies={machineFamilies}
          diskBuses={diskBuses}
          ioEngines={ioEngines}
          ioThreadSupported={ioThreadSupported}
          showLXC={showLXC}
          ksmPolicy={ksmPolicy ? { ...ksmPolicy, onChange: (next) => { onClearError(); ksmPolicy.onChange(next); } } : undefined}
          disabled={!canEdit || pending || stale}
          onChange={change}
        />
        {canEdit ? (
          <>
            <Separator variant="tertiary" />
            <div className="flex flex-wrap items-center justify-end gap-2 px-4 py-3 sm:px-5 lg:px-6">
              {dirty || stale ? <Button isDisabled={pending} size="sm" variant="ghost" onPress={reset}>{t("放弃更改")}</Button> : null}
              <Button isDisabled={!dirty || stale || Boolean(issue) || Boolean(capacityIssue)} isPending={pending} size="sm" type="submit">{t(inheritance ? "保存宿主机设置" : "保存默认值")}</Button>
            </div>
          </>
        ) : null}
      </form>
    </PageCard>
  );
}

function SchedulingCapacityEditor({ capacity, disabled }: { capacity: SchedulingCapacityControl; disabled: boolean }) {
  const { t } = useI18n();
  const change = (field: keyof HostCapacityFormValue, value: string) => capacity.onChange({ ...capacity.value, [field]: value });
  const physicalMemoryDescription = t("当前物理值：{value}", { value: capacity.physicalMemory });
  const zfsARCUsage = capacity.zfsARC ? t("ZFS ARC 占用：{value}", { value: capacity.zfsARC.size }) : "";
  const zfsARCDescription = capacity.zfsARC
    ? `${t("ZFS ARC 当前占用：{value}", { value: capacity.zfsARC.size })}；${t("ZFS ARC 当前上限：{value}", { value: capacity.zfsARC.maximum })}。${t("ARC 是可回收缓存，容量上限仍按物理内存设置。")}`
    : "";
  return (
    <SettingsBand hint="0 表示不限制" title="调度容量">
      <div className="grid min-w-0 gap-4 md:grid-cols-3">
        <div className="min-w-0 max-w-xs">
          <Field disabled={disabled} label="总 vCPU 上限" required type="number" value={capacity.value.vcpus} error={capacity.value.vcpus && !parseHostCapacityLimits(capacity.value.vcpus, "0", "0") ? "请输入有效的非负整数。" : undefined} description={t("当前逻辑处理器：{value}", { value: capacity.logicalCPUs })} onChange={(value) => change("vcpus", value)} />
        </div>
        <div className="min-w-0 max-w-xs">
          <div className="grid min-w-0 gap-1">
            <Field
              disabled={disabled}
              label="总内存上限（MB）"
              required
              type="number"
              value={capacity.value.memoryMB}
              error={capacity.value.memoryMB && !parseHostCapacityLimits("0", capacity.value.memoryMB, "0") ? "请输入有效的非负整数。" : undefined}
              onChange={(value) => change("memoryMB", value)}
            />
            <div className="flex min-w-0 items-center gap-1 text-xs text-muted">
              <span className="min-w-0 wrap-break-word">
                <span className="whitespace-nowrap">{physicalMemoryDescription}</span>
                {capacity.zfsARC ? <span className="whitespace-nowrap"> | {zfsARCUsage}</span> : null}
              </span>
              {capacity.zfsARC ? (
                <HelpTip description={zfsARCDescription} label="ZFS ARC 内存详情" />
              ) : null}
            </div>
          </div>
        </div>
        <div className="min-w-0 max-w-xs">
          <Field disabled={disabled} label="总存储上限（GB）" required type="number" value={capacity.value.storageGB} error={capacity.value.storageGB && !parseHostCapacityLimits("0", "0", capacity.value.storageGB) ? "请输入有效的非负整数。" : undefined} description={t("允许的磁盘存储：{value}", { value: capacity.physicalStorage })} onChange={(value) => change("storageGB", value)} />
        </div>
      </div>
    </SettingsBand>
  );
}

function VirtualizationDefaultsEditor({
  value,
  issue,
  inheritance,
  cpuTypes = [],
  machineFamilies = allMachineFamilies,
  diskBuses = allDiskBuses,
  ioEngines = allIOEngines,
  ioThreadSupported = true,
  showLXC = true,
  ksmPolicy,
  disabled = false,
  onChange,
}: {
  value: VirtualizationDefaults;
  issue?: string | null;
  inheritance?: VirtualizationInheritance;
  cpuTypes?: readonly string[];
  machineFamilies?: QEMUMachineFamily[];
  diskBuses?: QEMUDiskPolicy["bus"][];
  ioEngines?: QEMUDiskPolicy["io"][];
  ioThreadSupported?: boolean;
  showLXC?: boolean;
  ksmPolicy?: KSMPolicyControl;
  disabled?: boolean;
  onChange: (value: VirtualizationDefaults) => void;
}) {
  const { t } = useI18n();
  const updateQEMU = (patch: Partial<VirtualizationDefaults["qemu"]>) => onChange({
    ...value,
    qemu: { ...value.qemu, ...patch },
  });
  const updateDisk = (patch: Partial<QEMUDiskPolicy>) => updateQEMU({
    system_disk: { ...value.qemu.system_disk, ...patch },
  });
  const updateQEMUOverrides = (patch: Partial<HostVirtualizationOverrides["qemu"]>) => {
    if (!inheritance) return;
    inheritance.onChange({
      ...inheritance.overrides,
      qemu: { ...inheritance.overrides.qemu, ...patch },
    });
  };
  const updateDiskOverrides = (patch: Partial<HostVirtualizationOverrides["qemu"]["system_disk"]>) => {
    if (!inheritance) return;
    updateQEMUOverrides({ system_disk: { ...inheritance.overrides.qemu.system_disk, ...patch } });
  };
  const nativeIO = value.qemu.system_disk.io === "native";
  const directCache = value.qemu.system_disk.cache === "none" || value.qemu.system_disk.cache === "directsync";

  return (
    <div className="min-w-0">
      <SettingsBand title="计算与机型">
        <SettingRow description={settingHelp.cpuType} label="CPU 模型" error={issue?.includes("CPU 模型") ? issue : undefined}>
          <InheritedControl
            disabled={disabled}
            globalLabel={inheritance?.global.qemu.cpu_type}
            inherited={inheritance ? inheritance.overrides.qemu.cpu_type === undefined : false}
            onChange={inheritance ? (inherited) => updateQEMUOverrides({ cpu_type: inherited ? undefined : value.qemu.cpu_type }) : undefined}
          >
            <div className="flex max-w-2xl flex-col items-start gap-2 sm:flex-row sm:items-center">
              <div className="w-full min-w-0 flex-1">
                <CPUTypeSelect isDisabled={disabled} isInvalid={issue?.includes("CPU 模型")} types={cpuTypes} value={value.qemu.cpu_type} onChange={(cpuType) => inheritance ? updateQEMUOverrides({ cpu_type: cpuType }) : updateQEMU({ cpu_type: cpuType })} />
              </div>
              <SupportedCPUModels models={cpuTypes} />
            </div>
          </InheritedControl>
        </SettingRow>
        <ChoiceField
          description={settingHelp.machineFamily}
          disabled={disabled}
          globalValue={inheritance?.global.qemu.machine_family}
          label="机型"
          error={issue?.includes("不支持所选机型") ? issue : undefined}
          options={machineFamilies.map((family) => ({ label: family, value: family }))}
          value={inheritance ? inheritance.overrides.qemu.machine_family : value.qemu.machine_family}
          onValueChange={(machineFamily) => inheritance ? updateQEMUOverrides({ machine_family: machineFamily as QEMUMachineFamily | undefined }) : updateQEMU({ machine_family: machineFamily as QEMUMachineFamily })}
        />
        <div className="grid min-w-0 gap-x-10 md:grid-cols-2 xl:max-w-4xl">
          <SettingBoolean description={settingHelp.qemuOnBoot} disabled={disabled} globalValue={inheritance?.global.qemu.on_boot} label="QEMU 自动启动" value={inheritance ? inheritance.overrides.qemu.on_boot : value.qemu.on_boot} onChange={(onBoot) => inheritance ? updateQEMUOverrides({ on_boot: onBoot }) : updateQEMU({ on_boot: Boolean(onBoot) })} />
          <SettingBoolean description={settingHelp.guestAgent} disabled={disabled} globalValue={inheritance?.global.qemu.guest_agent} label="QEMU Guest Agent" value={inheritance ? inheritance.overrides.qemu.guest_agent : value.qemu.guest_agent} onChange={(guestAgent) => inheritance ? updateQEMUOverrides({ guest_agent: guestAgent }) : updateQEMU({ guest_agent: Boolean(guestAgent) })} />
          <SettingBoolean description={settingHelp.balloon} disabled={disabled} globalValue={inheritance?.global.qemu.balloon} label="内存气球设备" value={inheritance ? inheritance.overrides.qemu.balloon : value.qemu.balloon} onChange={(balloon) => inheritance ? updateQEMUOverrides({ balloon }) : updateQEMU({ balloon: Boolean(balloon) })} />
          {ksmPolicy ? <SettingBoolean description={settingHelp.ksm} disabled={disabled} globalValue={ksmPolicy.globalEnabled} label="KSM 内存页合并" value={ksmPolicy.value === "global" ? undefined : ksmPolicy.value === "enabled"} onChange={(enabled) => ksmPolicy.onChange(enabled === undefined ? "global" : enabled ? "enabled" : "disabled")} /> : null}
          {showLXC ? <SettingBoolean description={settingHelp.lxcOnBoot} disabled={disabled} globalValue={inheritance?.global.lxc.on_boot} label="容器自动启动" value={inheritance ? inheritance.overrides.lxc.on_boot : value.lxc.on_boot} onChange={(onBoot) => inheritance ? inheritance.onChange({ ...inheritance.overrides, lxc: { on_boot: onBoot } }) : onChange({ ...value, lxc: { on_boot: Boolean(onBoot) } })} /> : null}
        </div>
      </SettingsBand>

      <Separator variant="tertiary" />

      <SettingsBand title="系统盘">
        <ChoiceField
          description={settingHelp.diskBus}
          disabled={disabled}
          globalValue={inheritance?.global.qemu.system_disk.bus}
          label="总线"
          error={issue?.includes("系统盘总线") ? issue : undefined}
          options={diskBuses.map((bus) => ({
            disabled: bus === "virtio" && value.qemu.system_disk.ssd || bus === "sata" && value.qemu.system_disk.io_thread,
            label: diskBusLabel(bus), value: bus,
          }))}
          value={inheritance ? inheritance.overrides.qemu.system_disk.bus : value.qemu.system_disk.bus}
          onValueChange={(bus) => inheritance ? updateDiskOverrides({ bus: bus as QEMUDiskPolicy["bus"] | undefined }) : updateDisk({ bus: bus as QEMUDiskPolicy["bus"] })}
        />
        <ChoiceField
          description={settingHelp.diskCache}
          disabled={disabled}
          globalValue={inheritance?.global.qemu.system_disk.cache}
          label="缓存模式"
          error={issue?.startsWith("native I/O") ? issue : undefined}
          options={["none", "writeback", "writethrough", "directsync", "unsafe"].map((cache) => ({
            disabled: nativeIO && cache !== "none" && cache !== "directsync", label: cache, value: cache,
          }))}
          value={inheritance ? inheritance.overrides.qemu.system_disk.cache : value.qemu.system_disk.cache}
          onValueChange={(cache) => inheritance ? updateDiskOverrides({ cache: cache as QEMUDiskPolicy["cache"] | undefined }) : updateDisk({ cache: cache as QEMUDiskPolicy["cache"] })}
        />
        <ChoiceField
          description={settingHelp.ioEngine}
          disabled={disabled}
          globalValue={inheritance?.global.qemu.system_disk.io}
          label="I/O 引擎"
          error={issue?.includes("I/O 引擎") ? issue : undefined}
          options={ioEngines.map((engine) => ({ disabled: engine === "native" && !directCache, label: engine, value: engine }))}
          value={inheritance ? inheritance.overrides.qemu.system_disk.io : value.qemu.system_disk.io}
          onValueChange={(io) => inheritance ? updateDiskOverrides({ io: io as QEMUDiskPolicy["io"] | undefined }) : updateDisk({ io: io as QEMUDiskPolicy["io"] })}
        />
        <div className="grid min-w-0 gap-x-10 md:grid-cols-2 xl:max-w-4xl">
          <SettingBoolean description={settingHelp.discard} disabled={disabled} globalValue={inheritance?.global.qemu.system_disk.discard} label="Discard / Unmap" value={inheritance ? inheritance.overrides.qemu.system_disk.discard : value.qemu.system_disk.discard} onChange={(discard) => inheritance ? updateDiskOverrides({ discard }) : updateDisk({ discard: Boolean(discard) })} />
          <SettingBoolean
            description={settingHelp.ssd}
            disabled={disabled || value.qemu.system_disk.bus === "virtio" && !value.qemu.system_disk.ssd}
            globalValue={inheritance?.global.qemu.system_disk.ssd}
            label="SSD 仿真"
            error={issue?.includes("SSD 仿真") ? issue : undefined}
            value={inheritance ? inheritance.overrides.qemu.system_disk.ssd : value.qemu.system_disk.ssd}
            onChange={(ssd) => inheritance ? updateDiskOverrides({ ssd }) : updateDisk({ ssd: Boolean(ssd) })}
          />
          <SettingBoolean
            description={settingHelp.ioThread}
            disabled={disabled || !value.qemu.system_disk.io_thread && (!ioThreadSupported || value.qemu.system_disk.bus === "sata")}
            globalValue={inheritance?.global.qemu.system_disk.io_thread}
            label="独立 I/O 线程"
            error={issue?.includes("I/O 线程") ? issue : undefined}
            value={inheritance ? inheritance.overrides.qemu.system_disk.io_thread : value.qemu.system_disk.io_thread}
            onChange={(ioThread) => inheritance ? updateDiskOverrides({ io_thread: ioThread }) : updateDisk({ io_thread: Boolean(ioThread) })}
          />
        </div>
      </SettingsBand>

      <Separator variant="tertiary" />

      <SettingsBand title="网络">
        <LabeledSelect description={settingHelp.networkQueues} disabled={disabled} globalLabel={inheritance ? t(queueLabel(inheritance.global.qemu.network_queues)) : undefined} label="VirtIO 队列数" value={inheritance ? inheritance.overrides.qemu.network_queues === undefined ? undefined : String(inheritance.overrides.qemu.network_queues) : String(value.qemu.network_queues)} onValueChange={(queues) => inheritance ? updateQEMUOverrides({ network_queues: queues === undefined ? undefined : Number(queues) }) : updateQEMU({ network_queues: Number(queues) })}>
          <SelectOption value="0">{t("自动")}</SelectOption>
          {[1, 2, 4, 8, 16, 32, 64].map((queues) => <SelectOption key={queues} value={String(queues)}>{String(queues)}</SelectOption>)}
        </LabeledSelect>
      </SettingsBand>
    </div>
  );
}

function SupportedCPUModels({ models }: { models: readonly string[] }) {
  const { t } = useI18n();
  const groups = cpuModelGroups(models);
  const count = groups.reduce((total, group) => total + group.models.length, 0);
  return (
    <Modal>
      <Button isDisabled={count === 0} type="button" variant="secondary">
        {t("查看支持的 CPU 模型")}
      </Button>
      <Modal.Backdrop>
        <Modal.Container placement="auto" size="md">
          <Modal.Dialog>
            <Modal.CloseTrigger aria-label={t("关闭")} />
            <Modal.Header>
              <Modal.Heading>{t("支持的 CPU 模型")}</Modal.Heading>
              <p className="mt-1 text-sm text-muted">{t("共 {count} 个可选模型。", { count })}</p>
            </Modal.Header>
            <Modal.Body>
              <ScrollShadow className="max-h-[min(60vh,28rem)] overflow-y-auto pr-2">
                <div className="space-y-4">
                  {groups.map(({ vendor, models: groupModels }) => <section key={vendor}>
                    <h3 className="mb-2 text-sm font-medium text-muted">{vendor === "Other" ? t("其他") : vendor}</h3>
                    <ul className="grid gap-2 sm:grid-cols-2">
                      {groupModels.map(({ value }) => <li className="rounded-lg bg-surface-secondary px-3 py-2 font-mono text-sm" key={value}>{value}</li>)}
                    </ul>
                  </section>)}
                </div>
              </ScrollShadow>
            </Modal.Body>
            <Modal.Footer>
              <Button slot="close" variant="secondary">{t("关闭")}</Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </Modal.Backdrop>
    </Modal>
  );
}

function SettingsBand({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  const { t } = useI18n();
  return (
    <section className="grid min-w-0 content-start gap-4 px-4 py-5 sm:px-5 lg:grid-cols-[11.5rem_minmax(0,1fr)] lg:gap-8 lg:px-6 lg:py-6">
      <div className="pt-0.5">
        <h3 className="text-sm font-semibold leading-5 text-foreground">{t(title)}</h3>
        {hint ? <p className="mt-1 text-xs leading-4 text-muted">{t(hint)}</p> : null}
      </div>
      <div className="grid min-w-0 w-full max-w-5xl content-start gap-3">{children}</div>
    </section>
  );
}

function SettingRow({ label, description, children, error }: { label: string; description: string; children: ReactNode; error?: string }) {
  const { t } = useI18n();
  return (
    <div className="grid min-w-0 items-center gap-x-3 gap-y-1.5 md:grid-cols-[12rem_minmax(0,1fr)]">
      <div className="flex w-fit max-w-full min-w-0 items-center gap-1.5">
        <span className="min-w-0 whitespace-nowrap text-sm leading-5 text-foreground">{t(label)}</span>
        <HelpTip description={description} label={label} />
      </div>
      <div className="min-w-0 md:col-start-2 md:row-start-1">{children}{error ? <p className="mt-1 text-xs text-danger" role="alert">{t(error)}</p> : null}</div>
    </div>
  );
}

function ChoiceField({ label, description, value, globalValue, options, disabled, onValueChange, error }: {
  label: string;
  description: string;
  value: string | undefined;
  globalValue?: string;
  options: Array<{ disabled?: boolean; label: string; value: string }>;
  disabled: boolean;
  onValueChange: (value: string | undefined) => void;
  error?: string;
}) {
  const { t } = useI18n();
  const inherited = globalValue !== undefined && value === undefined;
  return (
    <SettingRow description={description} label={label} error={error}>
      <RadioGroup aria-label={t(label)} className="flex flex-wrap gap-x-5 gap-y-1" isDisabled={disabled} isInvalid={error ? true : undefined} orientation="horizontal" value={inherited ? followGlobalValue : value} onChange={(next) => onValueChange(next === followGlobalValue ? undefined : next)}>
        {globalValue !== undefined ? <Radio value={followGlobalValue}><Radio.Content className="min-h-11"><Radio.Control><Radio.Indicator /></Radio.Control>{t("跟随全局")}<span className="text-xs text-muted">{globalValue}</span></Radio.Content></Radio> : null}
        {options.map((option) => (
          <Radio isDisabled={option.disabled} key={option.value} value={option.value}>
            <Radio.Content className="min-h-11">
              <Radio.Control><Radio.Indicator /></Radio.Control>
              {option.label}
            </Radio.Content>
          </Radio>
        ))}
      </RadioGroup>
    </SettingRow>
  );
}

function LabeledSelect({ label, description, disabled = false, value, globalLabel, children, onValueChange }: {
  label: string;
  description: string;
  disabled?: boolean;
  value: string | undefined;
  globalLabel?: string;
  children: ReactNode;
  onValueChange: (value: string | undefined) => void;
}) {
  const { t } = useI18n();
  const selected = globalLabel !== undefined && value === undefined ? followGlobalValue : value ?? "";
  return <SettingRow description={description} label={label}><div className="w-full max-w-xs"><SelectField aria-label={t(label)} isDisabled={disabled} value={selected} onValueChange={(next) => onValueChange(next === followGlobalValue ? undefined : next)}>{globalLabel !== undefined ? <SelectOption value={followGlobalValue}><span>{t("跟随全局")}<span className="ml-2 text-xs text-muted">{globalLabel}</span></span></SelectOption> : null}{children}</SelectField></div></SettingRow>;
}

function SettingBoolean({ label, description, value, globalValue, disabled = false, onChange, error }: {
  label: string;
  description: string;
  value: boolean | undefined;
  globalValue?: boolean;
  disabled?: boolean;
  onChange: (value: boolean | undefined) => void;
  error?: string;
}) {
  const { t } = useI18n();
  const selected = globalValue !== undefined && value === undefined ? followGlobalValue : value ? "enabled" : "disabled";
  return (
    <div className="grid min-w-0 gap-1.5 py-1.5">
      <div className="flex w-fit max-w-full min-w-0 items-center gap-1.5">
        <span className={`min-w-0 whitespace-nowrap text-sm leading-5 ${disabled ? "text-muted" : "text-foreground"}`}>{t(label)}</span>
        <HelpTip description={description} label={label} />
      </div>
      <RadioGroup aria-label={t(label)} className="flex flex-wrap gap-x-4 gap-y-1" isDisabled={disabled} isInvalid={error ? true : undefined} orientation="horizontal" value={selected} onChange={(next) => onChange(next === followGlobalValue ? undefined : next === "enabled")}>
        {globalValue !== undefined ? <Radio value={followGlobalValue}><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("跟随全局")}<span className="text-xs text-muted">{t(globalValue ? "开启" : "关闭")}</span></Radio.Content></Radio> : null}
        <Radio value="enabled"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("开启")}</Radio.Content></Radio>
        <Radio value="disabled"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("关闭")}</Radio.Content></Radio>
      </RadioGroup>
      {error ? <p className="text-xs text-danger" role="alert">{t(error)}</p> : null}
    </div>
  );
}

function InheritedControl({ globalLabel, inherited, disabled, children, onChange }: {
  globalLabel?: string;
  inherited: boolean;
  disabled: boolean;
  children: ReactNode;
  onChange?: (inherited: boolean) => void;
}) {
  const { t } = useI18n();
  if (!onChange || globalLabel === undefined) return children;
  return <div className="grid gap-2">
    <RadioGroup aria-label={t("配置来源")} className="flex flex-wrap gap-x-5 gap-y-1" isDisabled={disabled} orientation="horizontal" value={inherited ? "global" : "host"} onChange={(next) => onChange(next === "global")}>
      <Radio value="global"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("跟随全局")}<span className="text-xs text-muted">{globalLabel}</span></Radio.Content></Radio>
      <Radio value="host"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("自定义")}</Radio.Content></Radio>
    </RadioGroup>
    {!inherited ? children : null}
  </div>;
}

function sameDefaults(left: VirtualizationDefaults, right: VirtualizationDefaults) {
  return JSON.stringify(left) === JSON.stringify(right);
}

function sameOverrides(left: HostVirtualizationOverrides, right: HostVirtualizationOverrides) {
  return JSON.stringify(left) === JSON.stringify(right);
}

function queueLabel(value: number) {
  return value === 0 ? "自动" : String(value);
}

function diskBusLabel(bus: QEMUDiskPolicy["bus"]) {
  switch (bus) {
    case "virtio": return "VirtIO Block";
    case "scsi": return "VirtIO SCSI";
    case "sata": return "SATA";
  }
}

function defaultsIssue(
  value: VirtualizationDefaults,
  cpuTypes: readonly string[] | undefined,
  machineFamilies: QEMUMachineFamily[] | undefined,
  diskBuses: QEMUDiskPolicy["bus"][] | undefined,
  ioEngines: QEMUDiskPolicy["io"][] | undefined,
  ioThreadSupported: boolean | undefined,
) {
  const disk = value.qemu.system_disk;
  if (cpuTypes?.length && !cpuTypes.includes(value.qemu.cpu_type)) return "当前宿主机不支持所选 CPU 模型。";
  if (machineFamilies?.length && !machineFamilies.includes(value.qemu.machine_family)) return "当前宿主机不支持所选机型。";
  if (diskBuses?.length && !diskBuses.includes(disk.bus)) return "当前宿主机不支持所选系统盘总线。";
  if (ioEngines?.length && !ioEngines.includes(disk.io)) return "当前宿主机不支持所选 I/O 引擎。";
  if (disk.io === "native" && disk.cache !== "none" && disk.cache !== "directsync") return "native I/O 引擎只能配合 none 或 directsync 缓存模式。";
  if (disk.ssd && disk.bus === "virtio") return "VirtIO Block 不支持 SSD 仿真。";
  if (disk.io_thread && disk.bus === "sata") return "SATA 不支持独立 I/O 线程。";
  if (disk.io_thread && ioThreadSupported === false) return "当前宿主机不支持独立 I/O 线程。";
  return null;
}
