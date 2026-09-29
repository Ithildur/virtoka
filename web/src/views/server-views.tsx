import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Dropdown } from "@heroui/react/dropdown";
import { Label } from "@heroui/react/label";
import { SearchField } from "@heroui/react/search-field";
import { Table } from "@heroui/react/table";
import { Tabs } from "@heroui/react/tabs";
import { Segment } from "@heroui-pro/react/segment";
import { AlertTriangle, Copy, KeyRound, LifeBuoy, Lock, Pause, Play, Power, RotateCw, Square, Trash2, Unlock } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from "react";

import type { BackupSummary, HardwareChange, Operation, OperationStatus, OperationSubmission, ServerAddresses, ServerBackupSchedule, ServerDetail, ServerMediaAssignment, ServerMediaOption, ServerNICDetail, ServerReverseDNSRecord, ServerVolume } from "../api/portal";
import { GiB, MiB, formatBitsPerSecond, formatScaledInteger, scaleDecimal, unsignedInteger } from "../api/quantity";
import type { AuditEvent, BackupPlan, BackupPlanRevision, BackupPlanRevisionOption, BackupRepositorySummary, BackupRestorePlan, ConfigurationEffect, HostSummary, NativeConfig, NativeConfigRolloutPlan, NativeConfigState, NativeNormalizationPlan, Read, Principal, ReinstallImages, RescueImageOption, ServerBackupPlanAssignment, ServerConfiguration, ServerConfigurationPlan, ServerConfigurationValue, ServerNetworkOption, ServerNICAddress, ServerPlanChangeOptions, ServerStorageOption, UserSSHKey } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { AuditActor } from "../components/audit-actor";
import { PageHeader } from "../components/app-shell";
import { usePageTitle } from "../components/appearance-provider";
import { PVEUnlockDialog } from "../components/lifecycle-recovery";
import { Field } from "../components/fields";
import { composeNoticePath } from "../api/maintenance";
import { MaintenanceNotices } from "../components/maintenance-notices";
import { MetricCharts } from "../components/metric-charts";
import { NICAddressFields, type NICSelection } from "../components/nic-address-fields";
import { NICFirewallDialog } from "../components/nic-firewall-dialog";
import { OperationReceipt } from "../components/operation-receipt";
import { ServerPowerStatus } from "../components/resource-status";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { SavedConfigurationDiff, ServerHardwareChanges } from "../components/server-hardware-changes";
import { ServerConsole } from "../components/server-console";
import { GuestTimezoneField, ReinstallDiskFields, ReinstallSSHKey, SSHKeyPicker } from "../components/server-install-fields";
import { RemoteConsole } from "../components/remote-console";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, Detail, DetailGrid, IconButton, JsonBlock, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatBytes, formatDate } from "../components/ui";
import { useAPI, useMutation, usePageAPI, type QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { readStored, writeStored } from "../lib/browser-storage";
import { operationPhase } from "../lib/operation-display";
import { formatScheduleTime, parseScheduleTime, validGuestTimeZone } from "../lib/timezone";
import { navigate, serverPath, serverTabs, type RouteArea, type ServerTab } from "../routes";
import { ServerUsage } from "./usage-view";

const serverTabStorageKey = "virtoka.server.tab";
type ServerTabView = "overview" | "console" | "configuration" | "disks" | "network" | "media" | "metrics" | "usage" | "backups" | "access" | "tasks" | "audit";

const serverTabViews: Record<ServerTab, readonly ServerTabView[]> = {
  overview: ["overview"],
  metrics: ["metrics", "usage"],
  console: ["console"],
  configuration: ["configuration"],
  network: ["network"],
  storage: ["disks", "media"],
  backups: ["backups"],
  access: ["access"],
  activity: ["tasks", "audit"],
};

const serverRefreshMilliseconds = 10_000;

function hardwareRefreshMilliseconds(changes: { items: HardwareChange[RouteArea][] } | null) {
  return changes?.items.some((change) => change.applying) ? 3_000 : serverRefreshMilliseconds;
}

type ServerProps = { id: string; tab: ServerTab; principal: Principal };
type Server = (ServerDetail["admin"] & { area: "admin" }) | (ServerDetail["user"] & { area: "user" });

export function ServerView(props: ServerProps) {
  const area = useRouteArea();
  return area === "admin" ? <ManagementServer {...props} /> : <CustomerServer {...props} />;
}

function useHardwareChanges<T extends HardwareChange[RouteArea]>(server: Server | null) {
  const path = server?.hardware_changes_deferred && !server.installation_pending
    ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/hardware-changes"
    : null;
  return useAPI<{ items: T[] }>(path, hardwareRefreshMilliseconds);
}

function ManagementServer(props: ServerProps) {
  const query = useAPI<ServerDetail["admin"]>("/api/v1/servers/" + encodeURIComponent(props.id), serverRefreshMilliseconds);
  const server = useMemo(() => query.data && { ...query.data, area: "admin" as const }, [query.data]);
  const hardware = useHardwareChanges<HardwareChange["admin"]>(server);
  const pendingConfiguration = hardware.data?.items.find((change) => change.type === "server.configure");
  return <ServerWorkspace {...props} query={query} server={server} hardware={hardware} pendingConfiguration={pendingConfiguration} />;
}

function CustomerServer(props: ServerProps) {
  const query = useAPI<ServerDetail["user"]>("/api/v1/servers/" + encodeURIComponent(props.id), serverRefreshMilliseconds);
  const server = useMemo(() => query.data && { ...query.data, area: "user" as const }, [query.data]);
  const hardware = useHardwareChanges<HardwareChange["user"]>(server);
  return <ServerWorkspace {...props} query={query} server={server} hardware={hardware} />;
}

function ServerWorkspace({ id, tab, principal, query, server, hardware, pendingConfiguration }: ServerProps & {
  query: Pick<QueryState<unknown>, "loading" | "error" | "reload">;
  server: Server | null;
  hardware: QueryState<{ items: HardwareChange[RouteArea][] }>;
  pendingConfiguration?: HardwareChange["admin"];
}) {
  const { t } = useI18n();
  const area = useRouteArea();
  const [installation, setInstallation] = useState<OperationStatus | null>(null);
  const reload = () => { query.reload(); hardware.reload(); };
  const params = new URLSearchParams(window.location.search);
  const currentPath = window.location.pathname + window.location.search;
  const tabParam = params.get("tab");
  const viewParam = params.get("view");
  const cycleID = area === "admin" ? params.get("cycle") : null;
  const hasTabParam = tabParam !== null;
  const hasValidTabParam = tabParam !== null && serverTabs.includes(tabParam as ServerTab);
  const rememberedTab = hasTabParam ? null : storedServerTab();
  const requestedTab = hasTabParam ? tab : rememberedTab ?? "overview";
  const visibleTabs = serverTabs.filter((candidate) => serverTabAllowed(candidate, server));
  const activeTab = visibleTabs.includes(requestedTab) ? requestedTab : "overview";
  const visibleViews = serverTabViews[activeTab].filter((candidate) => serverTabViewAllowed(candidate, server));
  const explicitView = viewParam && serverTabViews[activeTab].includes(viewParam as ServerTabView) ? viewParam as ServerTabView : null;
  const requestedView = hasTabParam ? explicitView ?? visibleViews[0] : storedServerTabView(activeTab) ?? visibleViews[0];
  const activeView = requestedView && visibleViews.includes(requestedView) ? requestedView : visibleViews[0] ?? "overview";
  const tabsRoot = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!server || server.installation_pending || !hasValidTabParam || activeTab !== requestedTab) return;
    writeServerTabPreference(activeTab, activeView);
  }, [activeTab, activeView, hasValidTabParam, requestedTab, server]);

  useEffect(() => {
    if (!server || server.installation_pending) return;
    const next = serverTabPath(id, activeTab, activeView, area, cycleID);
    if (hasTabParam && (!hasValidTabParam || activeTab !== requestedTab)) {
      writeServerTabPreference(activeTab, activeView);
    }
    if (next !== currentPath) navigate(next, true);
  }, [activeTab, activeView, area, currentPath, cycleID, hasTabParam, hasValidTabParam, id, requestedTab, server]);

  useEffect(() => {
    const reveal = () => {
      const selected = tabsRoot.current
        ?.querySelector<HTMLElement>(`[data-slot="tabs-tab"][data-key="${activeTab}"]`);
      const scroller = selected?.closest<HTMLElement>(".tabs__list-container__scroller");
      if (!selected || !scroller) return;
      const selectedRect = selected.getBoundingClientRect();
      const scrollerRect = scroller.getBoundingClientRect();
      scroller.scrollLeft += selectedRect.left + selectedRect.width / 2 -
        (scrollerRect.left + scrollerRect.width / 2);
    };
    const frame = requestAnimationFrame(reveal);
    return () => cancelAnimationFrame(frame);
  }, [activeTab, visibleTabs.length]);
  return (
    <div className="grid gap-3">
      {area === "user" ? <ServerPageTitle name={server?.server.name ?? t("实例详情")} principal={principal} /> : server ? <PageHeader title={server.server.name} /> : null}
      <PageCard>
        <StatePanel loading={query.loading && !server} error={query.error} onRetry={query.reload} />
        {server ? <ServerContextHeader server={server} /> : null}
        {server?.installation_pending ? <PendingInstallActions server={server} principal={principal} reload={reload} onSubmitted={setInstallation} /> : server ? <ServerActions server={server} principal={principal} reload={reload} /> : null}
      </PageCard>
      {server && installation ? <OperationReceipt operation={installation} onDismiss={() => setInstallation(null)} onSettled={reload} /> : null}
      {server ? <MaintenanceNotices serverID={id} /> : null}
      {hardware.error ? <StatePanel loading={false} error={hardware.error} onRetry={hardware.reload} /> : null}
      {server && hardware.data ? <ServerHardwareChanges server={server} changes={hardware.data.items} reload={reload} /> : null}
      {server && !server.installation_pending ? <div className="min-w-0 max-w-full" ref={tabsRoot}><Tabs className="min-w-0 max-w-full" selectedKey={activeTab} variant="secondary" onSelectionChange={(key) => selectServerTab(id, key, server)}><Tabs.ListContainer className="server-detail-tabs sticky z-20 min-w-0 max-w-full bg-background"><Tabs.List aria-label={t("实例详情")}>{visibleTabs.map((item) => <Tabs.Tab key={item} className="w-auto shrink-0 whitespace-nowrap px-3" id={item}>{t(serverTabLabel(item))}<Tabs.Indicator /></Tabs.Tab>)}</Tabs.List></Tabs.ListContainer><Tabs.Panel className="mt-2 min-w-0 max-w-full overflow-hidden rounded-xl border border-border bg-surface p-0 shadow-surface" id={activeTab}><ServerTabContent server={server} tab={activeTab} view={activeView} principal={principal} reload={reload} pendingConfiguration={pendingConfiguration} hardwareReady={Boolean(hardware.data)} /></Tabs.Panel></Tabs></div> : null}
    </div>
  );
}

function ServerPageTitle({ name, principal }: { name: string; principal: Principal }) {
  usePageTitle(name, principal);
  return null;
}

function ServerContextHeader({ server }: { server: Server }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const managed = server.area === "admin" ? server : null;
  const product = server.product_configuration;
  return <>
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-3 px-4 py-3">
      <div className="min-w-0">
        {!managed ? <h1 className="break-words text-base font-semibold tracking-tight">{server.server.name}</h1> : null}
        <p className="mt-0.5 truncate text-xs text-muted">{t(managed?.server.kind ?? "server")}</p>
      </div>
      <div className="flex flex-wrap items-center justify-end gap-1.5">
        <ServerPowerStatus server={server} />
        {managed && managed.server.lifecycle !== "active" && !server.installation_pending ? <Status value={managed.server.lifecycle} /> : null}
        {managed && managed.server.administrative_state !== "enabled" ? <Status value={managed.server.administrative_state} /> : null}
        {managed?.server.suspended && (server.stale || server.power_state !== "paused") ? <Status value="suspended" /> : null}
        {server.server.destructive_lock ? <span className="inline-flex h-6 items-center gap-1 rounded-full bg-warning/10 px-2 text-xs font-medium text-warning"><Lock aria-hidden="true" className="size-3" />{t("操作已锁定")}</span> : null}
      </div>
    </div>
    {!server.installation_pending || managed ? <dl className="grid min-w-0 grid-cols-2 border-t border-separator px-4 sm:grid-cols-4">
      {!managed ? <>
        <ServerContextFact label="vCPU">{product?.vcpus ?? "-"}</ServerContextFact>
        <ServerContextFact label="内存额度">{product ? formatBytes(product.memory_bytes) : "-"}</ServerContextFact>
        <ServerContextFact label="IP">{server.primary_ip || "-"}</ServerContextFact>
      </> : <>
        <ServerContextFact label="所有者">{server.owner_name || "-"}</ServerContextFact>
        <ServerContextFact label="宿主机">{managed.host_id ? <a className="text-accent" href={path("/hosts/" + managed.host_id)}>{managed.host_name || t("宿主机")}</a> : "-"}</ServerContextFact>
        <ServerContextFact label="可用区">{managed.server.availability_zone_id === "availability_zone_default" ? t("默认可用区") : managed.availability_zone_name || "-"}</ServerContextFact>
        <ServerContextFact label="IP">{server.primary_ip || "-"}</ServerContextFact>
      </>}
    </dl> : null}
  </>;
}

function ServerContextFact({ label, children }: { label: string; children: ReactNode }) {
  const { t } = useI18n();
  return <div className="min-w-0 border-b border-separator py-2.5 last:border-b-0 sm:border-b-0"><dt className="text-[11px] text-muted">{t(label)}</dt><dd className="mt-0.5 truncate text-sm font-medium">{children}</dd></div>;
}

function ServerTabContent({ pendingConfiguration, hardwareReady, server, tab, view, principal, reload }: { server: Server; tab: ServerTab; view: ServerTabView; principal: Principal; reload: () => void; pendingConfiguration?: HardwareChange["admin"]; hardwareReady: boolean }) {
  const { t } = useI18n();
  const area = server.area;
  const views = serverTabViews[tab].filter((candidate) => serverTabViewAllowed(candidate, server));
  return <>
    {views.length > 1 ? <div className="flex min-w-0 overflow-x-auto border-b border-separator px-3 py-2"><Segment aria-label={t(serverTabLabel(tab))} className="max-w-full" selectedKey={view} size="sm" variant="ghost" onSelectionChange={(key) => selectServerTabView(server.server.id, tab, key, area)}>{views.map((item) => <Segment.Item className="w-auto shrink-0 px-3" id={item} key={item}>{t(serverTabViewLabel(item))}</Segment.Item>)}</Segment></div> : null}
    <ServerContentPanel server={server} tab={view} principal={principal} reload={reload} pendingConfiguration={pendingConfiguration} hardwareReady={hardwareReady} />
  </>;
}

function ServerContentPanel({ pendingConfiguration, hardwareReady, server, tab, principal, reload }: { server: Server; tab: ServerTabView; principal: Principal; reload: () => void; pendingConfiguration?: HardwareChange["admin"]; hardwareReady: boolean }) {
  const area = server.area;
  switch (tab) {
    case "overview": return <ServerOverview server={server} />;
    case "console": return <ServerConsolePanel server={server} />;
    case "configuration": return server.area === "admin" ? <ConfigurationPanel server={server} principal={principal} reload={reload} pendingConfiguration={pendingConfiguration} hardwareReady={hardwareReady} /> : null;
    case "metrics": return <MetricPanel server={server} />;
    case "usage": return <ServerUsage serverID={server.server.id} role={principal.role} listHref={serverTabPath(server.server.id, "metrics", "usage", area)} />;
    case "tasks": return <ServerTasks server={server} />;
    case "disks": return <ServerVolumes server={server} />;
    case "network": return <ServerNetwork server={server} role={principal.role} />;
    case "media": return <ServerMedia server={server} />;
    case "backups": return <ServerBackups server={server} onPlanAssigned={reload} />;
    case "access": return <ServerAccessPanel server={server} principal={principal} />;
    case "audit": return server.area === "admin" ? <ServerAudit server={server} /> : null;
  }
}

function ServerOverview({ server }: { server: Server }) {
  if (server.stale) return <StatePanel loading={false} error={null} empty="暂无实时指标" />;
  if (!server.metrics) return <StatePanel loading={false} error={null} empty="暂无资源指标" />;
  return <dl className="grid grid-cols-2 px-4 sm:grid-cols-4">
    <OverviewMetric label="CPU">{server.metrics.cpu_basis_points / 100}%</OverviewMetric>
    <OverviewMetric label="已用内存">{formatBytes(server.metrics.memory_used_bytes)}</OverviewMetric>
    <OverviewMetric label="已用磁盘">{formatBytes(server.metrics.disk_used_bytes)}</OverviewMetric>
    <OverviewMetric label="实时网速">{formatBitsPerSecond(server.metrics.rx_bits_per_second + server.metrics.tx_bits_per_second)}</OverviewMetric>
  </dl>;
}

