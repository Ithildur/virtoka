import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { AlertTriangle } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from "react";

import { accountAPI, ApiError, apiMessage } from "./api/client";
import type { Principal, User } from "./api/types";
import { AppShell } from "./components/app-shell";
import { RouteAreaProvider } from "./components/route-area";
import { UserNotices } from "./components/user-notices";
import { UserShell } from "./components/user-shell";
import { StatePanel } from "./components/ui";
import { useRoute } from "./hooks/use-route";
import { useI18n, type Translate } from "./i18n";
import { impersonatedUserID, leaveImpersonation, notifySessionChange, restoreTabSession } from "./lib/session";
import { loginDestination, loginPath, navigate, type Route } from "./routes";
import { LoginView } from "./views/login-view";

const AccountView = lazy(() => import("./views/account-view").then((module) => ({ default: module.AccountView })));
const DashboardView = lazy(() => import("./views/dashboard-view").then((module) => ({ default: module.DashboardView })));
const HostsView = lazy(() => import("./views/infrastructure-views").then((module) => ({ default: module.HostsView })));
const HostView = lazy(() => import("./views/infrastructure-views").then((module) => ({ default: module.HostView })));
const AvailabilityZonesView = lazy(() => import("./views/availability-zone-view").then((module) => ({ default: module.AvailabilityZonesView })));
const IPView = lazy(() => import("./views/ip-view").then((module) => ({ default: module.IPView })));
const PlansView = lazy(() => import("./views/management-views").then((module) => ({ default: module.PlansView })));
const BackupPlansView = lazy(() => import("./views/backup-plan-view").then((module) => ({ default: module.BackupPlansView })));
const UsersView = lazy(() => import("./views/management-views").then((module) => ({ default: module.UsersView })));
const ImageView = lazy(() => import("./views/media-view").then((module) => ({ default: module.ImageView })));
const MediaView = lazy(() => import("./views/media-view").then((module) => ({ default: module.MediaView })));
const OperationsView = lazy(() => import("./views/operations-view").then((module) => ({ default: module.OperationsView })));
const MaintenanceView = lazy(() => import("./views/maintenance-view").then((module) => ({ default: module.MaintenanceView })));
const ServerView = lazy(() => import("./views/server-views").then((module) => ({ default: module.ServerView })));
const ServersView = lazy(() => import("./views/servers-view").then((module) => ({ default: module.ServersView })));
const AuditView = lazy(() => import("./views/system-views").then((module) => ({ default: module.AuditView })));
const NotificationsView = lazy(() => import("./views/system-views").then((module) => ({ default: module.NotificationsView })));
const QueueView = lazy(() => import("./views/system-views").then((module) => ({ default: module.QueueView })));
const PlatformSettingsView = lazy(() => import("./views/system-views").then((module) => ({ default: module.PlatformSettingsView })));
const MailSettingsView = lazy(() => import("./views/system-views").then((module) => ({ default: module.MailSettingsView })));
const SystemSettingsView = lazy(() => import("./views/system-views").then((module) => ({ default: module.SystemSettingsView })));
const UsageView = lazy(() => import("./views/usage-view").then((module) => ({ default: module.UsageView })));
const GroupsView = lazy(() => import("./views/groups-view").then((module) => ({ default: module.GroupsView })));
const GroupView = lazy(() => import("./views/groups-view").then((module) => ({ default: module.GroupView })));

type SessionState =
  | { state: "loading"; principal: null; error: null }
  | { state: "anonymous"; principal: null; error: null }
  | { state: "authenticated"; principal: Principal; error: null }
  | { state: "failed"; principal: null; error: string };

const ticketRenewalMilliseconds = 15 * 60_000;

