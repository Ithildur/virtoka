import { Avatar } from "@heroui/react/avatar";
import { Alert } from "@heroui/react/alert";
import { Breadcrumbs } from "@heroui/react/breadcrumbs";
import { Button } from "@heroui/react/button";
import { Dropdown } from "@heroui/react/dropdown";
import { Label } from "@heroui/react/label";
import { Navbar } from "@heroui-pro/react/navbar";
import {
  Bell,
  ChartNoAxesCombined,
  CircleUserRound,
  FileClock,
  Gauge,
  Languages,
  LogOut,
  Moon,
  Server,
  Sun,
  ShieldCheck,
  type LucideIcon,
} from "lucide-react";
import { useState, type ReactNode } from "react";

import type { Principal } from "../api/types";
import { useI18n, type Translate } from "../i18n";
import { navigate, type Route } from "../routes";
import { initialTheme, persistTheme, type ThemeMode } from "../theme";
import { IconButton } from "./ui";
import { useBranding, usePageTitle } from "./appearance-provider";
import { SiteLogo } from "./site-logo";

type UserNavItem = {
  id: "dashboard" | "servers" | "usage";
  href: string;
  label: string;
  icon: LucideIcon;
};

export function UserShell({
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
  usePageTitle(title, principal);
  const parent = userRouteParent(route, t);
  const resourceHeading = route.page === "server" || ["group-members", "group-servers", "group-server"].includes(route.page);
  const pageWidth = userPageWidth(route);

  return (
    <div className="user-shell min-h-dvh bg-background text-foreground">
      <a className="skip-link" href="#main-content" onClick={() => document.getElementById("main-content")?.focus()}>{t("跳到主要内容")}</a>
      <UserNavigation busy={busy} principal={principal} route={route} onLogout={onLogout} />
      <main className="user-main" id="main-content" tabIndex={-1}>
        <div className="mx-auto flex w-full max-w-[1500px] min-w-0 flex-col gap-5">
          {principal.impersonator_id ? <Alert status="warning"><Alert.Content><Alert.Title>{t("模拟登录中")}</Alert.Title><Alert.Description>{principal.display_name}</Alert.Description></Alert.Content><Button isPending={busy} size="sm" variant="secondary" onPress={onLogout}>{t("退出模拟登录")}</Button></Alert> : null}
          <header className={"user-page-header min-w-0 " + pageWidth}>
            {parent ? (
              <Breadcrumbs aria-label={t("页面位置")} className="mb-1 text-xs text-muted">
                <Breadcrumbs.Item href={parent.href}>{parent.label}</Breadcrumbs.Item>
                <Breadcrumbs.Item>{title}</Breadcrumbs.Item>
              </Breadcrumbs>
            ) : null}
            {!resourceHeading ? <h1 className="min-w-0 break-words text-2xl font-semibold tracking-tight text-balance sm:text-[1.75rem]">{title}</h1> : null}
          </header>
          <div className={"min-w-0 " + pageWidth}>{children}</div>
        </div>
      </main>
    </div>
  );
}

function UserNavigation({ principal, route, busy, onLogout }: {
  principal: Principal;
  route: Route;
  busy: boolean;
  onLogout: () => void;
}) {
  const { t } = useI18n();
  const { site_name } = useBranding();
  const items: UserNavItem[] = [
    { id: "dashboard", href: "/overview", label: t("nav.dashboard"), icon: Gauge },
    { id: "servers", href: "/servers", label: t("nav.servers"), icon: Server },
    { id: "usage", href: "/usage", label: t("nav.usage"), icon: ChartNoAxesCombined },
  ];
  const current = userSection(route);

  return (
    <Navbar
      className="user-navbar border-b border-separator bg-background"
      height="3.75rem"
      maxWidth="full"
      navigate={(href) => navigate(href)}
      position="sticky"
      shouldBlockScroll
      size="sm"
    >
      <Navbar.Header>
        <Navbar.Brand className="mr-2">
          <Navbar.Item aria-label={site_name} className="gap-2.5 px-0" href="/overview">
            <SiteLogo />
            <span className="hidden max-w-48 truncate text-sm font-semibold tracking-tight min-[420px]:inline" title={site_name}>{site_name}</span>
          </Navbar.Item>
        </Navbar.Brand>

        <Navbar.Content className="hidden gap-1 md:flex">
          {items.map((item) => (
            <Navbar.Item className="gap-2 px-3" href={item.href} isCurrent={current === item.id} key={item.id}>
              <item.icon aria-hidden="true" className="size-4" />{item.label}
            </Navbar.Item>
          ))}
        </Navbar.Content>

        <Navbar.Spacer />

        <Navbar.Content className="gap-0.5">
          <Navbar.Item aria-label={t("nav.notifications")} href="/notifications" isCurrent={current === "notifications"}>
            <Bell aria-hidden="true" data-slot="icon" />
          </Navbar.Item>
          <AccountMenu busy={busy} principal={principal} onLogout={onLogout} />
          {principal.role !== "user" ? <IconButton label={t("管理界面")} size="sm" variant="ghost" onPress={() => navigate("/admin/overview")}>
            <ShieldCheck aria-hidden="true" className="size-4" />
          </IconButton> : null}
          <Navbar.MenuToggle className="md:hidden" srLabel={t("切换导航")} />
        </Navbar.Content>
      </Navbar.Header>

      <Navbar.Menu>
        {items.map((item) => {
          const Icon = item.icon;
          return (
            <Navbar.MenuItem className="gap-3" href={item.href} isCurrent={current === item.id} key={item.id}>
              <Icon aria-hidden="true" className="size-4 text-muted" />
              {item.label}
            </Navbar.MenuItem>
          );
        })}
      </Navbar.Menu>
    </Navbar>
  );
}

function AccountMenu({ principal, busy, onLogout }: { principal: Principal; busy: boolean; onLogout: () => void }) {
  const { locale, setLocale, t } = useI18n();
  const logoutLabel = principal.impersonator_id ? t("退出模拟登录") : t("action.logout");
  const [theme, setTheme] = useState<ThemeMode>(() => initialTheme());
  const select = (key: React.Key) => {
    const action = String(key);
    if (action === "account") navigate("/account");
    if (action === "tasks") navigate("/tasks");
    if (action === "language") setLocale(locale === "zh" ? "en" : "zh");
    if (action === "theme") {
      const next = theme === "dark" ? "light" : "dark";
      setTheme(next);
      persistTheme(next);
    }
    if (action === "logout") onLogout();
  };

  return (
    <Dropdown>
      <Button aria-label={t("账户菜单")} className="h-9 min-w-0 gap-2 px-1.5 sm:px-2" isPending={busy} variant="ghost">
        <Avatar className="size-7" color="accent" variant="soft"><Avatar.Fallback>{userInitials(principal.display_name)}</Avatar.Fallback></Avatar>
        <span className="hidden max-w-28 truncate text-sm font-medium lg:inline">{principal.display_name}</span>
      </Button>
      <Dropdown.Popover className="min-w-56" placement="bottom end">
        <Dropdown.Menu aria-label={t("账户菜单")} onAction={select}>
          <Dropdown.Item id="account" textValue={t("账户")}>
            <CircleUserRound aria-hidden="true" className="size-4 text-muted" />
            <Label>{t("账户")}</Label>
          </Dropdown.Item>
          <Dropdown.Item id="tasks" textValue={t("任务")}>
            <FileClock aria-hidden="true" className="size-4 text-muted" />
            <Label>{t("任务")}</Label>
          </Dropdown.Item>
          <Dropdown.Item id="language" textValue={t("action.language")}>
            <Languages aria-hidden="true" className="size-4 text-muted" />
            <Label>{t(locale === "zh" ? "language.en" : "language.zh")}</Label>
          </Dropdown.Item>
          <Dropdown.Item id="theme" textValue={t("action.theme")}>
            {theme === "dark" ? <Sun aria-hidden="true" className="size-4 text-muted" /> : <Moon aria-hidden="true" className="size-4 text-muted" />}
            <Label>{t(theme === "dark" ? "切换到浅色" : "切换到深色")}</Label>
          </Dropdown.Item>
          <Dropdown.Item id="logout" textValue={logoutLabel} variant="danger">
            <LogOut aria-hidden="true" className="size-4" />
            <Label>{logoutLabel}</Label>
          </Dropdown.Item>
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  );
}

function userRouteParent(route: Route, t: Translate): { href: string; label: string } | null {
  switch (route.page) {
    case "server": return { href: "/servers", label: t("nav.servers") };
    case "task": return { href: "/tasks", label: t("nav.tasks") };
    case "usage-cycle": return { href: "/usage", label: t("nav.usage") };
    case "group-members":
    case "group-servers":
    case "group-server": return { href: "/account", label: t("账户") };
    default: return null;
  }
}

function userSection(route: Route) {
  switch (route.page) {
    case "server": return "servers";
    case "usage-cycle": return "usage";
    case "group-members":
    case "group-servers":
    case "group-server": return "groups";
    case "task": return "tasks";
    default: return route.page;
  }
}

function userInitials(name: string) {
  return name.trim().slice(0, 2).toUpperCase() || "U";
}

function userPageWidth(route: Route) {
  switch (route.page) {
    case "account":
    case "usage-cycle":
      return "mx-auto w-full max-w-5xl";
    case "tasks":
    case "task":
    case "notifications":
    case "groups":
    case "group-members":
    case "group-servers":
    case "group-server":
      return "mx-auto w-full max-w-6xl";
    default:
      return "w-full";
  }
}