function PendingInstallActions({ server, principal, reload, onSubmitted }: {
  server: Server;
  principal: Principal;
  reload: () => void;
  onSubmitted: (operation: OperationStatus) => void;
}) {
  const { t } = useI18n();
  const area = server.area;
  const path = useAreaPath();
  const mutation = useMutation();
  const [install, setInstall] = useState(false);
  const [cancel, setCancel] = useState(false);
  const [cancelKey] = useState(() => crypto.randomUUID());
  const canCancel = area === "admin" && (principal.role === "administrator" || principal.role === "operator");
  const canInstall = server.allowed_actions.includes("server.install");
  if (!canInstall && !canCancel) return null;
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (await mutation.runVoid("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/preallocation", { method: "DELETE", idempotencyKey: cancelKey })) navigate(path("/servers"), true);
  };
  return <>
    <div className="flex items-center gap-2 border-t border-separator px-4 py-2.5">
      {canInstall ? <Button size="sm" onPress={() => setInstall(true)}>{t("安装系统")}</Button> : null}
      {canCancel ? <Button size="sm" variant="danger-soft" onPress={() => { mutation.setError(null); setCancel(true); }}>{t("取消待安装实例")}</Button> : null}
    </div>
    {install ? <ServerLifecycleActionDialog action="server.install" server={server} onClose={() => setInstall(false)} onSubmitted={(operation) => { onSubmitted(operation); setInstall(false); reload(); }} /> : null}
    <ActionDialog open={cancel} title="取消待安装实例" error={mutation.error} pending={mutation.pending} confirmLabel="取消待安装实例" destructive onClose={() => setCancel(false)} onSubmit={remove}>
      <p className="break-all text-sm font-medium">{server.server.name}</p>
    </ActionDialog>
  </>;
}

function ServerActions({ server, principal, reload }: { server: Server; principal: Principal; reload: () => void }) {
  const area = server.area;
  const { t } = useI18n();
  const mutation = useMutation();
  const credentialMutation = useMutation();
  const [pendingAction, setPendingAction] = useState<string | null>(null);
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [username, setUsername] = useState("root");
  const [password, setPassword] = useState("");
  const [generatePassword, setGeneratePassword] = useState(true);
  const [passwordResetKey, setPasswordResetKey] = useState("");
  const [passwordDelivery, setPasswordDelivery] = useState<{ username: string; password: string } | "reused" | null>(null);
  const [passwordCopyStatus, setPasswordCopyStatus] = useState<"copied" | "error" | null>(null);
  const [submitted, setSubmitted] = useState<OperationStatus | null>(null);
  const [revealedCredential, setRevealedCredential] = useState<{ source_operation_id: string; username: string; password: string } | null>(null);
  const initialCredential = revealedCredential?.source_operation_id === server.credential?.source_operation_id ? revealedCredential : null;
  const [lockOpen, setLockOpen] = useState(false);
  const [pveUnlockOpen, setPVEUnlockOpen] = useState(false);
  const [migrationOpen, setMigrationOpen] = useState(false);
  const [migrationFinishOpen, setMigrationFinishOpen] = useState(false);
  const [planOpen, setPlanOpen] = useState(false);
  const [planRevisionID, setPlanRevisionID] = useState("");
  const [planSearch, setPlanSearch] = useState("");
  const [planReason, setPlanReason] = useState("");
  const [planChange, setPlanChange] = useState<{ effective_at: string; retains_qos?: boolean }>();
  const planMutation = useMutation();
  const migrationFinishMutation = useMutation();
  const managed = server.area === "admin" ? server : null;
  const canManageServer = managed !== null && (principal.role === "administrator" || principal.role === "operator");
  const planOptions = useAPI<ServerPlanChangeOptions>(planOpen ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/plan-change-options?q=" + encodeURIComponent(planSearch) : null);
  const resetPassword = async (event: FormEvent) => {
    event.preventDefault();
    if (passwordDelivery || mutation.pending) return;
    const key = passwordResetKey || crypto.randomUUID();
    setPasswordResetKey(key);
    const result = await mutation.run<OperationSubmission & { reused: boolean; password?: string }>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/password-resets", {
      method: "POST", idempotencyKey: key, body: { username, password: generatePassword ? "" : password, generate: generatePassword },
    });
    if (!result) return;
    setPassword("");
    setRevealedCredential(null);
    setSubmitted(result.operation);
    const delivery = result.password ? { username, password: result.password } : result.reused && generatePassword ? "reused" : null;
    setPasswordDelivery(delivery);
    if (!delivery) closePasswordReset();
  };
  const closePasswordReset = () => {
    setPasswordOpen(false);
    setPassword("");
    setGeneratePassword(true);
    setPasswordResetKey("");
    setPasswordDelivery(null);
    setPasswordCopyStatus(null);
    mutation.setError(null);
  };
  const copyResetPassword = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setPasswordCopyStatus("copied");
    } catch {
      setPasswordCopyStatus("error");
    }
  };
  const revealCredential = async () => {
    credentialMutation.setError(null);
    const result = await credentialMutation.run<{
      credential: { source_operation_id: string; username: string };
      password: string;
    }>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/credential-reveals", { method: "POST", body: {} });
    if (result) setRevealedCredential({ ...result.credential, password: result.password });
  };
  const changePlan = async (event: FormEvent) => {
    event.preventDefault();
    if (!planOptions.data || !planRevisionID || !planReason.trim()) return;
    const result = await planMutation.run<NonNullable<typeof planChange>>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/plan-changes", { method: "POST", body: { plan_revision_id: planRevisionID, reason: planReason.trim() } });
    if (result) {
      setPlanChange(result);
      setPlanOpen(false);
      setPlanRevisionID("");
      setPlanReason("");
      reload();
    }
  };
  const changeDestructiveLock = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ server: { destructive_lock: boolean } }>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/destructive-lock", {
      method: "PUT",
      body: { enabled: !server.server.destructive_lock },
    });
    if (result) {
      setLockOpen(false);
      reload();
    }
  };
  const finishMigration = async (event: FormEvent) => {
    event.preventDefault();
    const result = await migrationFinishMutation.run<OperationSubmission>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/migration-completions",
      { method: "POST", body: {} },
    );
    if (result) {
      setSubmitted(result.operation);
      setMigrationFinishOpen(false);
      reload();
    }
  };
  const actions = server.allowed_actions.filter((action) => ["server.start", "server.shutdown", "server.power_off", "server.reboot", "server.suspend", "server.unsuspend", "server.reinstall", "server.rescue.enter", "server.rescue.exit", "server.migrate", "server.destroy"].includes(action));
  const primaryActions = actions.filter((action) => ["server.start", "server.shutdown", "server.reboot", "server.unsuspend"].includes(action));
  const overflowActions = actions.filter((action) => !primaryActions.includes(action) && action !== "server.migrate");
  const migrationNeedsStart = server.migration?.state !== "running" && server.migration?.auto_start === "failed" &&
    (server.stale || server.power_state !== "running");
  const overflowItems: Array<{ id: string; label: string; danger?: boolean; icon?: ReactNode }> = [
    ...(canManageServer ? [{ id: "notice", label: "发布通知" }] : []),
    ...overflowActions.map((action) => ({
      id: "action:" + action,
      label: actionLabel(action),
      danger: ["server.destroy", "server.power_off", "server.reinstall", "server.rescue.enter"].includes(action),
      icon: actionIcon(action),
    })),
    ...(actions.includes("server.migrate") ? [{ id: "migration", label: "迁移实例", icon: actionIcon("server.migrate") }] : []),
    ...(server.allowed_actions.includes("server.password_reset") ? [{ id: "password", label: "重置密码" }] : []),
    ...(server.allowed_actions.includes("server.credential.read") && server.credential?.purpose === "initial_credential" ? [{ id: "credential", label: "查看初始密码", icon: <KeyRound className="size-4" /> }] : []),
    ...(canManageServer ? [{ id: "plan", label: "变更套餐" }] : []),
    ...(canManageServer && managed.server.kind.startsWith("pve_") ? [{ id: "pve-unlock", label: "解除 PVE 配置锁", danger: true }] : []),
    ...(!server.server.destructive_lock && server.allowed_actions.includes("server.destructive_lock") ? [{ id: "lock", label: "启用操作锁", icon: <Lock className="size-4" /> }] : []),
  ];
  const canConnect = server.allowed_actions.includes("server.console");
  const hasActions = canConnect || server.console_requires_start || primaryActions.length > 0 || overflowItems.length > 0;
  const openServerAction = (action: string) => setPendingAction(action);
  const handleOverflowAction = (key: React.Key) => {
    const action = String(key);
    if (action === "notice") { navigate(composeNoticePath([server.server.id])); return; }
    if (action.startsWith("action:")) {
      openServerAction(action.slice("action:".length));
      return;
    }
    if (action === "password") {
      mutation.setError(null);
      setPasswordResetKey("");
      setPasswordOpen(true);
      return;
    }
    if (action === "migration") {
      setMigrationOpen(true);
      return;
    }
    if (action === "credential") {
      void revealCredential();
      return;
    }
    if (action === "plan") {
      setPlanOpen(true);
      setPlanRevisionID("");
      setPlanChange(undefined);
      planMutation.setError(null);
      return;
    }
    if (action === "lock") {
      mutation.setError(null);
      setLockOpen(true);
    }
    if (action === "pve-unlock") setPVEUnlockOpen(true);
  };
  return (
    <>
      {hasActions ? <div aria-label={t("实例操作")} className="flex flex-wrap items-center gap-2 border-t border-separator px-4 py-2.5" role="group">
        {canConnect ? <ServerConsole serverID={server.server.id} serverName={server.server.name} /> : server.console_requires_start ? <Button isDisabled size="sm" variant="secondary">{t("控制台（启动后可用）")}</Button> : null}
        {server.serial_console_supported ? <ServerConsole serial serverID={server.server.id} serverName={server.server.name} /> : null}
        {primaryActions.map((action) => <Button key={action} size="sm" variant="secondary" onPress={() => openServerAction(action)}>{actionIcon(action)}{t(actionLabel(action))}</Button>)}
        {overflowItems.length ? <Dropdown>
          <Button size="sm" variant="ghost">{t("更多操作")}</Button>
          <Dropdown.Popover className="min-w-48" placement="bottom start">
            <Dropdown.Menu aria-label={t("更多操作")} onAction={handleOverflowAction}>
              {overflowItems.map((item) => <Dropdown.Item key={item.id} id={item.id} textValue={t(item.label)} variant={item.danger ? "danger" : "default"}>{item.icon}<Label>{t(item.label)}</Label></Dropdown.Item>)}
            </Dropdown.Menu>
          </Dropdown.Popover>
        </Dropdown> : null}
      </div> : null}
      {submitted || planChange || credentialMutation.error || initialCredential || server.rescue || server.migration || server.server.destructive_lock ? <div className="space-y-2 border-t border-separator px-4 py-2.5">
        {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={reload} /> : null}
        {planChange ? <Alert className="mb-4" status="success"><Alert.Content><Alert.Description>{t("套餐已于 {time} 变更。", { time: formatDate(planChange.effective_at) })}{planChange.retains_qos && ` ${t("网卡带宽和磁盘 I/O 限速沿用当前设置。")}`}</Alert.Description></Alert.Content></Alert> : null}
        {credentialMutation.error ? <Alert className="mb-4" status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content><Alert.Description>{credentialMutation.error}</Alert.Description></Alert.Content></Alert> : null}
        {initialCredential ? <Alert className="mb-4" status="warning"><Alert.Indicator><KeyRound className="size-4" /></Alert.Indicator><Alert.Content><Alert.Title>{t("初始密码")}</Alert.Title><Alert.Description><span className="block text-xs text-muted">{t("系统用户：{username}", { username: initialCredential.username })}</span><code className="mt-1 block select-all break-all font-mono text-sm text-foreground">{initialCredential.password}</code><span className="mt-1 block text-xs text-muted">{t("来宾系统内修改的密码不在此显示。")}</span></Alert.Description></Alert.Content><Button size="sm" variant="ghost" onPress={() => setRevealedCredential(null)}>{t("隐藏")}</Button></Alert> : null}
        {server.migration ? <Alert className="mb-4 flex-wrap items-start sm:flex-nowrap" status={migrationNeedsStart ? "danger" : "warning"}>
          <Alert.Indicator>{migrationNeedsStart ? <AlertTriangle className="size-4" /> : <RotateCw className="size-4" />}</Alert.Indicator>
          <Alert.Content className="min-w-0 flex-1">
            <Alert.Title>{t("迁移中")}</Alert.Title>
            <Alert.Description>{t(migrationStatusMessage(server))}</Alert.Description>
          </Alert.Content>
          {server.allowed_actions.includes("server.migrate.finish") ? <Button className="w-full shrink-0 basis-full sm:w-auto sm:basis-auto" size="sm" variant="secondary" onPress={() => { migrationFinishMutation.setError(null); setMigrationFinishOpen(true); }}>{t("结束迁移")}</Button> : null}
        </Alert> : null}
        {server.rescue ? <Alert className="mb-4" status={server.rescue.state === "active" ? "warning" : "default"}><Alert.Indicator><LifeBuoy className="size-4" /></Alert.Indicator><Alert.Content><Alert.Title>{t("救援环境")}</Alert.Title><Alert.Description>{t("状态：{state}，到期：{time}", { state: t(server.rescue.state), time: formatDate(server.rescue.expires_at) })}</Alert.Description></Alert.Content></Alert> : null}
        {server.server.destructive_lock ? <div className="mt-4 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-warning/30 bg-warning/5 px-3 py-2">
          <div className="flex min-w-0 items-center gap-2"><Lock className="size-4 shrink-0 text-warning" /><p className="text-sm font-medium">{t("破坏性操作已锁定")}</p></div>
          {server.allowed_actions.includes("server.destructive_lock") ? <Button size="sm" variant="danger-soft" onPress={() => { mutation.setError(null); setLockOpen(true); }}><Unlock className="size-4" />{t("解除锁定")}</Button> : null}
        </div> : null}
      </div> : null}
      <ServerLifecycleActionDialog key={pendingAction ?? "closed"} action={pendingAction} server={server} canGenerateSSHKey={area === "user" && principal.role === "user" && principal.id === server.owner_id} onClose={() => setPendingAction(null)} onSubmitted={(operation) => { setSubmitted(operation); setPendingAction(null); reload(); }} />
      <ActionDialog open={passwordOpen} title={passwordDelivery === "reused" ? "重置请求已受理" : passwordDelivery ? "新密码仅显示一次" : "重置实例密码"} error={mutation.error} pending={mutation.pending} dismissOnly={passwordDelivery !== null} confirmLabel="提交重置" onClose={closePasswordReset} onSubmit={resetPassword}>
        {passwordDelivery === "reused" ? <p className="text-sm">{t("再次重置可生成新密码。")}</p> : passwordDelivery ? <>
          <p className="text-sm text-muted">{t("系统用户：{username}", { username: passwordDelivery.username })}</p>
          <div className="flex min-w-0 flex-wrap items-center justify-between gap-2 rounded-lg bg-surface-secondary p-3">
            <code className="min-w-0 select-all break-all font-mono text-sm text-foreground">{passwordDelivery.password}</code>
            <Button autoFocus type="button" size="sm" variant="secondary" onPress={() => void copyResetPassword(passwordDelivery.password)}><Copy aria-hidden="true" className="size-4" />{t(passwordCopyStatus === "copied" ? "已复制" : "复制密码")}</Button>
          </div>
          <span role="status" className={passwordCopyStatus === "error" ? "text-sm text-danger" : "sr-only"}>{passwordCopyStatus === "error" ? t("复制失败，请手动复制") : passwordCopyStatus === "copied" ? t("已复制") : ""}</span>
        </> : <>
          <Field label="系统用户" value={username} required disabled={mutation.pending} onChange={(value) => { setUsername(value); setPasswordResetKey(""); }} />
          <Checkbox isDisabled={mutation.pending} isSelected={generatePassword} onChange={(selected) => { setGeneratePassword(selected); if (selected) setPassword(""); setPasswordResetKey(""); }}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("随机生成密码")}</Checkbox.Content></Checkbox>
          {generatePassword ? <p className="text-sm text-muted">{t("新密码仅显示一次")}</p> : <Field label="新密码" value={password} type="password" autoComplete="new-password" required disabled={mutation.pending} onChange={(value) => { setPassword(value); setPasswordResetKey(""); }} />}
        </>}
      </ActionDialog>
      <ActionDialog open={lockOpen} title={server.server.destructive_lock ? "解除破坏性操作锁" : "启用破坏性操作锁"} description={server.server.destructive_lock ? "解除后恢复已授权的删除、重装和覆盖恢复操作。" : "锁定销毁、重装、覆盖恢复及磁盘、网卡和备份删除。"} error={mutation.error} pending={mutation.pending} destructive={server.server.destructive_lock} confirmLabel={server.server.destructive_lock ? "解除锁定" : "启用锁定"} onClose={() => { setLockOpen(false); mutation.setError(null); }} onSubmit={changeDestructiveLock}><p className="text-sm">{t("目标实例：")}<strong>{server.server.name}</strong></p></ActionDialog>
      {managed ? <>
        <ActionDialog open={migrationFinishOpen} title="结束迁移" description="永久删除源端副本。" error={migrationFinishMutation.error} pending={migrationFinishMutation.pending} destructive confirmLabel="删除副本并结束迁移" onClose={() => { if (!migrationFinishMutation.pending) { setMigrationFinishOpen(false); migrationFinishMutation.setError(null); } }} onSubmit={finishMigration}><p className="text-sm">{t("目标实例：")}<strong>{server.server.name}</strong></p></ActionDialog>
        <ServerMigrationDialog open={migrationOpen} server={managed} onClose={() => setMigrationOpen(false)} onSubmitted={(operation) => { setMigrationOpen(false); setSubmitted(operation); reload(); }} />
        {pveUnlockOpen ? <PVEUnlockDialog serverID={server.server.id} serverName={server.server.name} onClose={() => setPVEUnlockOpen(false)} onSubmitted={(operation) => { setPVEUnlockOpen(false); setSubmitted(operation); reload(); }} /> : null}
        <ActionDialog open={planOpen} title="变更套餐" description="新流量额度立即生效，已用流量继续计入本周期。" error={planMutation.error || planOptions.error} pending={planMutation.pending || planOptions.loading} confirmDisabled={!planOptions.data || !planRevisionID || !planReason.trim()} confirmLabel="提交变更" onClose={() => { setPlanOpen(false); setPlanRevisionID(""); setPlanSearch(""); setPlanReason(""); planMutation.setError(null); }} onSubmit={changePlan}>
          <Field label="搜索套餐" value={planSearch} onChange={(value) => { setPlanSearch(value); setPlanRevisionID(""); }} />
          <SelectField aria-label="目标套餐版本" placeholder="选择目标套餐" value={planRevisionID} onValueChange={setPlanRevisionID}>{(planOptions.data?.items ?? []).filter((option) => option.id !== managed.plan_revision_id).map((option) => <SelectOption key={option.id} value={option.id}>{option.plan_name + " · r" + option.number}</SelectOption>)}</SelectField>
          <Field label="原因" value={planReason} required onChange={setPlanReason} />
        </ActionDialog>
      </> : null}
    </>
  );
}

