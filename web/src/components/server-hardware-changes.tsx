import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";

import type { HardwareChange, ServerDetail } from "../api/portal";
import { useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import type { RouteArea } from "../routes";
import { StatePanel, formatBytes } from "./ui";

type Change = HardwareChange[RouteArea];
type ChangeField = NonNullable<Change["changes"]>[number];

export function ServerHardwareChanges({ server, changes, reload }: {
  server: Pick<ServerDetail[RouteArea], "server" | "allowed_actions">;
  changes: Change[];
  reload: () => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  if (!changes.length) return null;
  const discard = async (change: Change, field?: string) => {
    const query = field ? "?field=" + encodeURIComponent(field) : "";
    if (await mutation.runVoid("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/hardware-changes/" + encodeURIComponent(change.id) + query, { method: "DELETE" })) reload();
  };
  const rows = changes.flatMap((change): { change: Change; field?: ChangeField }[] =>
    change.changes?.length ? change.changes.map((field) => ({ change, field })) : [{ change }]);
  return <Alert className="min-w-0" status="warning">
    <Alert.Content className="min-w-0 flex-1">
      <Alert.Title>{t("需要重启应用")}</Alert.Title>
      <Alert.Description>{t("管理端重启或下次启动时应用；虚拟机内部重启不会应用。")}</Alert.Description>
      <ul className="mt-3 grid w-full min-w-0 gap-2">
        {rows.map(({ change, field }) => <li className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-t border-warning/20 pt-2 text-sm" key={change.id + ":" + (field?.field ?? "device")}>
          <div className="min-w-0 flex-1 break-words">
            {field ? <><span className="font-medium">{t(fieldLabel(field.field))}</span><span className="ml-2">{displayValue(field.field, field.before, t)} → {displayValue(field.field, field.after, t)}</span></> : <span className="font-medium">{t(hardwareAction(change))}</span>}
            {change.device_index !== undefined ? <span> · {t(deviceLabel(change))} {change.device_index}</span> : null}
            {!field && change.volume?.change === "create_attach" ? <span> · {formatBytes(volumeSize(change))}</span> : null}
            {!field && change.growth ? <span> → {formatBytes(change.growth.requested_size)}</span> : null}
            {!field && change.nic?.change === "update" ? <span> · {t("防火墙")} {t(change.nic.firewall_enabled ? "enabled" : "disabled")}</span> : null}
          </div>
          {change.applying ? <span className="text-xs">{t("applying")}</span> : server.allowed_actions.some((action) => action === hardwareAction(change, field)) ? <Button aria-label={t("丢弃变更") + ": " + t(field ? fieldLabel(field.field) : hardwareAction(change))} isDisabled={mutation.pending} size="sm" variant="ghost" onPress={() => void discard(change, field?.field)}>{t("丢弃变更")}</Button> : null}
        </li>)}
      </ul>
      {mutation.error ? <StatePanel loading={false} error={mutation.error} /> : null}
    </Alert.Content>
  </Alert>;
}

export function SavedConfigurationDiff({ changes }: { changes: ChangeField[] }) {
  const { t } = useI18n();
  return <dl className="mt-1 grid min-w-0 gap-1 text-sm">
    {changes.map((field) => <div className="flex min-w-0 flex-wrap gap-x-2" key={field.field}>
      <dt className="text-muted">{t(fieldLabel(field.field))}</dt>
      <dd className="min-w-0 break-words">{displayValue(field.field, field.before, t)} → {displayValue(field.field, field.after, t)}</dd>
    </div>)}
  </dl>;
}

function deviceLabel(change: Change) {
  if (change.type === "server.media.mount" || change.type === "server.media.eject") return "CD/DVD";
  return change.nic ? "网卡" : "磁盘";
}

function volumeSize(change: Change) {
  if ("volume_target" in change && change.volume_target) return change.volume_target.size_bytes;
  return change.volume?.size_bytes ?? "0";
}

function hardwareAction(change: Change, field?: ChangeField): string {
  if (field) {
    switch (field.field) {
      case "media.image": return field.after ? "server.media.mount" : "server.media.eject";
      case "volume.present": return "server.volume.delete";
      case "volume.size_bytes": return "server.volume.grow";
      case "volume.attached": return field.after ? "server.volume.attach" : "server.volume.detach";
      case "nic.present": return "server.nic.delete";
      case "nic.firewall": return "server.nic.update";
      case "nic.ipv4": case "nic.ipv6": return "server.nic.readdress";
      default: if (field.field.startsWith("address/") || field.field.startsWith("block/") || field.field.startsWith("unit/")) return "server.nic.readdress";
    }
  }
  if (change.volume) return "server.volume." + (change.volume.change === "create_attach" ? "create" : change.volume.change);
  if (change.nic) return "server.nic." + (["address_release", "ipv4_block_release"].includes(change.nic.change) ? "readdress" : change.nic.change);
  return change.type;
}

function fieldLabel(field: string) {
  if (field === "media.image") return "镜像";
  if (field.startsWith("address/")) return "IP 地址";
  if (field.startsWith("block/")) return "IPv4 地址块";
  if (field.startsWith("unit/")) return "IPv4 /24 CIDR";
  return ({ "volume.present": "磁盘", "volume.size_bytes": "容量", "volume.attached": "挂接状态", "nic.present": "网卡", "nic.firewall": "防火墙", "nic.ipv4": "IPv4", "nic.ipv6": "IPv6", name: "名称", description: "描述", tags: "标签", vcpus: "vCPU", memory_bytes: "内存", cpu_type: "CPU 模式", firmware: "固件", boot_order: "启动顺序", on_boot: "宿主机启动", guest_agent: "Guest Agent" } as Record<string, string>)[field] ?? field;
}

function displayValue(field: string, value: unknown, t: (key: string) => string): string {
  if ((field === "memory_bytes" || field === "volume.size_bytes") && (typeof value === "string" || typeof value === "number")) return formatBytes(value);
  if (field === "volume.present" || field === "nic.present") return t(value ? "存在" : "删除");
  if (field === "volume.attached") return t(value ? "已挂接" : "未挂接");
  if (typeof value === "boolean") return t(value ? "enabled" : "disabled");
  if (Array.isArray(value)) return value.map(String).join(", ") || "—";
  return value == null || value === "" ? "—" : String(value);
}
