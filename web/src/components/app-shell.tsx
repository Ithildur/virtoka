import { Button } from "@heroui/react/button";
import { Breadcrumbs } from "@heroui/react/breadcrumbs";
import { Dropdown } from "@heroui/react/dropdown";
import { Label } from "@heroui/react/label";
import { Command } from "@heroui-pro/react/command";
import { Sidebar } from "@heroui-pro/react/sidebar";
import {
  Search,
  Boxes,
  ChartNoAxesCombined,
  CircleUserRound,
  CreditCard,
  DatabaseBackup,
  FileClock,
  Wrench,
  Gauge,
  HardDrive,
  Languages,
  ListTodo,
  LogOut,
  Mail,
  MapPinned,
  Moon,
  Network,
  Server,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Sun,
  Users,
  UsersRound,
  UserRoundCog,
  type LucideIcon,
} from "lucide-react";
import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";

import type { Principal } from "../api/types";
import { useI18n, type Locale, type Translate } from "../i18n";
import { readStored, writeStored } from "../lib/browser-storage";
import { adminPath, navigate, type Route } from "../routes";
import { initialTheme, persistTheme, type ThemeMode } from "../theme";
import { IconButton } from "./ui";
import { useBranding, usePageTitle } from "./appearance-provider";
import { SiteLogo } from "./site-logo";

type NavItem = {
  id: string;
  href: string;
  label: string;
  icon: LucideIcon;
  roles?: Principal["role"][];
  section: "primary" | "infrastructure" | "operations" | "system";
};

const sidebarStorageKey = "virtoka.sidebar.open";

type PageHeaderRegistration = {
  actionTarget: HTMLDivElement | null;
  titleActionTarget: HTMLDivElement | null;
  setTitle: (title: string | null) => void;
};

const PageHeaderContext = createContext<PageHeaderRegistration | null>(null);

export function PageHeader({ title, titleAction, action }: { title: string; titleAction?: ReactNode; action?: ReactNode }) {
  const registration = useContext(PageHeaderContext);
  const setTitle = registration?.setTitle;

  useLayoutEffect(() => {
    if (!setTitle) return;
    setTitle(title);
    return () => setTitle(null);
  }, [setTitle, title]);

  return (
    <>
      {registration?.titleActionTarget && titleAction ? createPortal(titleAction, registration.titleActionTarget) : null}
      {registration?.actionTarget && action ? createPortal(action, registration.actionTarget) : null}
    </>
  );
}

export function AppShell({
  children,
  principal,
  route,
  title,
  busy,
  onLogout,
}: {
  children: ReactNode;
  principal: Principal;
  route: Route;
  title: string;
  busy: boolean;
  onLogout: () => void;
}) {
  const { t } = useI18n();
  const [sidebarDefaultOpen] = useState(() => readStored(sidebarStorageKey) !== "collapsed");
  const [pageTitle, setPageTitle] = useState<string | null>(null);
  const [pageTitleActionTarget, setPageTitleActionTarget] = useState<HTMLDivElement | null>(null);
  const [pageActionTarget, setPageActionTarget] = useState<HTMLDivElement | null>(null);
  const pageHeaderRegistration = useMemo(() => ({
    actionTarget: pageActionTarget,
    titleActionTarget: pageTitleActionTarget,
    setTitle: setPageTitle,
  }), [pageActionTarget, pageTitleActionTarget]);
  const items = useMemo(() => navigationItems(principal.role, t), [principal.role, t]);
  const parent = routeParent(route, t);
  const resolvedTitle = pageTitle ?? title;
  usePageTitle(resolvedTitle);
  return (
    <PageHeaderContext.Provider value={pageHeaderRegistration}>
      <Sidebar.Provider
        className="app-shell min-h-dvh bg-background text-foreground"
        collapsible="icon"
        defaultOpen={sidebarDefaultOpen}
        navigate={(href) => navigate(String(href))}
        onOpenChange={(open) => writeStored(sidebarStorageKey, open ? "expanded" : "collapsed")}
        toggleShortcut={false}
      >
        <a className="skip-link" href="#main-content" onClick={() => document.getElementById("main-content")?.focus()}>{t("跳到主要内容")}</a>
        <Navigation items={items} principal={principal} route={route} busy={busy} onLogout={onLogout} />
        <Sidebar.Main className="app-main min-w-0 bg-background text-foreground" id="main-content" tabIndex={-1}>
          <div className="mx-auto flex w-full max-w-[1920px] min-w-0 flex-col gap-3">
            <header className="app-page-header flex min-h-11 min-w-0 flex-wrap items-start gap-x-2.5 gap-y-2 pb-1 sm:flex-nowrap">
              <Sidebar.Trigger aria-label={t("切换导航")} className="-ml-1 shrink-0" />
              <div className="min-w-0 flex-1 pt-0.5">
                {parent ? (
                  <Breadcrumbs aria-label={t("页面位置")} className="mb-0.5 text-xs text-muted">
                    <Breadcrumbs.Item href={parent.href}>{parent.label}</Breadcrumbs.Item>
                    <Breadcrumbs.Item>{resolvedTitle}</Breadcrumbs.Item>
                  </Breadcrumbs>
                ) : null}
                <div className="flex min-w-0 items-center gap-1">
                  <h1 className="min-w-0 break-words text-xl font-semibold tracking-tight text-balance sm:text-2xl">{resolvedTitle}</h1>
                  <div ref={setPageTitleActionTarget} className="flex shrink-0 translate-y-px items-center empty:hidden" />
                </div>
              </div>
              <PageSearch items={items} />
              <div ref={setPageActionTarget} className="flex w-full flex-wrap items-center gap-2 pl-9 empty:hidden sm:ml-auto sm:w-auto sm:shrink-0 sm:self-end sm:justify-end sm:pl-0" />
            </header>
            {children}
          </div>
        </Sidebar.Main>
      </Sidebar.Provider>
    </PageHeaderContext.Provider>
  );
}