export function App() {
  const { t } = useI18n();
  const route = useRoute();
  const [session, setSession] = useState<SessionState>({ state: "loading", principal: null, error: null });
  const [loggingOut, setLoggingOut] = useState(false);
  const [logoutError, setLogoutError] = useState<string | null>(null);

  const loadSession = useCallback(async (initial: boolean, signal?: AbortSignal) => {
    if (initial) setSession({ state: "loading", principal: null, error: null });
    try {
      if (!await restoreTabSession()) {
        setSession({ state: "failed", principal: null, error: "无法获取模拟登录身份，请从管理端重新打开" });
        return;
      }
      const entering = impersonatedUserID && location.hash === "#impersonate";
      const response = await accountAPI<{ principal: Principal }>(
        entering ? "/api/v1/auth/session/impersonate" : "/api/v1/auth/session",
        { method: entering ? "POST" : "GET", signal, unauthorized: impersonatedUserID ? "redirect" : "reject" },
      );
      if (signal?.aborted) return;
      if (entering) history.replaceState(history.state, "", location.pathname + location.search);
      setSession({ state: "authenticated", principal: response.principal, error: null });
    } catch (error) {
      if (signal?.aborted) return;
      if (error instanceof ApiError && error.status === 401) {
        setSession({ state: "anonymous", principal: null, error: null });
      } else if (initial) {
        setSession({ state: "failed", principal: null, error: apiMessage(error) });
      }
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void loadSession(true, controller.signal);
    return () => controller.abort();
  }, [loadSession]);

  useEffect(() => {
    if (session.state !== "authenticated") return;
    const controller = new AbortController();

    async function renewTicket() {
      try {
        const response = await accountAPI<{ principal: Principal }>("/api/v1/auth/session", {
          method: "POST",
          signal: controller.signal,
          unauthorized: impersonatedUserID ? "redirect" : "reject",
        });
        if (!controller.signal.aborted) {
          setSession({ state: "authenticated", principal: response.principal, error: null });
        }
      } catch (error) {
        if (!controller.signal.aborted && error instanceof ApiError && error.status === 401) {
          setSession({ state: "anonymous", principal: null, error: null });
        }
      }
    }

    const timer = window.setInterval(() => void renewTicket(), ticketRenewalMilliseconds);
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
  }, [session.state]);

  useEffect(() => {
    if (session.state === "anonymous" && (route.area !== "user" || route.page !== "login")) navigate(loginPath(), true);
  }, [route.area, route.page, session.state]);

  const finishLogin = (principal: Principal) => {
    notifySessionChange();
    setSession({ state: "authenticated", principal, error: null });
    navigate(loginDestination() ?? principalHome(principal), true);
  };

  const updateProfile = (user: User) => {
    setSession((current) => current.state === "authenticated" && current.principal.id === user.id
      ? { ...current, principal: { ...current.principal, display_name: user.last_name } }
      : current);
  };

  const logout = async () => {
    setLoggingOut(true); setLogoutError(null);
    try {
      await accountAPI<void>("/api/v1/auth/logout", { method: "POST", body: {} });
      if (session.principal?.impersonator_id) return leaveImpersonation();
      notifySessionChange();
      setSession({ state: "anonymous", principal: null, error: null });
      navigate("/login", true);
    } catch (error) { setLogoutError(apiMessage(error)); }
    finally { setLoggingOut(false); }
  };

  if (session.state === "loading" || session.state === "anonymous" && (route.area !== "user" || route.page !== "login")) return <main aria-live="polite" className="grid min-h-dvh place-items-center bg-background" role="status"><span className="text-sm text-muted">{t("正在验证会话")}…</span></main>;
  if (session.state === "failed") return <main className="grid min-h-dvh place-items-center bg-background p-4"><Alert className="max-w-lg" status="danger"><Alert.Indicator><AlertTriangle aria-hidden="true" className="size-4" /></Alert.Indicator><Alert.Content><Alert.Description>{t(session.error)}</Alert.Description></Alert.Content><Button size="sm" variant="danger-soft" onPress={() => void loadSession(true)}>{t("重试")}</Button></Alert></main>;
  if (session.state === "anonymous") return <LoginView onLogin={finishLogin} />;

  return <AuthenticatedApp route={route} principal={session.principal} busy={loggingOut} logoutError={logoutError} onLogout={() => void logout()} onProfileSaved={updateProfile} />;
}

function AuthenticatedApp({ route, principal, busy, logoutError, onLogout, onProfileSaved }: { route: Route; principal: Principal; busy: boolean; logoutError: string | null; onLogout: () => void; onProfileSaved: (user: User) => void }) {
  const { t } = useI18n();
  const allowed = useMemo(() => routeAllowed(route, principal), [principal, route]);
  const home = principalHome(principal);
  useEffect(() => { if (route.page === "login") navigate(loginDestination() ?? home, true); }, [route.page, home]);
  if (route.page === "login") return null;
  const displayRoute: Route = allowed ? route : { area: principal.role === "user" || route.area === "user" && principal.kind === "user" ? "user" : "admin", page: "not-found" };
  const pagePrincipal: Principal = displayRoute.area === "user"
    ? { ...principal, role: "user", owner_scope_id: principal.id }
    : principal;
  const Shell = displayRoute.area === "user" ? UserShell : AppShell;
  const content = <Shell principal={principal} route={displayRoute} title={allowed ? routeTitle(displayRoute, t) : t("无法访问")} busy={busy} onLogout={onLogout}>
    {logoutError ? <StatePanel error={logoutError} loading={false} /> : null}
    {allowed ? <Suspense fallback={<StatePanel loading error={null} />}>
      <RouteView route={displayRoute} principal={pagePrincipal} notFound={t("页面不存在")} onProfileSaved={onProfileSaved} />
    </Suspense> : <Alert status="warning">
      <Alert.Indicator><AlertTriangle aria-hidden="true" className="size-4" /></Alert.Indicator>
      <Alert.Content><Alert.Description>{t("你没有访问此页面的权限")}</Alert.Description></Alert.Content>
      <Button size="sm" variant="secondary" onPress={() => navigate(home, true)}>{t("返回概览")}</Button>
    </Alert>}
  </Shell>;
  return (
    <RouteAreaProvider key={`${displayRoute.area}:${principal.id}:${principal.role}`} area={displayRoute.area}>
      {displayRoute.area === "user" ? <UserNotices accountID={principal.id}>{content}</UserNotices> : content}
    </RouteAreaProvider>
  );
}

function RouteView({ route, principal, notFound, onProfileSaved }: { route: Route; principal: Principal; notFound: string; onProfileSaved: (user: User) => void }) {
  switch (route.page) {
    case "dashboard": return <DashboardView />;
    case "servers": return <ServersView principal={principal} />;
    case "server": return <ServerView key={"server:" + route.id} id={route.id} tab={route.tab} principal={principal} />;
    case "hosts": return <HostsView principal={principal} />;
    case "host": return <HostView key={"host:" + route.id} id={route.id} principal={principal} />;
    case "availability-zones": return <AvailabilityZonesView principal={principal} />;
    case "ip": return <IPView principal={principal} />;
    case "media": return <MediaView principal={principal} />;
    case "image": return <ImageView key={"image:" + route.id} id={route.id} principal={principal} />;
    case "tasks": return <OperationsView principal={principal} />;
    case "maintenances": return <MaintenanceView principal={principal} />;
    case "maintenance": return <MaintenanceView key={"maintenance:" + route.id} principal={principal} selectedID={route.id} />;
    case "task": return <OperationsView key={"task:" + route.id} principal={principal} selectedID={route.id} />;
    case "users": return <UsersView principal={principal} />;
    case "user": return <UsersView key={"user:" + route.id} principal={principal} selectedID={route.id} />;
    case "plans": return <PlansView principal={principal} />;
    case "plan": return <PlansView key={"plan:" + route.id} principal={principal} selectedID={route.id} />;
    case "backup-plans": return <BackupPlansView principal={principal} />;
    case "backup-plan": return <BackupPlansView key={"backup-plan:" + route.id} principal={principal} selectedID={route.id} />;
    case "usage": return <UsageView />;
    case "usage-cycle": return <UsageView key={"usage:" + route.id} selectedID={route.id} />;
    case "notifications": return <NotificationsView />;
	case "queue": return <QueueView />;
	case "groups": return <GroupsView principal={principal} />;
	case "group-members": return <GroupView key={"group-members:" + route.id} id={route.id} tab="members" principal={principal} />;
	case "group-servers": return <GroupView key={"group-servers:" + route.id} id={route.id} tab="servers" principal={principal} />;
	case "group-server": return <GroupView key={"group-server:" + route.id + ":" + route.serverID} id={route.id} tab="servers" selectedServerID={route.serverID} principal={principal} />;
    case "account": return <AccountView principal={principal} onProfileSaved={onProfileSaved} />;
    case "audit": return <AuditView />;
    case "platform-settings": return <PlatformSettingsView principal={principal} />;
    case "mail-settings": return <MailSettingsView principal={principal} />;
    case "system-settings": return <SystemSettingsView principal={principal} />;
    case "not-found": return <StatePanel loading={false} error={null} empty={notFound} />;
  }
}

function routeAllowed(route: Route, principal: Principal) {
  if (route.page === "login") return false;
  if (route.area === "user" && principal.kind !== "user") return false;
  if (route.area === "admin" && principal.role === "user") return false;
  if (route.page === "not-found") return true;
  if (route.area === "user") return ["dashboard", "servers", "server", "tasks", "task", "usage", "usage-cycle", "notifications", "groups", "group-members", "group-servers", "group-server", "account"].includes(route.page);
  if (route.page === "notifications") return false;
  if (route.page === "audit") return principal.role === "administrator" || principal.role === "operator" || principal.role === "support";
  if (route.page === "platform-settings" || route.page === "system-settings" || route.page === "mail-settings") return principal.role === "administrator" || principal.role === "operator" || principal.role === "viewer";
  return true;
}

function principalHome(principal: Pick<Principal, "role">) {
  return principal.role === "user" ? "/overview" : "/admin/overview";
}

function routeTitle(route: Route, t: Translate) {
  switch (route.page) {
    case "login": return t("登录");
    case "dashboard": return t("概览");
    case "servers": return t("nav.servers");
    case "server": return t("实例详情");
    case "hosts": return t("nav.hosts");
    case "host": return t("宿主机详情");
    case "availability-zones": return t("可用区");
    case "ip": return t("IP");
    case "media": return t("nav.media");
    case "image": return t("镜像详情");
    case "tasks": return t("任务");
    case "maintenances": case "maintenance": return t("服务通知管理");
    case "task": return t("任务详情");
    case "users": case "user": return t("用户");
    case "plans": case "plan": return t("套餐");
    case "backup-plans": return t("nav.backupPlans");
    case "backup-plan": return t("备份计划");
    case "usage": return t("用量");
    case "usage-cycle": return t("用量周期");
	case "notifications": return t("消息中心");
	case "queue": return t("nav.queue");
	case "groups": return t("用户组");
	case "group-members": return t("成员");
	case "group-servers": case "group-server": return t("委派实例");
	case "account": return t("账户");
    case "audit": return t("审计");
    case "platform-settings": return t("nav.platformSettings");
    case "mail-settings": return t("nav.mailSettings");
    case "system-settings": return t("nav.systemSettings");
    default: return t("页面不存在");
  }
}
