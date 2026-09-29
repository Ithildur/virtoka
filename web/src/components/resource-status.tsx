import type { ServerSummary } from "../api/portal";
import type { RouteArea } from "../routes";
import type { HostSummary } from "../api/types";
import { Status } from "./ui";

export function HostStatus({ host }: { host: Pick<HostSummary, "connected" | "maintenance" | "enabled"> }) {
  if (!host.connected) return <Status value="unreachable" label="未连接" />;
  if (host.maintenance) return <Status value="maintenance" />;
  if (!host.enabled) return <Status value="disabled" label="停用" />;
  return <Status value="ready" label="正常" />;
}

export function hostProviderLabel(profile: HostSummary["provider_profile"]) {
  switch (profile) {
    case "pve": return "PVE";
    case "virtfusion": return "VF 兼容";
    default: return "Native QEMU";
  }
}

export function ServerPowerStatus({ server }: { server: Pick<ServerSummary[RouteArea], "installation_pending" | "power_state" | "stale"> }) {
  if (server.installation_pending) return <Status label="待安装" value="pending" />;
  return (
    <>
      <Status kind="power" value={server.power_state} />
      {server.stale ? <Status label="离线" value="stale" /> : null}
    </>
  );
}