function navigationItems(role: Principal["role"], t: Translate) {
  const items: NavItem[] = [
    { id: "dashboard", href: adminPath("/overview"), label: t("nav.dashboard"), icon: Gauge, section: "primary" },
    { id: "servers", href: adminPath("/servers"), label: t("nav.servers"), icon: Boxes, section: "primary" },
    { id: "availability-zones", href: adminPath("/availability-zones"), label: t("nav.availabilityZones"), icon: MapPinned, roles: ["administrator", "operator", "support", "viewer"], section: "infrastructure" },
    { id: "hosts", href: adminPath("/hosts"), label: t("nav.hosts"), icon: Server, roles: ["administrator", "operator", "support", "viewer"], section: "infrastructure" },
    { id: "ip", href: adminPath("/ip"), label: t("IP"), icon: Network, roles: ["administrator", "operator", "support", "viewer"], section: "infrastructure" },
    { id: "media", href: adminPath("/media"), label: t("nav.media"), icon: HardDrive, roles: ["administrator", "operator", "support", "viewer"], section: "infrastructure" },
    { id: "tasks", href: adminPath("/tasks"), label: t("nav.tasks"), icon: FileClock, section: "operations" },
    { id: "maintenances", href: adminPath("/notices"), label: t("服务通知管理"), icon: Wrench, section: "operations" },
    { id: "users", href: adminPath("/users"), label: t("nav.users"), icon: Users, roles: ["administrator", "operator", "support", "viewer"], section: "operations" },
    { id: "groups", href: adminPath("/groups"), label: t("nav.groups"), icon: UsersRound, section: "operations" },
    { id: "plans", href: adminPath("/plans"), label: t("nav.plans"), icon: CreditCard, roles: ["administrator", "operator", "support", "viewer"], section: "operations" },
    { id: "backup-plans", href: adminPath("/backup-plans"), label: t("nav.backupPlans"), icon: DatabaseBackup, roles: ["administrator", "operator", "support", "viewer"], section: "operations" },
    { id: "usage", href: adminPath("/usage"), label: t("nav.usage"), icon: ChartNoAxesCombined, section: "operations" },
    { id: "queue", href: adminPath("/queue"), label: t("nav.queue"), icon: ListTodo, section: "operations" },
    { id: "audit", href: adminPath("/system/audit"), label: t("nav.audit"), icon: ShieldCheck, roles: ["administrator", "operator", "support"], section: "system" },
    { id: "platform-settings", href: adminPath("/settings/platform"), label: t("nav.platformSettings"), icon: SlidersHorizontal, roles: ["administrator", "operator", "viewer"], section: "system" },
    { id: "mail-settings", href: adminPath("/settings/mail"), label: t("nav.mailSettings"), icon: Mail, roles: ["administrator", "operator", "viewer"], section: "system" },
    { id: "system-settings", href: adminPath("/settings/system"), label: t("nav.systemSettings"), icon: Settings, roles: ["administrator", "operator", "viewer"], section: "system" },
  ];
  return items.filter((item) => !item.roles || item.roles.includes(role));
}