function migrationStatusMessage(server: Server) {
  if (server.migration?.state === "running") return "迁移完成前，实例操作已锁定。";
  if (server.migration?.state === "cleaning") return "正在删除源端副本。";
  if (server.migration?.auto_start === "failed") {
    if (server.stale) return "目标实例自动启动失败，当前状态待确认。";
    if (!server.stale && server.power_state === "running") return "目标实例已运行。";
    return "目标实例自动启动失败，请手动启动。";
  }
  return "确认目标实例可用后，可删除源端副本。";
}

function ServerLifecycleActionDialog({ action, server, canGenerateSSHKey = false, onClose, onSubmitted }: {
  action: string | null;
  server: Server;
  canGenerateSSHKey?: boolean;
  onClose: () => void;
  onSubmitted: (operation: OperationStatus) => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const sshKeyMutation = useMutation();
  const serverAPIPath = "/api/v1/servers/" + encodeURIComponent(server.server.id);
  const initialInstall = action === "server.install";
  const installSystem = initialInstall || action === "server.reinstall";
  const systemImages = useAPI<ReinstallImages>(installSystem ? serverAPIPath + (initialInstall ? "/install-images" : "/reinstall-images") : null);
  const rescueImages = usePageAPI<RescueImageOption>(action === "server.rescue.enter" ? serverAPIPath + "/rescue-images?limit=200" : null);
  const [imageID, setImageID] = useState("");
  const [timezone, setTimezone] = useState("");
  const [reinstallSSHKeyIDs, setReinstallSSHKeyIDs] = useState<string[]>([]);
  const [addedSSHKeys, setAddedSSHKeys] = useState<UserSSHKey[]>([]);
  const [reinstallPassword, setReinstallPassword] = useState("");
  const [formatAllDisks, setFormatAllDisks] = useState(false);
  const [rescueImageRevisionID, setRescueImageRevisionID] = useState("");
  const [installKey] = useState(() => initialInstall ? crypto.randomUUID() : undefined);
  const imageOptions = systemImages.data?.items ?? [];
  const image = imageOptions.find((item) => item.id === (imageID || (imageOptions.length === 1 ? imageOptions[0].id : "")));
  const supportsSSHKeys = image?.ssh_key_supported;
  const reinstallSSHKeys = useAPI<{ items: UserSSHKey[] }>(supportsSSHKeys ? serverAPIPath + "/ssh-key-options" : null);
  const savedSSHKeys = reinstallSSHKeys.data?.items;
  const sshKeys = savedSSHKeys && [...savedSSHKeys, ...addedSSHKeys.filter((added) => !savedSSHKeys.some((saved) => saved.id === added.id))];
  const useSSHKeys = Boolean(supportsSSHKeys && reinstallSSHKeyIDs.length);
  const systemReady = Boolean(image && (!image.timezone_supported || validGuestTimeZone(timezone)));
  useEffect(() => {
    if (action === "server.rescue.enter" && !rescueImageRevisionID && rescueImages.data?.items[0]) {
      setRescueImageRevisionID(rescueImages.data.items[0].revision_id);
    }
  }, [action, rescueImageRevisionID, rescueImages.data]);
  useEffect(() => {
    if (action !== "server.reinstall") { setFormatAllDisks(false); setReinstallPassword(""); }
  }, [action]);
  const registerSSHKey = async (name: string, publicKey: string) => {
    const saved = savedSSHKeys?.find((key) => key.public_key === publicKey);
    const key = saved ?? (await sshKeyMutation.run<{ key: UserSSHKey }>("/api/v1/auth/ssh-keys", {
      method: "POST", body: { name, public_key: publicKey },
    }))?.key;
    if (!key) {
      reinstallSSHKeys.reload();
      return false;
    }
    if (!saved) setAddedSSHKeys((keys) => [...keys, key]);
    else sshKeyMutation.setError(null);
    setReinstallSSHKeyIDs((ids) => ids.includes(key.id) ? ids : [...ids, key.id]);
    return true;
  };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!action || sshKeyMutation.pending || (installSystem && !systemReady)) return;
    const body = installSystem ? { image_id: image?.id, timezone: image?.timezone_supported ? timezone.trim() || undefined : undefined, ssh_key_ids: supportsSSHKeys ? reinstallSSHKeyIDs : undefined,
      ...(!initialInstall ? { format_all_disks: formatAllDisks, password: useSSHKeys ? undefined : reinstallPassword || undefined } : {}) }
      : action === "server.rescue.enter" ? { image_revision_id: rescueImageRevisionID } : {};
    const result = await mutation.run<OperationSubmission>(serverAPIPath + "/actions/" + actionEndpoint(action), {
      method: "POST",
      body,
      idempotencyKey: installKey,
    });
    if (result) { setReinstallPassword(""); onSubmitted(result.operation); }
  };
  return <ActionDialog
    open={action !== null}
    title={initialInstall ? "安装系统" : action ? actionLabel(action) : "实例操作"}
    description={actionDescription(action)}
    error={mutation.error || rescueImages.error}
    pending={mutation.pending || sshKeyMutation.pending}
    destructive={["server.destroy", "server.power_off", "server.reinstall", "server.rescue.enter"].includes(action ?? "")}
    confirmDisabled={installSystem && !systemReady || action === "server.rescue.enter" && !rescueImageRevisionID}
    confirmLabel={initialInstall ? "安装系统" : action ? actionLabel(action) : "确认"}
    onClose={onClose}
    onSubmit={submit}
  >
    <p className="break-all text-sm font-medium">{server.server.number ? `#${server.server.number} · ` : ""}{server.server.name}</p>
    {installSystem ? <>
      <StatePanel loading={systemImages.loading} error={systemImages.error} onRetry={systemImages.reload} />
      {systemImages.data ? <SelectField label="系统镜像" isRequired isDisabled={!imageOptions.length || sshKeyMutation.pending} placeholder={imageOptions.length ? "选择系统镜像" : "无可用系统镜像"} value={image?.id ?? ""} onValueChange={(id) => { setImageID(id); setTimezone(""); setReinstallSSHKeyIDs([]); sshKeyMutation.setError(null); }}>
        {imageOptions.map((option) => <SelectOption key={option.id} value={option.id}>{option.name}</SelectOption>)}
      </SelectField> : null}
      {image?.timezone_supported ? <GuestTimezoneField value={timezone} defaultTimezone={systemImages.data?.default_timezone} onChange={setTimezone} /> : null}
      {!initialInstall && image && !useSSHKeys ? <Field label="初始密码" type="password" value={reinstallPassword} onChange={setReinstallPassword} placeholder="留空自动生成" autoComplete="new-password" /> : null}
      {supportsSSHKeys ? <SSHKeyPicker query={{ ...reinstallSSHKeys, data: sshKeys ? { items: sshKeys } : null }} selected={reinstallSSHKeyIDs} onChange={setReinstallSSHKeyIDs}>
        {canGenerateSSHKey && action === "server.reinstall" && sshKeys ? <ReinstallSSHKey serverName={server.server.name} pending={sshKeyMutation.pending} disabled={mutation.pending} atCapacity={sshKeys.length >= 10} error={sshKeyMutation.error} onRegister={registerSSHKey} /> : null}
      </SSHKeyPicker> : null}
      {!initialInstall && image ? <ReinstallDiskFields formatAllDisks={formatAllDisks} onChange={setFormatAllDisks} /> : null}
    </> : null}
    {action === "server.rescue.enter" ? <>
      <SelectField aria-label="救援镜像" placeholder="选择救援镜像" value={rescueImageRevisionID} onValueChange={setRescueImageRevisionID}>
        {(rescueImages.data?.items ?? []).map((option) => <SelectOption key={option.revision_id} value={option.revision_id}>{option.image_name} · r{option.revision} · {t(option.family)}</SelectOption>)}
      </SelectField>
      <PageContinuation hasMore={Boolean(rescueImages.data?.next_cursor)} loading={rescueImages.loadingMore} label="加载更多救援镜像" onLoad={rescueImages.loadMore} />
    </> : null}
  </ActionDialog>;
}

type MigrationMode = "cold" | "hybrid" | "offline" | "online" | "restart";

function ServerMigrationDialog({ open, server, onClose, onSubmitted }: {
  open: boolean;
  server: ServerDetail["admin"];
  onClose: () => void;
  onSubmitted: (operation: Operation["admin"]) => void;
}) {
  const { t } = useI18n();
  const hosts = usePageAPI<HostSummary>(open ? "/api/v1/hosts?limit=200" : null, 30_000);
  const configuration = useAPI<ServerConfiguration>(open ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/configuration" : null);
  const mutation = useMutation();
  const [targetHostID, setTargetHostID] = useState("");
  const [requestedMode, setRequestedMode] = useState<MigrationMode | "">("");
  const [preserveIP, setPreserveIP] = useState(false);
  const [confirmIPChange, setConfirmIPChange] = useState(false);
  const source = hosts.data?.items.find((host) => host.id === server.host_id);
  const targets = useMemo(() => (hosts.data?.items ?? []).filter((host) =>
    migrationTargetEligible(server, source, host)), [hosts.data?.items, server, source]);
  const target = targets.find((host) => String(host.id) === targetHostID);
  const crossProvider = Boolean(source && target && source.profile !== target.profile);
  const modes = migrationModes(server, source, target);
  const mode = modes.some((option) => option.id === requestedMode) ? requestedMode : modes[0]?.id ?? "";
  const sourceMustStop = crossProvider && server.power_state !== "stopped";
  const close = () => {
    setTargetHostID("");
    setRequestedMode("");
    setPreserveIP(false);
    setConfirmIPChange(false);
    mutation.setError(null);
    onClose();
  };
  const submit = async (event: FormEvent, allowIPChange = false) => {
    event.preventDefault();
    if (!target || !mode || !configuration.data?.provider_revision || sourceMustStop) return;
    const result = await mutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/actions/migrate",
      {
        method: "POST",
        body: {
          target_host_id: target.id,
          expected_revision: configuration.data.provider_revision,
          mode,
          preserve_ip: crossProvider && preserveIP,
          ...(allowIPChange ? { allow_ip_change: true } : {}),
        },
      },
      (error) => {
        if (allowIPChange || (error.code !== "pve_migration_ip_change" && error.code !== "native_migration_ip_change")) return false;
        setConfirmIPChange(true);
        return true;
      },
    );
    if (!result) return;
    setTargetHostID("");
    setRequestedMode("");
    setPreserveIP(false);
    setConfirmIPChange(false);
    onSubmitted(result.operation);
  };

  if (confirmIPChange) return <ActionDialog
    key="migration-ip-change"
    open={open}
    compact
    title="迁移并更换 IP"
    description="目标地址池将随机分配新 IP，替换无法保留的地址。"
    error={mutation.error}
    pending={mutation.pending}
    confirmLabel="确认迁移"
    onClose={() => { mutation.setError(null); setConfirmIPChange(false); }}
    onSubmit={(event) => submit(event, true)}
  />;

  return <ActionDialog
    key="migration-target"
    open={open}
    title="迁移实例"
    error={mutation.error || hosts.error || configuration.error}
    pending={mutation.pending || hosts.loading || configuration.loading}
    confirmDisabled={!target || !mode || !configuration.data?.provider_revision || sourceMustStop}
    confirmLabel="开始迁移"
    onClose={close}
    onSubmit={submit}
  >
    <SelectField label="目标宿主机" placeholder="选择目标宿主机" value={targetHostID} isDisabled={mutation.pending} onValueChange={(value) => {
      setTargetHostID(value);
      setRequestedMode("");
      setPreserveIP(false);
      mutation.setError(null);
    }}>
      {targets.map((host) => <SelectOption key={host.id} value={String(host.id)}>{host.name} · {t(host.profile)} · {host.architecture ?? "-"}</SelectOption>)}
    </SelectField>
    <PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多迁移目标" onLoad={hosts.loadMore} />
    {open && !hosts.loading && targets.length === 0 ? <p className="text-sm text-muted">{t("暂无可用的迁移目标")}</p> : null}
    {target && modes.length > 0 ? <SelectField label="迁移方式" value={mode} isDisabled={mutation.pending} onValueChange={(value) => { setRequestedMode(value as MigrationMode); mutation.setError(null); }}>
      {modes.map((option) => <SelectOption key={option.id} value={option.id}>{t(option.label)}</SelectOption>)}
    </SelectField> : null}
    {sourceMustStop ? <Alert status="warning">
      <Alert.Content>
        <Alert.Title>{t("需要关机")}</Alert.Title>
        <Alert.Description>{t("跨平台迁移仅支持已关机的实例。")}</Alert.Description>
      </Alert.Content>
    </Alert> : null}
    {crossProvider && !sourceMustStop ? <fieldset className="grid gap-2">
      <legend className="mb-1 text-sm font-medium">{t("迁移后 IP")}</legend>
      <Checkbox isSelected={preserveIP} onChange={setPreserveIP}>
        <Checkbox.Content className="flex items-start gap-2">
          <Checkbox.Control className="mt-0.5"><Checkbox.Indicator /></Checkbox.Control>
          <span className="grid gap-0.5 text-sm">
            <span>{t("保留当前 IP")}</span>
            <span className="text-xs text-muted">{t(preserveIP ? "目标地址池须能分配原 IP" : "随机分配新 IP。无匹配的可用 IPv6 时，迁移后将不保留 IPv6。")}</span>
          </span>
        </Checkbox.Content>
      </Checkbox>
    </fieldset> : null}
  </ActionDialog>;
}

function migrationTargetEligible(server: ServerDetail["admin"], source: HostSummary | undefined, target: HostSummary) {
  if (!source || source.maintenance || target.id === source.id || target.lifecycle !== "enrolled" || !target.enabled || target.maintenance ||
    !target.capabilities.includes("server.migrate") || !source.capabilities.includes("server.migrate") ||
    !source.architecture || target.architecture !== source.architecture) return false;
  if (source.profile === "pve" && target.profile === "pve") {
    return Boolean(source.pve_cluster_identity) && target.pve_cluster_identity === source.pve_cluster_identity;
  }
  if (source.profile === "native_qemu" && target.profile === "native_qemu") {
    return target.migration_transfer_ready && (server.power_state === "running" ||
      (server.power_state === "stopped" && source.capabilities.includes("data_transfer.serve") && target.capabilities.includes("data_transfer.serve")));
  }
  return server.server.kind !== "pve_lxc" && target.profile !== source.profile &&
    source.capabilities.includes("data_transfer.serve") && target.capabilities.includes("data_transfer.serve") &&
    target.migration_transfer_ready;
}

function migrationModes(server: ServerDetail["admin"], source: HostSummary | undefined, target: HostSummary | undefined): Array<{ id: MigrationMode; label: string }> {
  if (!source || !target) return [];
  if (source.profile !== target.profile) return [{ id: "cold", label: "冷迁移" }];
  if (source.profile === "pve" && target.profile === "pve") {
    if (server.power_state === "stopped") return [{ id: "offline", label: "离线迁移" }];
    if (server.power_state === "running" && server.server.kind === "pve_qemu") return [{ id: "online", label: "在线迁移" }];
    if (server.power_state === "running" && server.server.kind === "pve_lxc") return [{ id: "restart", label: "重启迁移" }];
    return [];
  }
  if (server.power_state === "stopped") return [{ id: "cold", label: "冷迁移" }];
  if (server.power_state === "running") return [{ id: "hybrid", label: "带存储在线迁移" }];
  return [];
}

function OverviewMetric({ label, children }: { label: string; children: ReactNode }) {
  const { t } = useI18n();
  return <div className="min-w-0 py-3"><dt className="text-[11px] text-muted">{t(label)}</dt><dd className="mt-0.5 truncate text-sm font-semibold tabular-nums">{children}</dd></div>;
}

function ServerConsolePanel({ server }: { server: Server }) {
  return <div className="max-w-xl p-4"><RemoteConsole key={server.server.id} serverID={server.server.id} /></div>;
}

