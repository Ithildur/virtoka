import type {
  HostTrafficPolicyOverrides,
  HostVirtualizationOverrides,
  TrafficPolicy,
  VirtualizationDefaults,
} from "../api/types";

export function resolveVirtualizationDefaults(
  defaults: VirtualizationDefaults,
  overrides: HostVirtualizationOverrides,
): VirtualizationDefaults {
  const value = structuredClone(defaults);
  const qemu = overrides.qemu;
  const disk = qemu.system_disk;
  if (qemu.cpu_type !== undefined) value.qemu.cpu_type = qemu.cpu_type;
  if (qemu.machine_family !== undefined) value.qemu.machine_family = qemu.machine_family;
  if (qemu.on_boot !== undefined) value.qemu.on_boot = qemu.on_boot;
  if (qemu.guest_agent !== undefined) value.qemu.guest_agent = qemu.guest_agent;
  if (qemu.balloon !== undefined) value.qemu.balloon = qemu.balloon;
  if (disk.bus !== undefined) value.qemu.system_disk.bus = disk.bus;
  if (disk.cache !== undefined) value.qemu.system_disk.cache = disk.cache;
  if (disk.io !== undefined) value.qemu.system_disk.io = disk.io;
  if (disk.discard !== undefined) value.qemu.system_disk.discard = disk.discard;
  if (disk.ssd !== undefined) value.qemu.system_disk.ssd = disk.ssd;
  if (disk.io_thread !== undefined) value.qemu.system_disk.io_thread = disk.io_thread;
  if (qemu.network_queues !== undefined) value.qemu.network_queues = qemu.network_queues;
  if (overrides.lxc.on_boot !== undefined) value.lxc.on_boot = overrides.lxc.on_boot;
  return value;
}

export function resolveTrafficPolicy(
  defaults: TrafficPolicy,
  overrides: HostTrafficPolicyOverrides,
): TrafficPolicy {
  const policy: TrafficPolicy = {
    direction: overrides.direction ?? defaults.direction,
    warning_thresholds_basis_points: [...(overrides.warning_thresholds_basis_points ?? defaults.warning_thresholds_basis_points)],
    enforcement: overrides.enforcement ?? defaults.enforcement,
    enforcement_rate_kbps: 0,
  };
  if (policy.enforcement === "rate_limit") {
    policy.enforcement_rate_kbps = overrides.enforcement_rate_kbps ?? defaults.enforcement_rate_kbps;
  }
  return policy;
}

export function isVirtualizationDefaults(value: unknown): value is VirtualizationDefaults {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const defaults = value as Partial<VirtualizationDefaults>;
  const qemu = defaults.qemu;
  const disk = qemu?.system_disk;
  return defaults.schema_version === 2 && typeof qemu?.cpu_type === "string" &&
    ["q35", "i440fx", "virt"].includes(qemu.machine_family ?? "") &&
    typeof qemu.on_boot === "boolean" && typeof qemu.guest_agent === "boolean" &&
    typeof qemu.balloon === "boolean" && Number.isInteger(qemu.network_queues) &&
    ["virtio", "scsi", "sata"].includes(disk?.bus ?? "") &&
    ["none", "writeback", "writethrough", "directsync", "unsafe"].includes(disk?.cache ?? "") &&
    ["threads", "native", "io_uring"].includes(disk?.io ?? "") &&
    typeof disk?.discard === "boolean" && typeof disk?.ssd === "boolean" && typeof disk?.io_thread === "boolean" &&
    !(disk.ssd && disk.bus === "virtio") && !(disk.io_thread && disk.bus === "sata") &&
    !(disk.io === "native" && disk.cache !== "none" && disk.cache !== "directsync") &&
    typeof defaults.lxc?.on_boot === "boolean";
}

export function isTrafficPolicy(value: unknown): value is TrafficPolicy {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const policy = value as Partial<TrafficPolicy>;
  const thresholds = policy.warning_thresholds_basis_points;
  const rate = policy.enforcement_rate_kbps;
  return ["ingress", "egress", "both"].includes(policy.direction ?? "") &&
    Array.isArray(thresholds) && thresholds.length <= 8 &&
    thresholds.every((threshold, index) => Number.isInteger(threshold) && threshold > 0 && threshold <= 10_000 && (index === 0 || threshold > thresholds[index - 1])) &&
    ["none", "rate_limit", "disconnect"].includes(policy.enforcement ?? "") &&
    Number.isInteger(rate) && rate! >= 0 && rate! <= 100_000_000 &&
    (policy.enforcement === "rate_limit" ? rate! > 0 : rate === 0);
}