function PageSearch({ items }: { items: NavItem[] }) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const label = t("搜索页面");
  useEffect(() => {
    const handleShortcut = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.altKey || event.shiftKey || event.isComposing) return;
      if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "k") return;
      if (document.querySelector('[aria-modal="true"]') || event.target instanceof Element &&
        event.target.closest('input, textarea, [contenteditable="true"], canvas')) return;
      event.preventDefault();
      setOpen(true);
    };
    window.addEventListener("keydown", handleShortcut);
    return () => window.removeEventListener("keydown", handleShortcut);
  }, []);

  return (
    <>
      <Button aria-label={label} aria-keyshortcuts="Control+k Meta+k" className="page-search" variant="ghost" onPress={() => setOpen(true)}>
        <Search aria-hidden="true" className="size-4" />
        <span className="hidden lg:inline">{label}</span>
        <kbd aria-hidden="true" className="ml-auto hidden text-xs lg:inline">{/Mac/.test(navigator.platform) ? "⌘ K" : "Ctrl K"}</kbd>
      </Button>
      <Command>
        <Command.Backdrop isOpen={open} onOpenChange={setOpen}>
          <Command.Container>
            <Command.Dialog aria-label={label}>
              <Command.InputGroup aria-label={label}>
                <Command.InputGroup.Prefix><Search aria-hidden="true" /></Command.InputGroup.Prefix>
                <Command.InputGroup.Input placeholder={label + "…"} />
                <Command.InputGroup.ClearButton />
              </Command.InputGroup>
              <Command.List aria-label={t("主导航")} renderEmptyState={() => t("没有匹配的页面")}
                onAction={(href) => { setOpen(false); navigate(String(href)); }}>
                {items.map(({ href, label, icon: Icon }) => (
                  <Command.Item id={href} key={href} textValue={label}>
                    <Icon aria-hidden="true" className="size-4 text-muted" />
                    <span>{label}</span>
                  </Command.Item>
                ))}
              </Command.List>
            </Command.Dialog>
          </Command.Container>
        </Command.Backdrop>
      </Command>
    </>
  );
}

function Navigation({ items, principal, route, busy, onLogout }: {
  items: NavItem[];
  principal: Principal;
  route: Route;
  busy: boolean;
  onLogout: () => void;
}) {
  const { t } = useI18n();
  const { site_name } = useBranding();
  const [theme, setTheme] = useState<ThemeMode>(() => initialTheme());
  const toggleTheme = () => {
    const next = theme === "dark" ? "light" : "dark";
    setTheme(next);
    persistTheme(next);
  };
  const current = currentSection(route);

  const content = (
    <>
      <Sidebar.Header>
        <div className="flex w-full min-w-0 items-center gap-2.5">
          <SiteLogo />
          <div className="min-w-0" data-sidebar="label">
            <p className="truncate text-sm font-semibold" title={site_name}>{site_name}</p>
          </div>
          <Sidebar.Trigger aria-label={t("关闭导航")} className="ml-auto md:hidden" />
        </div>
      </Sidebar.Header>
      <Sidebar.Content className="pt-2">
        <NavGroup current={current} items={items} section="primary" label={t("主导航")} />
        <NavGroup current={current} items={items} section="infrastructure" label={t("nav.infrastructure")} showLabel />
        <NavGroup current={current} items={items} section="operations" label={t("nav.operations")} showLabel />
        <NavGroup current={current} items={items} section="system" label={t("nav.system")} showLabel />
      </Sidebar.Content>
      <Sidebar.Footer className="p-3 pt-5">
        <div className="app-sidebar-account-row mb-2 flex min-w-0 items-center gap-1">
          <a aria-current={route.page === "account" ? "page" : undefined} aria-label={t("账号安全")} className="app-account-link flex min-w-0 flex-1 items-center gap-2 rounded-lg px-2 py-1.5 hover:bg-default aria-[current=page]:bg-accent-soft" href={adminPath("/account")}>
            <CircleUserRound aria-hidden="true" className="size-5 shrink-0 text-muted" />
            <span className="min-w-0" data-sidebar="label">
              <span className="block truncate text-sm font-medium">{principal.display_name}</span>
              <span className="block truncate text-xs text-muted">{t(principal.role)}</span>
            </span>
          </a>
          {principal.kind === "user" ? <IconButton className="app-user-interface-switch shrink-0 text-muted" label={t("用户界面")} size="sm" variant="ghost" onPress={() => navigate("/overview")}>
            <UserRoundCog aria-hidden="true" className="size-4" />
          </IconButton> : null}
        </div>
        <FooterActions busy={busy} theme={theme} onToggleTheme={toggleTheme} onLogout={onLogout} />
      </Sidebar.Footer>
      <Sidebar.Rail aria-label={t("切换导航")} />
    </>
  );

  return (
    <>
      <Sidebar aria-label={t("主导航")}>{content}</Sidebar>
      <Sidebar.Mobile backdrop="blur">{content}</Sidebar.Mobile>
    </>
  );
}