function ConfigurationPanel({ pendingConfiguration, hardwareReady, server, principal, reload }: { server: ServerDetail["admin"]; principal: Principal; reload: () => void; pendingConfiguration?: HardwareChange["admin"]; hardwareReady: boolean }) {
  const { t } = useI18n();
  const query = useAPI<ServerConfiguration>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/configuration");
  const mutation = useMutation();
  const policyMutation = useMutation();
  const rolloutMutation = useMutation();
  const normalizationMutation = useMutation();
  const [editorOpen, setEditorOpen] = useState(false);
  const [draft, setDraft] = useState<ServerConfigurationValue | null>(null);
  const [expectedPending, setExpectedPending] = useState("");
  const [previewed, setPreviewed] = useState<{ draft: ServerConfigurationValue; desired: ServerConfigurationValue; plan: ServerConfigurationPlan } | null>(null);
  const plan = previewed?.draft === draft ? previewed.plan : null;
  const [submitted, setSubmitted] = useState<Operation["admin"] | null>(null);
  const [rolloutPlan, setRolloutPlan] = useState<NativeConfigRolloutPlan | null>(null);
  const [normalizationPlan, setNormalizationPlan] = useState<NativeNormalizationPlan | null>(null);
  const isNative = server.server.kind === "native_qemu";
  const nativeState = useAPI<NativeConfigState>(isNative ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/native-config-state" : null);
  const openEditor = () => { if (query.data) { setDraft(structuredClone(pendingConfiguration?.configuration?.desired ?? query.data.current)); setExpectedPending(pendingConfiguration?.id ?? ""); setPreviewed(null); setEditorOpen(true); } };
  const preview = async (event: FormEvent) => {
    event.preventDefault();
    if (!draft) return;
    const desired = configurationForSave(draft);
    const result = await mutation.run<ServerConfigurationPlan>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/configuration-plans", { method: "POST", body: { desired } });
    if (result) setPreviewed({ draft, desired, plan: result });
  };
  const submit = async () => {
    if (!plan || !previewed) return;
    const result = await mutation.run<{ operation: Operation["admin"] }>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/configuration-changes", { method: "POST", body: { current_revision: plan.current_revision, current_provider_revision: plan.current_provider_revision, plan_digest: plan.digest, desired: previewed.desired, expected_pending_id: expectedPending } });
    if (result) { setSubmitted(result.operation); setEditorOpen(false); query.reload(); reload(); }
  };
  const changeTracking = async (policy: NativeConfigState["tracking_policy"]) => {
    if (!nativeState.data || nativeState.data.tracking_policy === policy) return;
    const result = await policyMutation.run<{ state: NativeConfigState }>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/native-config-tracking",
      { method: "PATCH",
        body: { expected_revision: nativeState.data.committed.digest, policy } },
    );
    if (result) nativeState.reload();
  };
  const previewRollout = async () => {
    policyMutation.setError(null);
    const result = await policyMutation.run<NativeConfigRolloutPlan>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/native-config-rollout-plan",
      { method: "GET" },
    );
    if (result) setRolloutPlan(result);
  };
  const submitRollout = async (event: FormEvent) => {
    event.preventDefault();
    if (!rolloutPlan) return;
    const result = await rolloutMutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/native-config-rollouts",
      { method: "POST",
        body: { pending_revision_id: rolloutPlan.pending_revision_id, plan_digest: rolloutPlan.plan.digest } },
    );
    if (result) {
      setSubmitted(result.operation);
      setRolloutPlan(null);
      nativeState.reload();
      query.reload();
    }
  };
  const previewTakeover = async () => {
    normalizationMutation.setError(null);
    const result = await normalizationMutation.run<NativeNormalizationPlan>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/normalization-plans",
      { method: "POST", body: { mode: "takeover" } },
    );
    if (result) setNormalizationPlan(result);
  };
  const submitNormalization = async (event: FormEvent) => {
    event.preventDefault();
    if (!normalizationPlan) return;
    const result = await normalizationMutation.run<{ operation: Operation["admin"] }>(
      "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/normalization-plans/" +
        encodeURIComponent(normalizationPlan.id) + "/execution",
      { method: "POST",
        body: { plan_digest: normalizationPlan.digest } },
    );
    if (result) {
      setSubmitted(result.operation);
      setNormalizationPlan(null);
      nativeState.reload();
      query.reload();
      reload();
    }
  };
  const canChangeAuthority = isNative && (principal.role === "administrator" || principal.role === "operator");
  const panelAuthority = nativeState.data?.configuration_authority === "panel";
  const refreshAppliedConfiguration = (operation: OperationStatus) => {
    if (operation.state !== "succeeded") return;
    query.reload();
    nativeState.reload();
    reload();
  };
  const configMenuItems = [
    ...(canChangeAuthority && nativeState.data?.configuration_authority === "provider" ? [{ id: "authority:takeover", label: "接管配置" }] : []),
    ...(principal.role === "administrator" && panelAuthority && nativeState.data?.tracking_policy !== "pinned" ? [{ id: "track:pinned", label: "固定当前配置" }] : []),
    ...(principal.role === "administrator" && panelAuthority && nativeState.data?.tracking_policy !== "follow_host_safe" ? [{ id: "track:follow_host_safe", label: "跟随安全默认" }] : []),
  ];
  const handleConfigMenuAction = (key: React.Key) => {
    const action = String(key);
    if (action === "authority:takeover") {
      void previewTakeover();
      return;
    }
    if (action === "track:pinned") void changeTracking("pinned");
    if (action === "track:follow_host_safe") void changeTracking("follow_host_safe");
  };
  return (
    <div>
      {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={refreshAppliedConfiguration} /> : null}
      <SectionHeader title="当前配置" action={<div className="flex flex-wrap items-center gap-2">
        {server.allowed_actions.includes("server.configure") ? <Button isDisabled={isNative && !hardwareReady} size="sm" onPress={openEditor}>{t("编辑配置")}</Button> : null}
        {configMenuItems.length ? <Dropdown>
          <Button isDisabled={policyMutation.pending || normalizationMutation.pending} size="sm" variant="secondary">{t("更多配置操作")}</Button>
          <Dropdown.Popover className="min-w-52" placement="bottom end">
            <Dropdown.Menu aria-label={t("更多配置操作")} onAction={handleConfigMenuAction}>
              {configMenuItems.map((item) => <Dropdown.Item key={item.id} id={item.id} textValue={t(item.label)}><Label>{t(item.label)}</Label></Dropdown.Item>)}
            </Dropdown.Menu>
          </Dropdown.Popover>
        </Dropdown> : null}
      </div>} />
      <StatePanel loading={query.loading} error={query.error} onRetry={query.reload} />
      {query.data ? <ConfigurationCurrentView configuration={query.data} nativeState={nativeState.data} /> : null}
      {isNative && (nativeState.loading && !nativeState.data || nativeState.error) ? <StatePanel loading={nativeState.loading} error={nativeState.error} onRetry={nativeState.reload} /> : null}
      {policyMutation.error ? <StatePanel loading={false} error={policyMutation.error} /> : null}
      {normalizationMutation.error && !normalizationPlan ? <StatePanel loading={false} error={normalizationMutation.error} /> : null}
      {principal.role === "administrator" && nativeState.data?.pending ? <Alert className="mx-4 mb-4" status="warning">
        <Alert.Content><Alert.Title>{t("安全默认值待应用")}</Alert.Title><Alert.Description>r{nativeState.data.pending.number} · {t(nativeState.data.pending.source)}</Alert.Description></Alert.Content>
        <Button isPending={policyMutation.pending} size="sm" variant="secondary" onPress={() => void previewRollout()}>{t("应用待处理修订")}</Button>
      </Alert> : null}
      {nativeState.data?.drift && nativeState.data.drift !== "in_sync" ? <Alert className="mx-4 mb-4" status="warning"><Alert.Content><Alert.Title>{t("宿主机配置有偏差")}</Alert.Title><Alert.Description>{t(nativeState.data.drift)}</Alert.Description></Alert.Content></Alert> : null}
      <ActionDialog open={editorOpen && !plan} title="编辑配置" error={mutation.error} pending={mutation.pending} confirmLabel="生成变更计划" onClose={() => { setEditorOpen(false); setPreviewed(null); mutation.setError(null); }} onSubmit={preview}>{draft ? <TypedSpecFields value={draft} onChange={setDraft} /> : null}</ActionDialog>
      <ActionDialog open={editorOpen && plan !== null} title="配置变更" description="配置变更后需重新生成计划。" error={mutation.error} pending={mutation.pending} confirmLabel={isNative ? "保存变更" : "应用变更"} onClose={() => { setPreviewed(null); mutation.setError(null); }} onSubmit={(event) => { event.preventDefault(); void submit(); }}>{plan ? <ConfigurationPlanSummary plan={plan} saved={isNative} /> : null}</ActionDialog>
      <ActionDialog open={rolloutPlan !== null} title="应用安全默认值" description="配置变更后需重新生成计划。" error={rolloutMutation.error} pending={rolloutMutation.pending} confirmLabel="应用安全默认值" onClose={() => { if (!rolloutMutation.pending) { setRolloutPlan(null); rolloutMutation.setError(null); } }} onSubmit={submitRollout}>{rolloutPlan ? <ConfigurationPlanSummary plan={rolloutPlan.plan} /> : null}</ActionDialog>
      <ActionDialog open={normalizationPlan !== null} title="接管配置" description={t("接管 {name} 的配置后，无法交回原平台。", { name: server.server.name })} error={normalizationMutation.error} pending={normalizationMutation.pending} confirmLabel="确认接管" onClose={() => { if (!normalizationMutation.pending) { setNormalizationPlan(null); normalizationMutation.setError(null); } }} onSubmit={submitNormalization}>{normalizationPlan ? <NormalizationPlanSummary plan={normalizationPlan} /> : null}</ActionDialog>
    </div>
  );
}

function NormalizationPlanSummary({ plan }: { plan: NativeNormalizationPlan }) {
  const { t } = useI18n();
  const changes = plan.changes.filter((change) => change.converter !== "configuration_takeover");
  return <div className="grid min-w-0 gap-4">
    <DetailGrid>
      <Detail label="配置归属">{t("Panel")}</Detail>
      <Detail label="停机要求">{t(plan.required_downtime === "none" ? "无需停机" : "需要受控关机")}</Detail>
      <Detail label="有效期至">{formatDate(plan.expires_at)}</Detail>
    </DetailGrid>
    {changes.length ? <section aria-label={t("配置转换")} className="grid gap-2">
      <h3 className="text-sm font-medium">{t("配置转换")}</h3>
      {changes.map((change) => <div className="rounded-lg border border-separator p-3 text-sm" key={change.converter + ":" + change.subject}>{t(change.converter)}</div>)}
    </section> : null}
  </div>;
}

function ConfigurationPlanSummary({ plan, saved = false }: { plan: ServerConfigurationPlan; saved?: boolean }) {
  const { t } = useI18n();
  return (
    <div className="grid min-w-0 gap-4">
      <DetailGrid>
        <Detail label="生效方式"><Status value={saved ? "pending_reboot" : configurationEffectLabel(plan.effect)} /></Detail>
        {!saved ? <Detail label="定义重建">{plan.definition_rebuild ? t("是") : t("否")}</Detail> : null}
      </DetailGrid>
      {saved ? <SavedConfigurationDiff changes={plan.changes} /> : <DataTable label="配置差异" minWidth="min-w-[560px]">
        <Table.Header><Table.Column isRowHeader>{t("字段")}</Table.Column><Table.Column>{t("当前")}</Table.Column><Table.Column>{t("目标")}</Table.Column><Table.Column>{t("生效方式")}</Table.Column></Table.Header>
        <Table.Body>{plan.changes.map((change) => <Table.Row key={change.field}><Table.Cell>{change.field}</Table.Cell><Table.Cell>{configurationValue(change.before)}</Table.Cell><Table.Cell>{configurationValue(change.after)}</Table.Cell><Table.Cell>{t(saved ? "需要重启应用" : configurationEffectLabel(change.effect))}</Table.Cell></Table.Row>)}</Table.Body>
      </DataTable>}
      {!saved ? <JsonBlock value={plan.reservation} label="资源预留" /> : null}
    </div>
  );
}

function configurationEffectLabel(effect: ConfigurationEffect) {
  if (effect === "live") return "在线生效";
  if (effect === "reboot_required") return "重启后生效";
  return "需要关机";
}

function configurationValue(value: unknown) {
  if (value === null || value === undefined || value === "") return "-";
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

function ConfigurationCurrentView({ configuration, nativeState }: { configuration: ServerConfiguration; nativeState: NativeConfigState | null }) {
  const { current } = configuration;
  const technicalDetails = {
    configuration: {
      revision: configuration.revision,
      provider_revision: configuration.provider_revision,
      binding_generation: configuration.binding_generation,
      pending_fields: configuration.pending_fields,
      provider_lock: configuration.provider_lock,
      captured_at: configuration.captured_at,
      current: configuration.current,
    },
    native_state: nativeState ? {
      tracking_policy: nativeState.tracking_policy,
      drift: nativeState.drift,
      committed: {
        id: nativeState.committed.id,
        revision: nativeState.committed.number,
        source: nativeState.committed.source,
        source_expression: nativeState.committed.source_expression,
        digest: nativeState.committed.digest,
        host_default_revision_id: nativeState.committed.host_default_revision_id,
        created_at: nativeState.committed.created_at,
        created_by: nativeState.committed.created_by,
      },
      pending: nativeState.pending ? {
        id: nativeState.pending.id,
        revision: nativeState.pending.number,
        source: nativeState.pending.source,
        source_expression: nativeState.pending.source_expression,
        digest: nativeState.pending.digest,
        host_default_revision_id: nativeState.pending.host_default_revision_id,
        created_at: nativeState.pending.created_at,
        created_by: nativeState.pending.created_by,
      } : undefined,
      committed_provider_revision: nativeState.committed_provider_revision,
      pending_base_revision_id: nativeState.pending_base_revision_id,
      pending_base_provider_revision: nativeState.pending_base_provider_revision,
      observed_provider_revision: nativeState.observed_provider_revision,
      observed_at: nativeState.observed_at,
      updated_at: nativeState.updated_at,
    } : undefined,
  };
  return <>
    {"native" in current ? <NativeConfigurationView config={current.native} /> : <PVEConfigurationView config={current.pve} />}
    <JsonBlock value={technicalDetails} label="配置技术详情" />
  </>;
}

function NativeConfigurationView({ config }: { config: NativeConfig }) {
  const { t } = useI18n();
  const firmware = [config.firmware.type, config.firmware.secure_boot ? t("安全启动") : "", config.firmware.nvram ? "NVRAM" : "", config.firmware.tpm_version ? `TPM ${config.firmware.tpm_version}` : ""].filter(Boolean).join(" · ");
  return <>
    <DetailGrid>
      <Detail label="vCPU">{config.resources.vcpus} / {config.resources.vcpus_maximum}</Detail>
      <Detail label="内存">{formatBytes(config.resources.memory_bytes)} / {formatBytes(config.resources.memory_maximum_bytes)}</Detail>
      <Detail label="CPU 模式">{nativeCPU(config)}</Detail>
      <Detail label="机型">{config.machine.architecture} · {config.machine.machine}</Detail>
      <Detail label="固件">{firmware}</Detail>
      <Detail label="启动顺序">{config.boot.order.map((device) => t(device)).join(" → ")}</Detail>
      <Detail label="Guest Agent"><Status value={config.guest_agent.enabled ? "enabled" : "disabled"} /></Detail>
      <Detail label="设备数量">{t("{disks} 个磁盘 · {nics} 个网卡", { disks: config.disks.length, nics: config.nics.length })}</Detail>
    </DetailGrid>
    {config.unknown ? <Alert className="mx-4 mb-4" status="warning"><Alert.Content><Alert.Title>{t("存在受保护的原生配置")}</Alert.Title><Alert.Description>{t(config.unknown.management.level)}</Alert.Description></Alert.Content></Alert> : null}
  </>;
}

function nativeCPU(config: NativeConfig) {
  const type = config.cpu.mode === "host-passthrough" ? "host" : config.cpu.mode === "maximum" ? "max" : config.cpu.model || config.cpu.mode;
  const topology = Object.entries(config.cpu.topology).filter(([, value]) => value).map(([key, value]) => `${key}=${value}`).join(", ");
  const features = config.cpu.features?.map((feature) => feature.policy ? `${feature.name}:${feature.policy}` : feature.name).join(", ");
  return [type, topology, features].filter(Boolean).join(" · ");
}

function PVEConfigurationView({ config }: { config: Record<string, unknown> }) {
  const kind = String(config.kind ?? "");
  const bodyKey = kind === "pve_lxc" ? "pve_lxc" : "pve_qemu";
  const body = (config[bodyKey] as Record<string, unknown> | undefined) ?? {};
  const values = bodyKey === "pve_lxc" ? body : (body.qemu as Record<string, unknown> | undefined) ?? {};
  const cpu = bodyKey === "pve_lxc" ? values.cores : values.vcpus;
  return <DetailGrid><Detail label="实例类型"><Status value={kind} /></Detail><Detail label={bodyKey === "pve_lxc" ? "Cores" : "vCPU"}>{String(cpu ?? "-")}</Detail><Detail label="内存">{formatBytes((values.memory_bytes as string | number | undefined) ?? "0")}</Detail><Detail label="宿主机启动"><Status value={values.on_boot ? "enabled" : "disabled"} /></Detail>{bodyKey !== "pve_lxc" ? <Detail label="Guest Agent"><Status value={values.guest_agent ? "enabled" : "disabled"} /></Detail> : <Detail label="Swap">{formatBytes((values.swap_bytes as string | number | undefined) ?? "0")}</Detail>}</DetailGrid>;
}

function configurationForSave(draft: ServerConfigurationValue): ServerConfigurationValue {
  const desired = structuredClone(draft);
  if ("native" in desired && Array.isArray(desired.native.tags)) {
    desired.native.tags = desired.native.tags.filter(Boolean).sort();
  }
  if ("pve" in desired) {
    const fields = desired.pve.kind === "pve_lxc" ? desired.pve.pve_lxc : desired.pve.pve_qemu.qemu;
    if (fields.tags) fields.tags = fields.tags.filter(Boolean);
  }
  return desired;
}

function TypedSpecFields({ value, onChange }: { value: ServerConfigurationValue; onChange: (value: ServerConfigurationValue) => void }) {
  const { t } = useI18n();
  if ("native" in value) {
    const native = value.native;
    const resources = { ...((native.resources as Record<string, unknown> | undefined) ?? {}) };
    const guestAgent = { ...((native.guest_agent as Record<string, unknown> | undefined) ?? {}) };
    const update = (patch: Record<string, unknown>) => onChange({ native: { ...native, ...patch } });
    return <><Field label="名称" value={String(native.name ?? "")} required onChange={(name) => update({ name })} /><Field label="描述" value={String(native.description ?? "")} onChange={(description) => update({ description })} /><Field label="标签（逗号分隔）" value={Array.isArray(native.tags) ? native.tags.join(",") : ""} onChange={(next) => update({ tags: next.split(",").map((tag) => tag.trim()) })} /><div className="grid gap-3 sm:grid-cols-2"><Field label="vCPU" type="number" value={String(resources.vcpus ?? "")} required onChange={(next) => update({ resources: { ...resources, vcpus: Number(next) } })} /><Field label="内存 (MiB)" type="number" value={formatScaledInteger(resources.memory_bytes ?? "0", MiB)} required onChange={(next) => { const bytes = scaleDecimal(next, MiB); if (bytes !== null) update({ resources: { ...resources, memory_bytes: bytes } }); }} /></div><Checkbox isSelected={Boolean(native.on_boot)} onChange={(onBoot) => update({ on_boot: onBoot })}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("宿主机启动时自动启动")}</Checkbox.Content></Checkbox><Checkbox isSelected={Boolean(guestAgent.enabled)} onChange={(enabled) => update({ guest_agent: { ...guestAgent, enabled } })}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>Guest Agent</Checkbox.Content></Checkbox></>;
  }
  const root = value.pve;
  const bodyKey = root.kind;
  const qemu: Record<string, unknown> = root.kind === "pve_lxc" ? { ...root.pve_lxc } : { ...root.pve_qemu.qemu };
  const set = (key: string, next: unknown) => {
    if (root.kind === "pve_lxc") {
      onChange({ pve: { ...root, pve_lxc: { ...root.pve_lxc, [key]: next } } });
    } else {
      onChange({ pve: { ...root, pve_qemu: { ...root.pve_qemu, qemu: { ...root.pve_qemu.qemu, [key]: next } } } });
    }
  };
  const cpuKey = bodyKey === "pve_lxc" ? "cores" : "vcpus";
  return <><Field label="名称" value={String(root.name ?? "")} required onChange={(next) => onChange({ pve: { ...root, name: next } })} /><Field label="描述" value={String(qemu.description ?? "")} onChange={(next) => set("description", next)} /><Field label="标签（逗号分隔）" value={Array.isArray(qemu.tags) ? qemu.tags.join(",") : ""} onChange={(next) => set("tags", next.split(",").map((tag) => tag.trim()))} /><div className="grid gap-3 sm:grid-cols-2"><Field label={cpuKey === "cores" ? "核心数" : "vCPU"} type="number" value={String(qemu[cpuKey] ?? "")} required onChange={(next) => set(cpuKey, Number(next))} /><Field label="内存 (MiB)" type="number" value={formatScaledInteger(qemu.memory_bytes ?? "0", MiB)} required onChange={(next) => { const bytes = scaleDecimal(next, MiB); if (bytes !== null) set("memory_bytes", bytes); }} /></div><Checkbox isSelected={Boolean(qemu.on_boot)} onChange={(next) => set("on_boot", next)}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("宿主机启动时自动启动")}</Checkbox.Content></Checkbox>{bodyKey !== "pve_lxc" ? <Checkbox isSelected={Boolean(qemu.guest_agent)} onChange={(next) => set("guest_agent", next)}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>Guest Agent</Checkbox.Content></Checkbox> : <Field label="Swap (MiB)" type="number" value={formatScaledInteger(qemu.swap_bytes ?? "0", MiB)} onChange={(next) => { const bytes = scaleDecimal(next, MiB); if (bytes !== null) set("swap_bytes", bytes); }} />}</>;
}

function MetricPanel({ server }: { server: Server }) {
  return <MetricCharts endpoint={"/api/v1/servers/" + encodeURIComponent(server.server.id) + "/metrics"} title="实例指标" />;
}

function ServerTasks({ server }: { server: Server }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const query = usePageAPI<Pick<Operation[RouteArea], "id" | "type" | "state" | "phase" | "created_at">>("/api/v1/operations?server_id=" + encodeURIComponent(server.server.id) + "&limit=200", 10000);
  const items = query.data?.items ?? [];
  return <><SectionHeader title="实例任务" /><StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无任务" : undefined} onRetry={query.reload} />{items.length > 0 ? <DataTable label="实例任务"><Table.Header><Table.Column isRowHeader>{t("任务")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("阶段")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column></Table.Header><Table.Body>{items.map((operation) => <Table.Row key={operation.id} href={path("/tasks/" + encodeURIComponent(operation.id))}><Table.Cell>{t(operation.type)}</Table.Cell><Table.Cell><Status value={operation.state} /></Table.Cell><Table.Cell>{operationPhase(operation.phase, t) || "—"}</Table.Cell><Table.Cell>{formatDate(operation.created_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} /></>;
}

function useServerDevices<K extends "volumes" | "network-interfaces" | "media">(id: string, resource: K) {
  return useAPI<Read<`/api/v1/servers/{serverID}/${K}`>>(`/api/v1/servers/${encodeURIComponent(id)}/${resource}`);
}

function ServerVolumes({ server }: { server: Server }) {
  const customer = server.area === "user";
  const { t } = useI18n();
  const query = useServerDevices(server.server.id, "volumes");
  const mutation = useMutation();
  const canCreate = query.data?.allowed_actions.includes("server.volume.create") ?? false;
  const options = usePageAPI<ServerStorageOption>(canCreate ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/storage-options?limit=200" : null);
  const [creating, setCreating] = useState(false);
  const [storageKey, setStorageKey] = useState("");
  const [sizeGiB, setSizeGiB] = useState("20");
  const [growing, setGrowing] = useState<ServerVolume[RouteArea] | null>(null);
  const [requestedGiB, setRequestedGiB] = useState("");
  const [changing, setChanging] = useState<{ volume: ServerVolume[RouteArea]; action: "attach" | "detach" | "delete" } | null>(null);
  const [deleteMode, setDeleteMode] = useState<"logical" | "discard">("logical");
  const [submitted, setSubmitted] = useState<OperationStatus | null>(null);
  const items = query.data?.items ?? [];
  const requestedGrowthBytes = scaleDecimal(requestedGiB, GiB);
  const currentGrowthBytes = growing ? unsignedInteger(growing.size_bytes) : null;
  const growthDisabled = !growing || requestedGrowthBytes === null || currentGrowthBytes === null || BigInt(requestedGrowthBytes) <= BigInt(currentGrowthBytes);
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const sizeBytes = scaleDecimal(sizeGiB, GiB);
    if (sizeBytes === null || BigInt(sizeBytes) <= 0n) {
      mutation.setError(t("容量必须是可精确换算的正数 GiB"));
      return;
    }
	const storage = options.data?.items.find((option) => storageRefKey(option.storage) === storageKey)?.storage;
	if (!storage) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/volumes", {
      method: "POST",
      body: { storage, size_bytes: sizeBytes },
    });
    if (result) {
      setSubmitted(result.operation);
      setCreating(false);
      setStorageKey("");
      setSizeGiB("20");
      query.reload();
    }
  };
  const grow = async (event: FormEvent) => {
    event.preventDefault();
    if (!growing) return;
    const requested = scaleDecimal(requestedGiB, GiB);
    if (requested === null) { mutation.setError(t("容量必须是可精确换算的 GiB 数值")); return; }
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/volumes/" + encodeURIComponent(growing.id) + "/growths", { method: "POST", body: { requested_size: requested } });
    if (result) { setSubmitted(result.operation); setGrowing(null); query.reload(); }
  };
  const change = async (event: FormEvent) => {
    event.preventDefault();
    if (!changing) return;
    const root = "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/volumes/" + encodeURIComponent(changing.volume.id);
    const endpoint = changing.action === "attach" ? root + "/attachments" : changing.action === "detach" ? root + "/attachment" : root;
    const result = await mutation.run<OperationSubmission>(endpoint, {
      method: changing.action === "attach" ? "POST" : "DELETE",
      body: changing.action === "delete" ? { mode: deleteMode } : {},
    });
    if (result) {
      setSubmitted(result.operation);
      setChanging(null);
      query.reload();
    }
  };
  const openCreate = () => {
    setStorageKey(options.data?.items[0] ? storageRefKey(options.data.items[0].storage) : "");
    setCreating(true);
    mutation.setError(null);
  };
  return <>
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={query.reload} /> : null}
    <SectionHeader title="磁盘" action={canCreate ? <Button size="sm" onPress={openCreate}>{t("添加数据盘")}</Button> : undefined} />
    <StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无活动磁盘" : undefined} onRetry={query.reload} />
    {items.length ? <DataTable label="实例磁盘">
      <Table.Header>
        <Table.Column isRowHeader>{t("角色")}</Table.Column>
        <Table.Column>{t("容量")}</Table.Column>
        {!customer ? <Table.Column>{t("存储")}</Table.Column> : null}
        {!customer ? <Table.Column>{t("格式")}</Table.Column> : null}
        <Table.Column>{t("状态")}</Table.Column>
        <Table.Column>{t("操作")}</Table.Column>
      </Table.Header>
      <Table.Body>{items.map((volume: ServerVolume[RouteArea]) => {
        const growable = volume.allowed_actions.includes("server.volume.grow") && !volume.pending_size_bytes;
        const canDetach = volume.allowed_actions.includes("server.volume.detach");
        const canAttach = volume.allowed_actions.includes("server.volume.attach");
        const canDelete = volume.allowed_actions.includes("server.volume.delete");
        return <Table.Row key={volume.id}>
          <Table.Cell><div className="font-medium">{t(volume.role)}{volume.role === "data" ? " " + volume.device_index : ""}</div></Table.Cell>
          <Table.Cell>{formatBytes(volume.pending_size_bytes ?? volume.size_bytes)}{volume.pending_size_bytes ? <span className="ml-1 text-xs text-warning">{t("待确认")}</span> : null}</Table.Cell>
          {!customer && "storage" in volume ? <Table.Cell>{volume.storage_name}</Table.Cell> : null}
          {!customer && "storage" in volume ? <Table.Cell>{volume.format}</Table.Cell> : null}
          <Table.Cell><Status value={volume.lifecycle} /></Table.Cell>
          <Table.Cell><div className="flex flex-wrap gap-2">{growable ? <Button size="sm" variant="secondary" onPress={() => { setGrowing(volume); setRequestedGiB(formatScaledInteger(volume.size_bytes, GiB)); mutation.setError(null); }}>{t("扩容")}</Button> : null}{canDetach ? <Button size="sm" variant="secondary" onPress={() => { setChanging({ volume, action: "detach" }); mutation.setError(null); }}>{t("卸载")}</Button> : null}{canAttach ? <Button size="sm" variant="secondary" onPress={() => { setChanging({ volume, action: "attach" }); mutation.setError(null); }}>{t("重新挂载")}</Button> : null}{canDelete ? <Button size="sm" variant="danger-soft" onPress={() => { setDeleteMode("logical"); setChanging({ volume, action: "delete" }); mutation.setError(null); }}>{t("删除")}</Button> : null}{!growable && !canDetach && !canAttach && !canDelete ? "-" : null}</div></Table.Cell>
        </Table.Row>;
      })}</Table.Body>
    </DataTable> : null}
    <ActionDialog open={creating} title="添加数据盘" error={mutation.error || options.error} pending={mutation.pending || options.loading} confirmDisabled={!storageKey || !sizeGiB} confirmLabel={server.hardware_changes_deferred ? "保存变更" : "创建并挂载"} onClose={() => { setCreating(false); mutation.setError(null); }} onSubmit={create}><SelectField aria-label="存储" placeholder="选择存储" value={storageKey} onValueChange={setStorageKey}>{(options.data?.items ?? []).map((option) => { const key = storageRefKey(option.storage); return <SelectOption key={key} value={key}>{option.name}</SelectOption>; })}</SelectField><PageContinuation hasMore={Boolean(options.data?.next_cursor)} loading={options.loadingMore} label="加载更多存储" onLoad={options.loadMore} /><Field label="容量 GiB" type="number" value={sizeGiB} required onChange={setSizeGiB} /></ActionDialog>
    <ActionDialog open={Boolean(growing)} title="扩容磁盘" description={server.hardware_changes_deferred ? "保存后在管理端重启或下次启动时应用。" : "只能扩容；提交时重新检查套餐额度和存储余量。"} error={mutation.error} pending={mutation.pending} confirmDisabled={growthDisabled} confirmLabel={server.hardware_changes_deferred ? "保存变更" : "提交扩容"} onClose={() => { setGrowing(null); setRequestedGiB(""); mutation.setError(null); }} onSubmit={grow}><Field label="最终容量 GiB" type="number" value={requestedGiB} required onChange={setRequestedGiB} /></ActionDialog>
    <ActionDialog open={Boolean(changing)} title={changing?.action === "attach" ? "重新挂载数据盘" : changing?.action === "detach" ? "卸载数据盘" : "删除数据盘"} description={changing?.action === "delete" ? deleteMode === "discard" ? "将执行整盘 discard 后删除；不等同于加密擦除。" : "只删除后端对象，不保证物理介质擦除。" : server.hardware_changes_deferred ? "保存后在管理端重启或下次启动时应用。" : "实例必须保持关机。"} error={mutation.error} pending={mutation.pending} destructive={changing?.action === "delete"} confirmLabel={server.hardware_changes_deferred ? "保存变更" : changing?.action === "attach" ? "重新挂载" : changing?.action === "detach" ? "卸载" : "删除数据盘"} onClose={() => { setChanging(null); mutation.setError(null); }} onSubmit={change}>{!customer && changing?.action === "delete" && "storage" in changing.volume && (changing.volume.delete_modes?.length ?? 0) > 1 ? <SelectField aria-label="删除方式" value={deleteMode} onValueChange={(value) => setDeleteMode(value as "logical" | "discard")}><SelectOption value="logical">{t("逻辑删除")}</SelectOption><SelectOption value="discard">{t("Discard 后删除")}</SelectOption></SelectField> : null}</ActionDialog>
  </>;
}

function reverseDNSRefresh(records: { items: ServerReverseDNSRecord[RouteArea][] } | null) {
  return records?.items.some(({ state }) => state === "pending" || state === "applying") ? 5_000 : 0;
}

function isAdminNIC(item: ServerNICDetail[RouteArea]): item is ServerNICDetail["admin"] {
  return "mac" in item.nic;
}