function NavGroup({ current, items, section, label, showLabel = false }: { current: string; items: NavItem[]; section: NavItem["section"]; label: string; showLabel?: boolean }) {
  const sectionItems = items.filter((item) => item.section === section);
  if (sectionItems.length === 0) return null;
  return (
    <Sidebar.Group>
      {showLabel ? <Sidebar.GroupLabel>{label}</Sidebar.GroupLabel> : null}
      <Sidebar.Menu aria-label={label} showGuideLines={false}>
        {sectionItems.map((item) => <MenuItem key={item.id} item={item} current={current === item.id} />)}
      </Sidebar.Menu>
    </Sidebar.Group>
  );
}

function MenuItem({ item, current }: { item: NavItem; current: boolean }) {
  const Icon = item.icon;
  return (
    <Sidebar.MenuItem
      id={item.id}
      href={item.href}
      isCurrent={current}
      textValue={item.label}
      tooltip={item.label}
      className="app-nav-item"
    >
      <Sidebar.MenuIcon><Icon aria-hidden="true" className="size-4" /></Sidebar.MenuIcon>
      <Sidebar.MenuLabel>{item.label}</Sidebar.MenuLabel>
    </Sidebar.MenuItem>
  );
}

function FooterActions({ busy, theme, onToggleTheme, onLogout }: {
  busy: boolean;
  theme: ThemeMode;
  onToggleTheme: () => void;
  onLogout: () => void;
}) {
  const { locale, setLocale, t } = useI18n();
  return (
    <div className="app-sidebar-footer-actions flex min-w-0 items-center gap-1.5">
      <div className="min-w-0 flex-1" data-sidebar="label"><LanguageMenu locale={locale} onChange={setLocale} /></div>
      <IconButton aria-pressed={theme === "dark"} label={t("action.theme")} size="sm" variant="ghost" onPress={onToggleTheme}>
        {theme === "dark" ? <Sun aria-hidden="true" className="size-4" /> : <Moon aria-hidden="true" className="size-4" />}
      </IconButton>
      <IconButton label={t("action.logout")} isPending={busy} size="sm" variant="ghost" className="text-danger" onPress={onLogout}>
        <LogOut aria-hidden="true" className="size-4" />
      </IconButton>
    </div>
  );
}

function routeParent(route: Route, t: Translate): { href: string; label: string } | null {
  switch (route.page) {
    case "server": return { href: adminPath("/servers"), label: t("nav.servers") };
    case "host": return { href: adminPath("/hosts"), label: t("nav.hosts") };
    case "image": return { href: adminPath("/media"), label: t("nav.media") };
    case "task": return { href: adminPath("/tasks"), label: t("nav.tasks") };
    case "maintenance": return { href: adminPath("/notices"), label: t("服务通知管理") };
    case "user": return { href: adminPath("/users"), label: t("nav.users") };
    case "plan": return { href: adminPath("/plans"), label: t("nav.plans") };
    case "backup-plan": return { href: adminPath("/backup-plans"), label: t("nav.backupPlans") };
    case "group-members":
    case "group-servers":
    case "group-server": return { href: adminPath("/groups"), label: t("nav.groups") };
    default: return null;
  }
}

function LanguageMenu({ locale, onChange }: { locale: Locale; onChange: (locale: Locale) => void }) {
  const { t } = useI18n();
  return (
    <Dropdown>
      <Button fullWidth aria-label={t("action.language")} className="h-9 min-w-0 justify-start gap-2 px-2.5" size="sm" variant="ghost">
        <Languages aria-hidden="true" className="size-4 shrink-0 text-muted" />
        <span className="truncate text-sm">{t(locale === "zh" ? "language.zh" : "language.en")}</span>
      </Button>
      <Dropdown.Popover className="min-w-44" placement="top start">
        <Dropdown.Menu aria-label={t("action.language")} selectedKeys={new Set([locale])} selectionMode="single" onAction={(key) => onChange(String(key) as Locale)}>
          {(["zh", "en"] as const).map((option) => (
            <Dropdown.Item key={option} id={option} textValue={t(option === "zh" ? "language.zh" : "language.en")}>
              <Dropdown.ItemIndicator />
              <Label>{t(option === "zh" ? "language.zh" : "language.en")}</Label>
            </Dropdown.Item>
          ))}
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  );
}

function currentSection(route: Route) {
  switch (route.page) {
    case "server": return "servers";
    case "host": return "hosts";
    case "image": return "media";
    case "task": return "tasks";
    case "maintenance": return "maintenances";
    case "user": return "users";
    case "plan": return "plans";
    case "backup-plan": return "backup-plans";
    case "group-members":
    case "group-servers":
    case "group-server": return "groups";
    case "audit": return "audit";
    case "platform-settings": return "platform-settings";
    case "system-settings": return "system-settings";
    case "account": return "account";
    default: return route.page;
  }
}