function ServerNetwork({ server, role }: { server: Server; role: Principal["role"] }) {
  const customer = server.area === "user";
  const { t } = useI18n();
  const query = useServerDevices(server.server.id, "network-interfaces");
  const reverseDNSPath = "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/reverse-dns";
  const reverseDNS = useAPI(reverseDNSPath, reverseDNSRefresh);
  const mutation = useMutation();
  const items = query.data?.items ?? [];
  const canCreate = query.data?.allowed_actions.includes("server.nic.create") ?? false;
  const canReaddress = items.some((item) => item.allowed_actions.includes("server.nic.readdress"));
  const options = usePageAPI<ServerNetworkOption>(canCreate || canReaddress ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-options?limit=200" : null);
  const canObserve = !customer && server.allowed_actions.includes("server.addresses.read");
  const observed = useAPI<ServerAddresses["admin"]>(canObserve ? "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/addresses" : null);
  const [newNIC, setNewNIC] = useState<NICSelection | null>(null);
  const [firewall, setFirewall] = useState(true);
  const [editing, setEditing] = useState<ServerNICDetail["admin"] | null>(null);
  const [firewallNIC, setFirewallNIC] = useState<ServerNICDetail[RouteArea]["nic"] | null>(null);
  const [readdressing, setReaddressing] = useState<ServerNICDetail[RouteArea] | null>(null);
  const [replacementIPv4PrefixID, setReplacementIPv4PrefixID] = useState("");
  const [replacementIPv6PrefixID, setReplacementIPv6PrefixID] = useState("");
  const [deleting, setDeleting] = useState<ServerNICDetail[RouteArea] | null>(null);
  const [reverseDNSDraft, setReverseDNSDraft] = useState<{ assignment: ServerNICAddress; hostname: string; fixed: boolean } | null>(null);
  const [managedBlock, setManagedBlock] = useState<{ nicID: string; blockID: string } | null>(null);
  const [blockSearch, setBlockSearch] = useState("");
  const [deletingAddress, setDeletingAddress] = useState<ServerNICAddress | null>(null);
  const [deletingBlock, setDeletingBlock] = useState(false);
  const [deletingPrefix, setDeletingPrefix] = useState("");
  const [submitted, setSubmitted] = useState<OperationStatus | null>(null);
  const pve = server.area === "admin" && server.server.kind.startsWith("pve_");
  const blockAddressPath = useMemo(() => {
    if (!managedBlock) return null;
    const params = new URLSearchParams({ limit: "100", ipv4_block_allocation_id: managedBlock.blockID });
    if (blockSearch.trim()) params.set("query", blockSearch.trim());
    return "/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" +
      encodeURIComponent(managedBlock.nicID) + "/addresses?" + params.toString();
  }, [blockSearch, managedBlock, server.server.id]);
  const blockAddresses = usePageAPI<ServerNICAddress>(blockAddressPath);
  const managedNIC = managedBlock ? items.find((item) => item.nic.id === managedBlock.nicID) : undefined;
  const selectedBlock = managedNIC?.ipv4_blocks.find((block) => block.id === managedBlock?.blockID);
  const reverseDNSOptions = items.flatMap((item) => item.addresses.filter((address) => address.reverse_dns_available));
  const canReverseDNS = server.allowed_actions.includes("server.reverse_dns");
  const firstReverseDNSOption = canReverseDNS ? reverseDNSOptions[0] : undefined;
  const reverseDNSByAssignment = new Map(reverseDNS.data?.items.map((record) => [record.assignment_id, record]));
  const guestInterfaces = observed.data?.interfaces ?? [];
  const networkID = newNIC?.networkID ?? options.data?.items[0]?.id ?? "";
  const selectedNetwork = options.data?.items.find((option) => option.id === networkID);
  const prefixes = selectedNetwork?.prefixes ?? [];
  const replacementNetwork = options.data?.items.find((option) => option.id === readdressing?.nic.network_id);
  const replacementIPv4Prefixes = replacementNetwork?.prefixes.filter((prefix) => prefix.allocation_mode === "address" && !prefix.prefix.includes(":")) ?? [];
  const replacementIPv6Prefixes = replacementNetwork?.prefixes.filter((prefix) => prefix.allocation_mode === "address" && prefix.prefix.includes(":")) ?? [];
  const resetPolicy = () => setFirewall(true);
  const create = async (event: FormEvent) => {
    event.preventDefault();
    if (!newNIC || !selectedNetwork) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces", {
      method: "POST", body: {
        network_id: networkID, ipv4_prefix_id: newNIC.ipv4ID || undefined, ipv6_prefix_id: newNIC.ipv6ID || undefined,
        ipv6_delegation_prefix_id: newNIC.delegationID || undefined, firewall,
      },
    });
    if (result) { setSubmitted(result.operation); setNewNIC(null); query.reload(); }
  };
  const update = async (event: FormEvent) => {
    event.preventDefault();
    if (!editing) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" + encodeURIComponent(editing.nic.id), { method: "PATCH", body: { firewall } });
    if (result) { setSubmitted(result.operation); setEditing(null); resetPolicy(); query.reload(); }
  };
  const readdress = async (event: FormEvent) => {
    event.preventDefault();
    if (!readdressing) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" + encodeURIComponent(readdressing.nic.id) + "/address-reassignments", { method: "POST", body: { ipv4_prefix_id: replacementIPv4PrefixID, ipv6_prefix_id: replacementIPv6PrefixID } });
    if (result) { setSubmitted(result.operation); setReaddressing(null); setReplacementIPv4PrefixID(""); setReplacementIPv6PrefixID(""); query.reload(); }
  };
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (!deleting) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" + encodeURIComponent(deleting.nic.id), { method: "DELETE", body: {} });
    if (result) { setSubmitted(result.operation); setDeleting(null); query.reload(); }
  };
  const releaseAddress = async (event: FormEvent) => {
    event.preventDefault();
    if (!managedBlock || !deletingAddress) return;
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" + encodeURIComponent(managedBlock.nicID) + "/addresses/" + encodeURIComponent(deletingAddress.id), { method: "DELETE", body: {} });
    if (result) { setSubmitted(result.operation); setDeletingAddress(null); }
  };
  const releaseBlock = async (event: FormEvent) => {
    event.preventDefault();
    if (!managedBlock || !selectedBlock) return;
    const prefix = deletingPrefix.trim();
    if (!selectedBlock.units.some((unit) => unit.prefix === prefix)) {
      mutation.setError(t("请输入当前分配中的一个 /24 CIDR"));
      return;
    }
    const result = await mutation.run<OperationSubmission>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/network-interfaces/" + encodeURIComponent(managedBlock.nicID) + "/ipv4-blocks/" + encodeURIComponent(selectedBlock.id), { method: "DELETE", body: { prefix } });
    if (result) { setSubmitted(result.operation); setDeletingBlock(false); }
  };
  const requestReverseDNS = async (event: FormEvent) => {
    event.preventDefault();
    if (!reverseDNSDraft) return;
    const result = await mutation.run(reverseDNSPath, {
      method: "POST",
      body: { assignment_id: reverseDNSDraft.assignment.id, hostname: reverseDNSDraft.hostname.trim() },
    });
    if (result) { setReverseDNSDraft(null); reverseDNS.reload(); }
  };
  const openCreate = () => {
    setNewNIC({});
    resetPolicy();
    mutation.setError(null);
  };
  const openReaddress = (item: ServerNICDetail[RouteArea]) => {
    const network = options.data?.items.find((option) => option.id === item.nic.network_id);
    const hasIPv4 = item.ipv4_blocks.some((block) => block.lifecycle === "active") || item.addresses.some((address) => address.lifecycle === "active" && !address.address.includes(":"));
    const hasIPv6 = item.addresses.some((address) => address.lifecycle === "active" && address.address.includes(":"));
    setReplacementIPv4PrefixID(hasIPv4 ? network?.prefixes.find((prefix) => prefix.allocation_mode === "address" && !prefix.prefix.includes(":"))?.id ?? "" : "");
    setReplacementIPv6PrefixID(hasIPv6 ? network?.prefixes.find((prefix) => prefix.allocation_mode === "address" && prefix.prefix.includes(":"))?.id ?? "" : "");
    setReaddressing(item);
    mutation.setError(null);
  };
  const openReverseDNS = (assignment: ServerNICAddress, fixed = false) => {
    setReverseDNSDraft({ assignment, hostname: reverseDNSByAssignment.get(assignment.id)?.hostname ?? "", fixed });
    mutation.setError(null);
  };
  const policyField = <Checkbox isSelected={pve || firewall} isDisabled={pve} onChange={setFirewall}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("启用防火墙")}</Checkbox.Content></Checkbox>;
  return <div className="grid gap-5">
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={() => { query.reload(); blockAddresses.reload(); reverseDNS.reload(); }} /> : null}
    <div>
      <SectionHeader title="网络" action={canCreate || firstReverseDNSOption ? <div className="flex gap-2">{firstReverseDNSOption ? <Button size="sm" variant="secondary" onPress={() => openReverseDNS(firstReverseDNSOption)}>{t("设置反向 DNS")}</Button> : null}{canCreate ? <Button size="sm" onPress={openCreate}>{t("添加网卡")}</Button> : null}</div> : undefined} />
      <StatePanel loading={query.loading || reverseDNS.loading} error={query.error || reverseDNS.error} empty={!query.loading && items.length === 0 ? "暂无活动网卡" : undefined} onRetry={() => { query.reload(); reverseDNS.reload(); }} />
      {items.length ? <DataTable label="实例网络">
        <Table.Header>
          <Table.Column isRowHeader>{t("接口")}</Table.Column>
          <Table.Column>{t("网络")}</Table.Column>
          <Table.Column>{t("分配地址")}</Table.Column>
          <Table.Column>{t("反向 DNS")}</Table.Column>
          {!customer ? <Table.Column>MAC</Table.Column> : null}
          {!customer ? <Table.Column>VLAN</Table.Column> : null}
          {!customer ? <Table.Column>{t("防火墙")}</Table.Column> : null}
          <Table.Column>{t("操作")}</Table.Column>
        </Table.Header>
        <Table.Body>{items.map((item) => {
          const canReaddressItem = item.allowed_actions.includes("server.nic.readdress");
          const adminNIC = !customer && isAdminNIC(item) ? item : null;
          const canUpdate = adminNIC && item.allowed_actions.includes("server.nic.update");
          const canDelete = item.allowed_actions.includes("server.nic.delete");
          const canEditRules = server.area === "user"
            ? item.allowed_actions.includes("server.firewall")
            : role === "administrator" && server.server.kind === "native_qemu" && item.nic.lifecycle === "active";
          return <Table.Row key={item.nic.id}>
            <Table.Cell>NIC {item.nic.device_index}</Table.Cell>
            <Table.Cell><div>{item.network_name}</div><div className="text-xs text-muted">{t(item.network_kind)}</div></Table.Cell>
            <Table.Cell>{item.addresses.length || item.ipv4_blocks.length || item.delegations.length ? <div className="grid gap-2">{item.addresses.map((address) => <div className="flex items-center gap-2" key={address.id}><code className="text-xs">{address.address}</code>{address.lifecycle !== "active" ? <Status value={address.lifecycle} /> : null}</div>)}{item.ipv4_blocks.map((block) => <div className="flex min-w-56 flex-wrap items-center justify-between gap-2 rounded-lg border border-separator px-2.5 py-2" key={block.id}><div><div className="text-xs font-medium">{block.units.length} × /24 · {block.active_address_count} / {block.original_address_count} IP</div><div className="mt-0.5 max-w-72 truncate font-mono text-[11px] text-muted">{block.units.map((unit) => unit.prefix).join(" · ")}</div></div><Button size="sm" variant="ghost" onPress={() => { setManagedBlock({ nicID: item.nic.id, blockID: block.id }); setBlockSearch(""); }}>{t("管理 IP")}</Button></div>)}{item.delegations.map((delegation) => <div className="flex items-center gap-2" key={delegation.id}><code className="text-xs">{delegation.prefix}</code>{delegation.lifecycle !== "active" ? <Status value={delegation.lifecycle} /> : null}</div>)}</div> : "-"}</Table.Cell>
            <Table.Cell>{item.addresses.length ? <div className="grid gap-1">{item.addresses.map((address) => { const record = reverseDNSByAssignment.get(address.id); return <div key={address.id} className="flex items-center gap-2"><span className="max-w-48 truncate text-xs">{record?.hostname || t("未设置")}</span>{record ? <Status value={record.state} /> : null}</div>; })}</div> : "-"}</Table.Cell>
            {adminNIC ? <Table.Cell><code className="text-xs">{adminNIC.nic.mac}</code></Table.Cell> : null}
            {adminNIC ? <Table.Cell>{adminNIC.vlan_id ?? "-"}</Table.Cell> : null}
            {adminNIC ? <Table.Cell><Status value={adminNIC.nic.firewall_enabled ? "enabled" : "disabled"} /></Table.Cell> : null}
            <Table.Cell><div className="flex flex-wrap gap-2">
              {canReaddressItem ? <Button size="sm" variant="secondary" onPress={() => openReaddress(item)}>{t("更换 IP")}</Button> : null}
              {canEditRules ? <Button size="sm" variant="secondary" onPress={() => setFirewallNIC(item.nic)}>{t("防火墙规则")}</Button> : null}
              {canUpdate ? <Button size="sm" variant="secondary" onPress={() => { setEditing(adminNIC); setFirewall(pve || adminNIC.nic.firewall_enabled); mutation.setError(null); }}>{t(canEditRules ? "防火墙开关" : "编辑防火墙")}</Button> : null}
              {canDelete ? <Button size="sm" variant="danger-soft" onPress={() => { setDeleting(item); mutation.setError(null); }}>{t("删除")}</Button> : null}
              {!canReaddressItem && !canEditRules && !canUpdate && !canDelete ? "-" : null}
            </div></Table.Cell>
          </Table.Row>;
        })}</Table.Body>
      </DataTable> : null}
      {managedBlock && selectedBlock && managedNIC ? <div className="mt-4 rounded-xl border border-separator bg-surface p-4">
        <SectionHeader title={t("IPv4 段地址")} action={<div className="flex gap-2">{managedNIC.allowed_actions.includes("server.nic.readdress") ? <Button size="sm" variant="danger-soft" onPress={() => { setDeletingBlock(true); setDeletingPrefix(""); mutation.setError(null); }}>{t("删除整段")}</Button> : null}<Button size="sm" variant="secondary" onPress={() => { setManagedBlock(null); setBlockSearch(""); }}>{t("关闭")}</Button></div>} />
        <div className="mb-3 grid gap-3 sm:grid-cols-3"><Detail label="段数">{selectedBlock.units.length} × /24</Detail><Detail label="当前地址">{selectedBlock.active_address_count}</Detail><Detail label="初始地址">{selectedBlock.original_address_count}</Detail></div>
        <div className="mb-3 flex flex-wrap gap-2">{selectedBlock.units.map((unit) => <span className="rounded-md bg-default px-2 py-1 font-mono text-xs" key={unit.prefix}>{unit.prefix} · {unit.gateway} · {unit.active_address_count}</span>)}</div>
        {pve ? <Alert className="mb-3"><Alert.Content><Alert.Description>{t("PVE 仅配置主 IP。请在来宾系统中配置其余 IP，每段网关为 .1。")}</Alert.Description></Alert.Content></Alert> : null}
        <SearchField className="mb-3 w-full sm:w-80" name="ipv4-block-search" value={blockSearch} onChange={setBlockSearch}><Label>{t("搜索 IP")}</Label><SearchField.Group><SearchField.SearchIcon /><SearchField.Input autoComplete="off" placeholder={t("输入地址前缀") + "…"} spellCheck={false} /><SearchField.ClearButton /></SearchField.Group></SearchField>
        <StatePanel loading={blockAddresses.loading} error={blockAddresses.error} empty={!blockAddresses.loading && !blockAddresses.data?.items.length ? "没有匹配的 IP 地址" : undefined} onRetry={blockAddresses.reload} />
        {blockAddresses.data?.items.length ? <DataTable label="IPv4 段地址">
          <Table.Header><Table.Column isRowHeader>IP</Table.Column><Table.Column>{t("反向 DNS")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
          <Table.Body>{blockAddresses.data.items.map((address) => {
            const record = reverseDNSByAssignment.get(address.id);
            return <Table.Row key={address.id}>
              <Table.Cell><code className="text-xs">{address.address}</code></Table.Cell>
              <Table.Cell><span className="text-xs">{record?.hostname ?? t("未设置")}</span></Table.Cell>
              <Table.Cell><div className="flex gap-1">
                {canReverseDNS && address.reverse_dns_available ? <Button size="sm" variant="ghost" onPress={() => openReverseDNS(address, true)}>{t("PTR")}</Button> : null}
                {managedNIC.allowed_actions.includes("server.nic.readdress") ? <IconButton label={t("删除 IP")} size="sm" variant="danger-soft" onPress={() => { setDeletingAddress(address); mutation.setError(null); }}><Trash2 className="size-4" /></IconButton> : null}
              </div></Table.Cell>
            </Table.Row>;
          })}</Table.Body>
        </DataTable> : null}
        <PageContinuation hasMore={Boolean(blockAddresses.data?.next_cursor)} loading={blockAddresses.loadingMore} label="加载更多 IP" onLoad={blockAddresses.loadMore} />
      </div> : null}
    </div>
    {canObserve ? <div><SectionHeader title="Guest Agent 地址" /><StatePanel loading={observed.loading} error={observed.error} empty={!observed.loading && !observed.error && guestInterfaces.length === 0 ? "Guest Agent 未报告地址" : undefined} onRetry={observed.reload} />{guestInterfaces.length ? <DataTable label="Guest Agent 地址"><Table.Header><Table.Column isRowHeader>{t("接口")}</Table.Column><Table.Column>{t("观测地址")}</Table.Column><Table.Column>MAC</Table.Column></Table.Header><Table.Body>{guestInterfaces.map((item) => <Table.Row key={item.name}><Table.Cell>{item.name}</Table.Cell><Table.Cell>{item.addresses.join(", ") || "-"}</Table.Cell><Table.Cell><code className="text-xs">{item.mac || "-"}</code></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}</div> : null}
    {newNIC ? <ActionDialog open title="添加网卡" error={mutation.error || options.error} pending={mutation.pending || options.loading} confirmDisabled={!selectedNetwork} confirmLabel={server.hardware_changes_deferred ? "保存变更" : "添加网卡"} onClose={() => { setNewNIC(null); mutation.setError(null); }} onSubmit={create}>
      <SelectField label="网络" isRequired placeholder="选择网络" value={networkID} onValueChange={(id) => setNewNIC({ networkID: id })}>
        {(options.data?.items ?? []).map((option) => <SelectOption key={option.id} value={option.id}>{option.name} · {t(option.kind)}</SelectOption>)}
      </SelectField>
      <PageContinuation hasMore={Boolean(options.data?.next_cursor)} loading={options.loadingMore} label="加载更多网络" onLoad={options.loadMore} />
      <NICAddressFields value={newNIC} onChange={setNewNIC}
        ipv4={prefixes.filter((pool) => pool.allocation_mode === "address" && !pool.prefix.includes(":")).map((pool) => ({ id: pool.id, name: `${pool.prefix} · ${pool.address_assignment_mode === "whole_24" ? t("整段 /24") : t("单个 IP")}` }))}
        ipv6={prefixes.filter((pool) => pool.allocation_mode === "address" && pool.prefix.includes(":")).map((pool) => ({ id: pool.id, name: pool.prefix }))}
        delegation={prefixes.filter((pool) => pool.allocation_mode === "prefix_delegation").map((pool) => ({ id: pool.id, name: `${pool.prefix} → /${pool.delegated_prefix_length}` }))}
      />
      {!customer ? policyField : null}
    </ActionDialog> : null}
    <ActionDialog open={Boolean(readdressing)} title="更换网卡 IP" error={mutation.error || options.error} pending={mutation.pending || options.loading} confirmDisabled={!replacementNetwork || !replacementIPv4PrefixID && !replacementIPv6PrefixID} confirmLabel={server.hardware_changes_deferred ? "保存变更" : "更换 IP"} onClose={() => { setReaddressing(null); setReplacementIPv4PrefixID(""); setReplacementIPv6PrefixID(""); mutation.setError(null); }} onSubmit={readdress}>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-2 text-sm"><dt className="text-muted">{t("网卡")}</dt><dd className="font-medium">NIC {readdressing?.nic.device_index}</dd><dt className="text-muted">{t("平台配置")}</dt><dd>{t(server.hardware_changes_deferred ? "需要重启应用" : "提交后立即更新")}</dd><dt className="text-muted">{t("客户机地址")}</dt><dd>{t("下次开机生效")}</dd></dl>
      <PageContinuation hasMore={Boolean(options.data?.next_cursor)} loading={options.loadingMore} label="加载更多网络" onLoad={options.loadMore} />
      {replacementIPv4Prefixes.length ? <SelectField label="IPv4 地址池" value={replacementIPv4PrefixID} onValueChange={setReplacementIPv4PrefixID}><SelectOption value="">{t("保留现有 IPv4")}</SelectOption>{replacementIPv4Prefixes.map((prefix) => <SelectOption key={prefix.id} value={prefix.id}>{prefix.prefix} · {prefix.address_assignment_mode === "whole_24" ? t("整段 /24") : t("单个 IP")}</SelectOption>)}</SelectField> : null}
      {replacementIPv6Prefixes.length ? <SelectField label="IPv6 地址池" value={replacementIPv6PrefixID} onValueChange={setReplacementIPv6PrefixID}><SelectOption value="">{t("保留现有 IPv6")}</SelectOption>{replacementIPv6Prefixes.map((prefix) => <SelectOption key={prefix.id} value={prefix.id}>{prefix.prefix}</SelectOption>)}</SelectField> : null}
    </ActionDialog>
    <ActionDialog open={Boolean(editing)} title="编辑网卡防火墙" description="更换网络需重新添加网卡。" error={mutation.error} pending={mutation.pending} confirmLabel={server.hardware_changes_deferred ? "保存变更" : "保存防火墙设置"} onClose={() => { setEditing(null); mutation.setError(null); }} onSubmit={update}>{policyField}</ActionDialog>
    {firewallNIC ? <NICFirewallDialog key={firewallNIC.id} serverID={server.server.id} tenant={customer} nic={firewallNIC} onClose={() => setFirewallNIC(null)}
      onApplied={(operation) => { setFirewallNIC(null); setSubmitted(operation); }} /> : null}
    <ActionDialog open={Boolean(deleting)} title="删除网卡" description={server.hardware_changes_deferred ? "保存后在管理端重启或下次启动时应用。" : "实例须关机。删除网卡会释放其 IP。"} error={mutation.error} pending={mutation.pending} destructive confirmLabel={server.hardware_changes_deferred ? "保存变更" : "删除网卡"} onClose={() => { setDeleting(null); mutation.setError(null); }} onSubmit={remove} />
    <ActionDialog open={deletingAddress !== null} title="删除 IP" description={deletingAddress ? deletingAddress.address : undefined} error={mutation.error} pending={mutation.pending} destructive confirmLabel={server.hardware_changes_deferred ? "保存变更" : "删除 IP"} onClose={() => { setDeletingAddress(null); mutation.setError(null); }} onSubmit={releaseAddress} />
    <ActionDialog open={deletingBlock} title="删除 IPv4 /24 段" error={mutation.error} pending={mutation.pending} destructive confirmLabel={server.hardware_changes_deferred ? "保存变更" : "删除整段"} onClose={() => { setDeletingBlock(false); mutation.setError(null); }} onSubmit={releaseBlock}><Field label="IPv4 /24 CIDR" required value={deletingPrefix} onChange={(value) => { setDeletingPrefix(value); mutation.setError(null); }} placeholder={selectedBlock?.units[0]?.prefix} description="释放该 /24 段内的所有 IP，其他段保持不变。" /></ActionDialog>
    <ActionDialog open={reverseDNSDraft !== null} title="设置反向 DNS" error={mutation.error} pending={mutation.pending} confirmDisabled={!reverseDNSDraft?.hostname.trim()} confirmLabel="提交反向 DNS" onClose={() => { setReverseDNSDraft(null); mutation.setError(null); }} onSubmit={requestReverseDNS}>
      {reverseDNSDraft ? <>
        {reverseDNSDraft.fixed ? <dl><Detail label="IP 地址" technical>{reverseDNSDraft.assignment.address}</Detail></dl> :
          <SelectField aria-label="IP 地址" isRequired placeholder="选择地址" value={reverseDNSDraft.assignment.id} onValueChange={(id) => {
            const assignment = reverseDNSOptions.find((address) => address.id === id);
            if (assignment) openReverseDNS(assignment);
          }}>
            {reverseDNSOptions.map((assignment) => <SelectOption key={assignment.id} value={assignment.id}>{assignment.address}</SelectOption>)}
          </SelectField>}
        <Field label="PTR 主机名" value={reverseDNSDraft.hostname} required onChange={(hostname) => setReverseDNSDraft({ ...reverseDNSDraft, hostname })} />
      </> : null}
    </ActionDialog>
  </div>;
}

const mediaSlots = [0, 1, 2, 3];

function mediaName(item: ServerMediaAssignment[RouteArea]) {
  return "image" in item ? item.image.name : item.image_name;
}

function ServerMedia({ server }: { server: Server }) {
  const customer = server.area === "user";
  const { t } = useI18n();
  const serverURL = "/api/v1/servers/" + encodeURIComponent(server.server.id);
  const query = useServerDevices(server.server.id, "media");
  const canMount = query.data?.allowed_actions.includes("server.media.mount") ?? false;
  const options = usePageAPI<ServerMediaOption[RouteArea]>(canMount ? serverURL + "/media-options?limit=200" : null);
  const mutation = useMutation();
  const [mountOpen, setMountOpen] = useState(false);
  const [selectedRevisionID, setSelectedRevisionID] = useState("");
  const [slot, setSlot] = useState("");
  const [ejecting, setEjecting] = useState<ServerMediaAssignment[RouteArea] | null>(null);
  const [submitted, setSubmitted] = useState<OperationStatus | null>(null);
  const items = query.data?.items ?? [];
  const freeSlots = mediaSlots.filter((value) => !items.some((item) => item.slot === value));
  const selectedSlot = freeSlots.find((value) => String(value) === slot);
  const revisionID = selectedRevisionID || options.data?.items[0]?.revision_id || "";
  const openMount = () => {
    setSelectedRevisionID("");
    setSlot(String(freeSlots[0]));
    setMountOpen(true);
  };
  const mount = async (event: FormEvent) => {
    event.preventDefault();
    if (selectedSlot === undefined) return;
    const result = await mutation.run<OperationSubmission>(serverURL + "/media-mounts", { method: "POST", body: { image_revision_id: revisionID, slot: selectedSlot } });
    if (result) { setSubmitted(result.operation); setMountOpen(false); query.reload(); }
  };
  const eject = async (event: FormEvent) => {
    event.preventDefault();
    if (!ejecting) return;
    const result = await mutation.run<OperationSubmission>(serverURL + "/media/" + encodeURIComponent(ejecting.assignment_id) + "/eject", { method: "POST", body: {} });
    if (result) { setSubmitted(result.operation); setEjecting(null); query.reload(); }
  };
  return <>
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={query.reload} /> : null}
    <SectionHeader title="CD/DVD" action={canMount ? <Button size="sm" isDisabled={freeSlots.length === 0} onPress={openMount}>{t("挂载 CD/DVD")}</Button> : undefined} />
    <StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "未挂载 CD/DVD" : undefined} onRetry={query.reload} />
    {items.length ? <DataTable label="实例 CD/DVD">
      <Table.Header>
        <Table.Column isRowHeader>{t("镜像")}</Table.Column>
        {!customer ? <Table.Column>{t("版本")}</Table.Column> : null}
        <Table.Column>{t("槽位")}</Table.Column>
        {!customer ? <Table.Column>{t("格式")}</Table.Column> : null}
        <Table.Column>{t("容量")}</Table.Column>
        <Table.Column>{t("状态")}</Table.Column>
        <Table.Column>{t("操作")}</Table.Column>
      </Table.Header>
      <Table.Body>{items.map((item) => <Table.Row key={item.assignment_id}>
        <Table.Cell>{mediaName(item)}</Table.Cell>
        {!customer && "image_revision" in item ? <Table.Cell><div>r{item.image_revision.number}</div></Table.Cell> : null}
        <Table.Cell>{item.slot + 1}</Table.Cell>
        {!customer && "image_revision" in item ? <Table.Cell>{item.image_revision.format}</Table.Cell> : null}
        <Table.Cell>{formatBytes("image_revision" in item ? item.image_revision.size_bytes : item.size_bytes)}</Table.Cell>
        <Table.Cell><Status value={item.state} /></Table.Cell>
        <Table.Cell>{item.allowed_actions.includes("server.media.eject") && item.state === "mounted" ? <Button size="sm" variant="secondary" onPress={() => { mutation.setError(null); setEjecting(item); }}>{t("弹出")}</Button> : "-"}</Table.Cell>
      </Table.Row>)}</Table.Body>
    </DataTable> : null}
    <ActionDialog open={mountOpen} title="挂载 CD/DVD" error={mutation.error || options.error} pending={mutation.pending} confirmDisabled={!revisionID || options.loading || selectedSlot === undefined} confirmLabel="挂载 CD/DVD" onClose={() => { setMountOpen(false); mutation.setError(null); }} onSubmit={mount}>
      <StatePanel loading={options.loading} error={null} empty={!options.loading && !options.error && !options.data?.items.length ? "当前宿主机没有可用的套餐镜像" : undefined} />
      <SelectField aria-label="ISO 镜像" placeholder="选择 ISO" value={revisionID} onValueChange={setSelectedRevisionID}>
        {(options.data?.items ?? []).map((option) => <SelectOption key={option.revision_id} value={option.revision_id}>{option.image_name} · r{option.revision}</SelectOption>)}
      </SelectField>
      <PageContinuation hasMore={Boolean(options.data?.next_cursor)} loading={options.loadingMore} label="加载更多 CD/DVD 镜像" onLoad={options.loadMore} />
      <SelectField aria-label="CD/DVD 槽位" value={slot} onValueChange={setSlot}>
        {mediaSlots.map((value) => <SelectOption key={value} value={String(value)} isDisabled={!freeSlots.includes(value)}>{t("槽位 {number}", { number: value + 1 })}</SelectOption>)}
      </SelectField>
    </ActionDialog>
    <ActionDialog open={ejecting !== null} title="弹出 CD/DVD" description={ejecting ? t("从槽位 {slot} 弹出 {name}", { slot: ejecting.slot + 1, name: mediaName(ejecting) }) : undefined} error={mutation.error} pending={mutation.pending} confirmLabel="弹出" onClose={() => { if (!mutation.pending) { setEjecting(null); mutation.setError(null); } }} onSubmit={eject}><span /></ActionDialog>
  </>;
}

function ServerBackups({ server, onPlanAssigned }: { server: Server; onPlanAssigned: () => void }) {
  const customer = server.area === "user";
  const { t } = useI18n();
  const path = useAreaPath();
  const serverURL = "/api/v1/servers/" + encodeURIComponent(server.server.id);
  const canRead = server.allowed_actions.includes("backup.read");
  const query = usePageAPI<BackupSummary[RouteArea]>(canRead ? serverURL + "/backups?limit=200" : null, 15_000);
  const canCreate = server.allowed_actions.includes("backup.create");
  const canRestore = !customer && server.allowed_actions.includes("backup.restore");
  const canDelete = server.allowed_actions.includes("backup.delete");
  const canSchedule = server.allowed_actions.includes("backup.schedule");
  const canAssignPlan = !customer && server.allowed_actions.includes("backup.plan.assign");
  const repositories = usePageAPI<BackupRepositorySummary>(canCreate || canSchedule ? serverURL + "/backup-repositories?limit=200" : null);
  const assignedPlan = useAPI<{ assignment: ServerBackupPlanAssignment | null; revision?: BackupPlanRevision; plan?: BackupPlan }>(customer ? null : serverURL + "/backup-plan", 30_000);
  const assignmentID = assignedPlan.data?.assignment?.id;
  const scheduleURL = server.backup_schedule_available ? serverURL + "/backup-schedule" : null;
  const schedule = useAPI<ServerBackupSchedule[RouteArea]>(scheduleURL ? assignmentID ?? scheduleURL : null, 30_000, scheduleURL);
  const mutation = useMutation();
  const [createOpen, setCreateOpen] = useState(false);
  const [scheduleDraft, setScheduleDraft] = useState<Pick<ServerBackupSchedule[RouteArea], "revision" | "start_minute_utc"> | null>(null);
  const [scheduleEnabled, setScheduleEnabled] = useState(false);
  const [scheduleRepositoryID, setScheduleRepositoryID] = useState("");
  const [scheduleInterval, setScheduleInterval] = useState("24");
  const [scheduleTime, setScheduleTime] = useState("00:00");
  const [repositoryID, setRepositoryID] = useState("");
  const [planOpen, setPlanOpen] = useState(false);
  const [planSearch, setPlanSearch] = useState("");
  const [planRevisionID, setPlanRevisionID] = useState("");
  const [planReason, setPlanReason] = useState("");
  const planOptions = useAPI<{ items: BackupPlanRevisionOption[] }>(planOpen ? "/api/v1/options/backup-plan-revisions?" + new URLSearchParams({ q: planSearch }) : null);
  const planRevisions = planOptions.data?.items ?? [];
  const selectedPlanRevisionID = planRevisions.find((revision) => revision.id === planRevisionID)?.id ?? "";
  const canSavePlan = Boolean(selectedPlanRevisionID && planReason.trim());
  const [restoreBackup, setRestoreBackup] = useState<BackupSummary["admin"] | null>(null);
  const [deleteBackup, setDeleteBackup] = useState<Pick<BackupSummary[RouteArea], "id" | "created_at"> | null>(null);
  const [restorePlan, setRestorePlan] = useState<BackupRestorePlan | null>(null);
  const [restoreStorageID, setRestoreStorageID] = useState("");
  const [startAfterRestore, setStartAfterRestore] = useState(false);
  const restoreStorages = restorePlan && server.area === "admin" && server.server.kind !== "native_qemu" ? restorePlan.destination_storages : null;
  const missingRestoreStorage = restoreStorages?.length === 0;
  const [submitted, setSubmitted] = useState<OperationStatus | null>(null);
  const items = query.data?.items ?? [];
  const availableRepositories = (repositories.data?.items ?? []).filter((item) => item.lifecycle === "active");
  const repositoryState = <StatePanel loading={repositories.loading && !repositories.data} error={repositories.error} empty={repositories.data && !availableRepositories.length ? "暂无可用备份空间" : undefined} onRetry={repositories.reload} />;
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<OperationSubmission>(serverURL + "/backups", { method: "POST", body: { repository_id: repositoryID } });
    if (result) { setSubmitted(result.operation); setCreateOpen(false); query.reload(); }
  };
  const beginRestore = async (backup: BackupSummary["admin"]) => {
    setRestoreBackup(backup);
    setRestorePlan(null);
    setRestoreStorageID("");
    setStartAfterRestore(false);
    mutation.setError(null);
    const plan = await mutation.run<BackupRestorePlan>(serverURL + "/backups/" + encodeURIComponent(backup.id) + "/restore-plan", { method: "GET" });
    if (plan) {
      setRestorePlan(plan);
      if (plan.destination_storages.length === 1) setRestoreStorageID(plan.destination_storages[0].id);
    }
  };
  const restore = async (event: FormEvent) => {
    event.preventDefault();
    if (!restoreBackup || !restorePlan) return;
    const result = await mutation.run<OperationSubmission>(serverURL + "/backups/" + encodeURIComponent(restoreBackup.id) + "/restore", { method: "POST", body: { expected_revision: restorePlan.current_revision, overwrite_policy: restorePlan.overwrite_policy, start_after_restore: startAfterRestore, destination_storage_pool_id: restoreStorageID || undefined } });
    if (result) { setSubmitted(result.operation); setRestoreBackup(null); setRestorePlan(null); query.reload(); }
  };
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (!deleteBackup) return;
    const result = await mutation.run<OperationSubmission>(serverURL + "/backups/" + encodeURIComponent(deleteBackup.id), { method: "DELETE", body: {} });
    if (result) { setSubmitted(result.operation); setDeleteBackup(null); query.reload(); }
  };
  const closeCreate = () => { setCreateOpen(false); mutation.setError(null); };
  const closeRestore = () => { setRestoreBackup(null); setRestorePlan(null); setStartAfterRestore(false); mutation.setError(null); };
  const openSchedule = () => {
    const current = schedule.data;
    if (!current) return;
    setScheduleEnabled(current.enabled);
    setScheduleRepositoryID(current.repository_id ?? availableRepositories[0]?.id ?? "");
    setScheduleInterval(String(current.interval_hours || 24));
    setScheduleTime(formatScheduleTime(current.start_minute_utc));
    mutation.setError(null);
    setScheduleDraft(current);
  };
  const saveSchedule = async (event: FormEvent) => {
    event.preventDefault();
    if (!scheduleDraft) return;
    const startMinute = scheduleTime === formatScheduleTime(scheduleDraft.start_minute_utc) ? scheduleDraft.start_minute_utc : parseScheduleTime(scheduleTime);
    if (scheduleEnabled && (startMinute === null || !scheduleRepositoryID)) return;
    const result = await mutation.run<{ schedule: ServerBackupSchedule[RouteArea] }>(serverURL + "/backup-schedule", {
      method: "PUT", body: scheduleEnabled ? {
        expected_revision: scheduleDraft.revision, enabled: true, repository_id: scheduleRepositoryID,
        interval_hours: Number(scheduleInterval), start_minute_utc: startMinute,
      } : { expected_revision: scheduleDraft.revision, enabled: false, interval_hours: 0, start_minute_utc: 0 },
    });
    if (result) { schedule.replaceData(result.schedule); setScheduleDraft(null); }
  };
  const savePlan = async (event: FormEvent) => {
    event.preventDefault();
    if (!canSavePlan) return;
    const result = await mutation.run<{ assignment: ServerBackupPlanAssignment }>(serverURL + "/backup-plan", { method: "PUT", body: { revision_id: selectedPlanRevisionID, reason: planReason } });
    if (result) {
      setPlanOpen(false);
      setPlanSearch("");
      setPlanRevisionID("");
      setPlanReason("");
      assignedPlan.reload();
      onPlanAssigned();
    }
  };
  return <>
    {submitted ? <OperationReceipt operation={submitted} onDismiss={() => setSubmitted(null)} onSettled={query.reload} /> : null}
    <SectionHeader title="备份" action={canAssignPlan || canCreate || canSchedule ? <div className="flex flex-wrap gap-2">
      {canAssignPlan ? <Button size="sm" variant="secondary" onPress={() => { setPlanRevisionID(assignedPlan.data?.revision?.id ?? ""); setPlanOpen(true); }}>{t("分配策略")}</Button> : null}
      {canSchedule ? <Button size="sm" variant="secondary" isDisabled={!schedule.data} onPress={openSchedule}>{t("执行时间")}</Button> : null}
      {canCreate ? <Button size="sm" onPress={() => { setRepositoryID(availableRepositories[0]?.id ?? ""); setCreateOpen(true); }}>{t("创建备份")}</Button> : null}
    </div> : undefined} />
    <StatePanel loading={schedule.loading && !schedule.data} error={schedule.error} onRetry={schedule.reload} />
    {!customer ? <StatePanel loading={assignedPlan.loading && !assignedPlan.data} error={assignedPlan.error} onRetry={assignedPlan.reload} /> : null}
    {schedule.data || assignedPlan.data ? <DetailGrid>
      {assignedPlan.data ? <Detail label="备份策略">{assignedPlan.data.plan ? `${assignedPlan.data.plan.name} · ${t("版本 {number}", { number: assignedPlan.data.revision?.number ?? "—" })}` : t("未分配")}</Detail> : null}
      {schedule.data ? <>
        <Detail label="计划状态"><Status value={schedule.data.blocked_reason ? "blocked" : schedule.data.enabled ? "enabled" : "disabled"} label={schedule.data.blocked_reason === "repository_unavailable" ? "备份空间不可用" : undefined} /></Detail>
        {schedule.data.delivery && schedule.data.delivery !== "panel" ? <Detail label="生效状态">{t(schedule.data.delivery === "applied" ? "已生效" : "待下发")}</Detail> : null}
        <Detail label="来源">{t(schedule.data.source)}</Detail>
        {schedule.data.enabled ? <><Detail label="周期">{t("{hours} 小时", { hours: schedule.data.interval_hours })}</Detail><Detail label="开始时间">{formatScheduleTime(schedule.data.start_minute_utc)}</Detail></> : null}
      </> : null}
    </DetailGrid> : null}
    <StatePanel loading={query.loading && !query.data} error={query.error} empty={query.data && !items.length ? "暂无备份" : undefined} onRetry={query.reload} />
    {items.length ? <DataTable label="实例备份"><Table.Header><Table.Column isRowHeader>{t("创建时间")}</Table.Column><Table.Column>{t("方式")}</Table.Column><Table.Column>{t("一致性")}</Table.Column><Table.Column>{t("容量")}</Table.Column><Table.Column>{t("磁盘")}</Table.Column><Table.Column>{t("健康")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{items.map((backup) => <Table.Row key={backup.id}><Table.Cell>{formatDate(backup.created_at)}</Table.Cell><Table.Cell>{t(backup.method)}</Table.Cell><Table.Cell>{t(backup.consistency)}</Table.Cell><Table.Cell>{formatBytes(backup.size_bytes)}</Table.Cell><Table.Cell>{backup.volumes.length}</Table.Cell><Table.Cell><Status value={backup.health} /></Table.Cell><Table.Cell><Status value={backup.state} /></Table.Cell><Table.Cell><div className="flex items-center gap-2"><a className="text-accent" href={path("/tasks/" + encodeURIComponent(backup.operation_id))}>{t("任务")}</a>{canRestore && "repository_id" in backup && backup.state === "ready" ? <Button size="sm" variant="danger-soft" onPress={() => void beginRestore(backup)}>{t("恢复")}</Button> : null}{canDelete && backup.state === "ready" ? <IconButton label={t("删除备份")} size="sm" variant="danger-soft" onPress={() => { mutation.setError(null); setDeleteBackup(backup); }}><Trash2 className="size-4" /></IconButton> : null}</div></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
    <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    <ActionDialog open={createOpen} title="创建备份" error={mutation.error} pending={mutation.pending} confirmDisabled={!availableRepositories.some((item) => item.id === repositoryID)} confirmLabel="创建备份" onClose={closeCreate} onSubmit={create}>
      {repositoryState}
      {availableRepositories.length ? <SelectField label="备份空间" placeholder="选择备份空间" value={repositoryID} onValueChange={setRepositoryID}>{availableRepositories.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}</SelectField> : null}
      <PageContinuation hasMore={Boolean(repositories.data?.next_cursor)} loading={repositories.loadingMore} label="加载更多备份空间" onLoad={repositories.loadMore} />
    </ActionDialog>
    <ActionDialog open={scheduleDraft !== null} title="备份计划" error={mutation.error} pending={mutation.pending} confirmDisabled={scheduleEnabled && (!availableRepositories.some((item) => item.id === scheduleRepositoryID) || parseScheduleTime(scheduleTime) === null || Number(scheduleInterval) <= 0)} confirmLabel="保存计划" onClose={() => { if (!mutation.pending) { setScheduleDraft(null); mutation.setError(null); } }} onSubmit={saveSchedule}>
      <Checkbox isSelected={scheduleEnabled} onChange={setScheduleEnabled}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("启用自定义备份计划")}</Checkbox.Content></Checkbox>
      {scheduleEnabled ? <>{repositoryState}{availableRepositories.length ? <SelectField label="备份空间" placeholder="选择备份空间" value={scheduleRepositoryID} onValueChange={setScheduleRepositoryID}>{availableRepositories.map((item) => <SelectOption key={item.id} value={item.id}>{item.name}</SelectOption>)}</SelectField> : null}<Field label="备份周期（小时）" type="number" value={scheduleInterval} required onChange={setScheduleInterval} /><Field label="开始时间" type="time" value={scheduleTime} required onChange={setScheduleTime} /></> : null}
      <PageContinuation hasMore={Boolean(repositories.data?.next_cursor)} loading={repositories.loadingMore} label="加载更多备份空间" onLoad={repositories.loadMore} />
    </ActionDialog>
    <ActionDialog open={planOpen} title="分配备份策略" error={mutation.error || planOptions.error} pending={mutation.pending} confirmDisabled={!canSavePlan} confirmLabel="保存策略" onClose={() => { setPlanOpen(false); setPlanSearch(""); setPlanRevisionID(""); setPlanReason(""); mutation.setError(null); }} onSubmit={savePlan}>
      <Field label="搜索策略" value={planSearch} onChange={setPlanSearch} />
      <SelectField aria-label="备份策略" placeholder="选择已发布版本" value={selectedPlanRevisionID} onValueChange={setPlanRevisionID}>{planRevisions.map((option) => <SelectOption key={option.id} value={option.id}>{option.plan_name} · {t("版本 {number}", { number: option.number })} · {option.policy.schedule.default_interval_hours}h · {option.policy.retention.keep_last} {t("份")}</SelectOption>)}</SelectField>
      <Field label="变更原因" value={planReason} required onChange={setPlanReason} />
    </ActionDialog>
    <ActionDialog
      open={restoreBackup !== null}
      title="覆盖恢复实例"
      description="实例须关机。恢复将覆盖现有磁盘数据。"
      error={missingRestoreStorage ? t("当前宿主机没有可用的恢复目标存储") : mutation.error}
      pending={mutation.pending}
      destructive
      confirmDisabled={!restorePlan || (restoreStorages !== null && !restoreStorageID)}
      confirmLabel="确认覆盖恢复"
      onClose={closeRestore}
      onSubmit={restore}
    >
      <div className="grid gap-2 rounded-xl bg-surface-secondary p-3 text-sm"><div className="flex justify-between gap-4"><span className="text-muted">{t("创建时间")}</span><span>{restoreBackup ? formatDate(restoreBackup.created_at) : "-"}</span></div><div className="flex justify-between gap-4"><span className="text-muted">{t("容量")}</span><span>{restoreBackup ? formatBytes(restoreBackup.size_bytes) : "-"}</span></div></div>
      {restoreStorages?.length === 1 ? <Detail label="目标存储">{restoreStorages[0].name}</Detail> : null}
      {restoreStorages && restoreStorages.length > 1 ? (
        <SelectField aria-label="目标存储" placeholder="选择目标存储" value={restoreStorageID} onValueChange={setRestoreStorageID}>
          {restoreStorages.map((storage) => <SelectOption key={storage.id} value={storage.id}>{storage.name}</SelectOption>)}
        </SelectField>
      ) : null}
      {!missingRestoreStorage ? <Checkbox isSelected={startAfterRestore} onChange={setStartAfterRestore}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("恢复验证后启动实例")}</Checkbox.Content></Checkbox> : null}
    </ActionDialog>
    <ActionDialog open={deleteBackup !== null} title="删除备份" description="恢复中或仍被引用的备份无法删除。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="删除备份" onClose={() => { if (!mutation.pending) { setDeleteBackup(null); mutation.setError(null); } }} onSubmit={remove}><span className="text-sm">{deleteBackup ? formatDate(deleteBackup.created_at) : ""}</span></ActionDialog>
  </>;
}

function ServerAccessPanel({ server, principal }: { server: Server; principal: Principal }) {
  const { t } = useI18n();
  const path = useAreaPath();
  const delegated = (server.access ?? []).filter((source) => source.kind === "delegated" && source.group_id);
  const source = (server.access ?? []).some((item) => item.kind === "owner")
    ? "直接所有权"
    : delegated.length
      ? "用户组委派"
      : "平台角色";
  const groups = ["查看与访问", "生命周期", "资源与配置", "备份与恢复", "管理权限"].map((label) => ({
    label,
    actions: server.allowed_actions.filter((action) => serverActionGroup(action) === label),
  })).filter((group) => group.actions.length > 0);

  return <>
    <SectionHeader title="有效权限" />
    <DetailGrid>
      <Detail label="账号">{principal.display_name}</Detail>
      <Detail label="平台角色">{t(principal.role)}</Detail>
      <Detail label="访问来源">{t(source)}</Detail>
      <Detail label="可用操作">{server.allowed_actions.length}</Detail>
    </DetailGrid>
    {delegated.length ? <div className="border-t border-separator px-4 py-3">
      <p className="mb-2 text-xs font-medium text-muted">{t("用户组委派")}</p>
      <div className="flex flex-wrap gap-2">{delegated.map((item) => <a className="rounded-lg bg-surface-secondary px-3 py-2 text-sm text-accent" href={path(`/groups/${encodeURIComponent(item.group_id!)}/servers/${encodeURIComponent(server.server.id)}`)} key={item.delegation_id ?? item.group_id}>{item.group_name || t("用户组")}</a>)}</div>
    </div> : null}
    <div className="grid gap-3 border-t border-separator p-4 md:grid-cols-2 xl:grid-cols-3">
      {groups.map((group) => <section className="min-w-0 rounded-xl bg-surface-secondary p-3" key={group.label}>
        <h3 className="text-xs font-semibold text-muted">{t(group.label)}</h3>
        <div className="mt-2 flex flex-wrap gap-1.5">{group.actions.map((action) => <span className="inline-flex rounded-md bg-background px-2 py-1 text-xs" key={action}>{t(action)}</span>)}</div>
      </section>)}
    </div>
  </>;
}

function serverActionGroup(action: string) {
  if (["server.read", "server.addresses.read", "server.metrics.read", "server.usage.read", "server.console"].includes(action)) return "查看与访问";
  if (["server.start", "server.shutdown", "server.power_off", "server.reboot", "server.suspend", "server.unsuspend", "server.reinstall", "server.rescue.enter", "server.rescue.exit"].includes(action)) return "生命周期";
  if (action === "server.configure" || action === "server.password_reset" || action.startsWith("server.volume.") || action.startsWith("server.nic.") || action.startsWith("server.media.")) return "资源与配置";
  if (action.startsWith("backup.")) return "备份与恢复";
  return "管理权限";
}

function ServerAudit({ server }: { server: ServerDetail["admin"] }) {
  const { t } = useI18n();
  const query = usePageAPI<AuditEvent>("/api/v1/servers/" + encodeURIComponent(server.server.id) + "/audit?limit=200");
  const items = query.data?.items ?? [];
  return <><SectionHeader title="实例审计" /><StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无审计事件" : undefined} onRetry={query.reload} />{items.length ? <DataTable label="实例审计"><Table.Header><Table.Column isRowHeader>{t("动作")}</Table.Column><Table.Column>{t("操作人")}</Table.Column><Table.Column>{t("结果")}</Table.Column><Table.Column>{t("时间")}</Table.Column></Table.Header><Table.Body>{items.map((event) => <Table.Row key={event.id}><Table.Cell>{t(event.action)}</Table.Cell><Table.Cell><AuditActor event={event} /></Table.Cell><Table.Cell><Status value={event.result} /></Table.Cell><Table.Cell>{formatDate(event.created_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} /></>;
}

function serverTabAllowed(tab: ServerTab, server: Server | null) {
  return serverTabViews[tab].some((view) => serverTabViewAllowed(view, server));
}

function serverTabViewAllowed(view: ServerTabView, server: Server | null) {
  if (!server) return view === "overview";
  if (view === "console") return Boolean(server.remote_console_supported);
  if (view === "metrics") return server.allowed_actions.includes("server.metrics.read");
  if (view === "usage") return server.allowed_actions.includes("server.usage.read");
  if (view === "backups") return server.allowed_actions.includes("backup.read") || server.allowed_actions.includes("backup.schedule");
  if (server.area === "user") return ["overview", "media", "network", "disks", "access", "tasks"].includes(view);
  if (view === "media") return server.allowed_actions.includes("server.media.mount") || server.allowed_actions.includes("server.media.eject") || server.allowed_actions.includes("server.read");
  return true;
}
function serverTabLabel(tab: ServerTab) { return ({ overview: "概览", metrics: "统计", console: "远程 VNC", configuration: "配置", network: "网络与防火墙", storage: "存储", backups: "备份与恢复", access: "权限", activity: "活动" } as const)[tab]; }
function serverTabViewLabel(view: ServerTabView) { return ({ overview: "概览", console: "控制台", configuration: "配置", disks: "磁盘", network: "网络与防火墙", media: "CD/DVD", metrics: "指标", usage: "用量", backups: "备份与恢复", access: "权限", tasks: "任务", audit: "审计" } as const)[view]; }
function storedServerTab() {
  const value = readStored(serverTabStorageKey);
  return serverTabs.includes(value as ServerTab) ? value as ServerTab : null;
}
function storedServerTabView(tab: ServerTab) {
  const value = readStored(`${serverTabStorageKey}.${tab}`);
  return serverTabViews[tab].includes(value as ServerTabView) ? value as ServerTabView : null;
}
function writeServerTabPreference(tab: ServerTab, view: ServerTabView) {
  writeStored(serverTabStorageKey, tab);
  if (serverTabViews[tab].length > 1) writeStored(`${serverTabStorageKey}.${tab}`, view);
}
function selectServerTab(id: string, key: React.Key, server: Server) {
  const tab = String(key) as ServerTab;
  if (!serverTabs.includes(tab)) return;
  const views = serverTabViews[tab].filter((candidate) => serverTabViewAllowed(candidate, server));
  const remembered = storedServerTabView(tab);
  const view = remembered && views.includes(remembered) ? remembered : views[0];
  if (!view) return;
  writeServerTabPreference(tab, view);
  navigate(serverTabPath(id, tab, view, server.area));
}
function selectServerTabView(id: string, tab: ServerTab, key: React.Key, area: RouteArea) {
  const view = String(key) as ServerTabView;
  if (!serverTabViews[tab].includes(view)) return;
  writeServerTabPreference(tab, view);
  navigate(serverTabPath(id, tab, view, area));
}
function serverTabPath(id: string, tab: ServerTab, view: ServerTabView, area: RouteArea, cycleID?: string | null) {
  const params = new URLSearchParams({ tab });
  if (serverTabViews[tab].length > 1) params.set("view", view);
  if (view === "usage" && cycleID) params.set("cycle", cycleID);
  return serverPath(id, "overview", area) + "?" + params;
}
function actionEndpoint(action: string) { if (action === "server.rescue.enter") return "rescue-enter"; if (action === "server.rescue.exit") return "rescue-exit"; return action.replace("server.", "").replace("power_off", "power-off"); }
function actionLabel(action: string) { return ({ "server.start": "启动", "server.shutdown": "正常关机", "server.power_off": "强制断电", "server.reboot": "重启", "server.suspend": "暂停实例", "server.unsuspend": "恢复实例", "server.reinstall": "重装系统", "server.rescue.enter": "进入救援模式", "server.rescue.exit": "退出救援模式", "server.migrate": "迁移实例", "server.destroy": "销毁实例" } as Record<string, string>)[action] ?? action; }
function actionDescription(action: string | null) { if (action === "server.suspend") return "暂停虚拟机执行，并停用实例运行操作。"; if (action === "server.unsuspend") return "恢复已暂停的虚拟机；已关机的实例保持关机。"; if (action === "server.power_off") return "立即断电；Guest 未写入数据可能丢失。"; if (action === "server.destroy") return "永久删除实例及其受管资源。"; if (action === "server.rescue.enter") return "使用原网络启动救援镜像。"; if (action === "server.rescue.exit") return "关闭救援环境并恢复原启动配置。"; if (action === "server.shutdown") return "向 Guest 发送关机请求；不强制断电。"; return undefined; }
function actionIcon(action: string) { if (action === "server.suspend") return <Pause className="size-4" />; if (action === "server.unsuspend") return <Play className="size-4" />; if (action === "server.start") return <Play className="size-4" />; if (action === "server.shutdown") return <Power className="size-4" />; if (action.startsWith("server.rescue.")) return <LifeBuoy className="size-4" />; if (action === "server.power_off" || action === "server.destroy") return <Square className="size-4" />; return <RotateCw className="size-4" />; }
function storageRefKey(storage: { storage_pool_id?: string; storage_location_id?: string }) { return storage.storage_pool_id ? `pool:${storage.storage_pool_id}` : storage.storage_location_id ? `location:${storage.storage_location_id}` : ""; }
