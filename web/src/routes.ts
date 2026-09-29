export type RouteArea = "user" | "admin";

type PageRoute =
  | { page: "login" }
  | { page: "dashboard" }
  | { page: "servers" }
  | { page: "server"; id: string; tab: ServerTab }
  | { page: "hosts" }
  | { page: "host"; id: number }
  | { page: "availability-zones" }
  | { page: "ip" }
  | { page: "media" }
  | { page: "image"; id: string }
  | { page: "tasks" }
  | { page: "maintenances" }
  | { page: "maintenance"; id: string }
  | { page: "task"; id: string }
  | { page: "users" }
  | { page: "user"; id: string }
  | { page: "plans" }
  | { page: "plan"; id: string }
  | { page: "backup-plans" }
  | { page: "backup-plan"; id: string }
  | { page: "usage" }
  | { page: "usage-cycle"; id: string }
  | { page: "notifications" }
  | { page: "queue" }
  | { page: "groups" }
  | { page: "group-members"; id: string }
  | { page: "group-servers"; id: string }
  | { page: "group-server"; id: string; serverID: string }
  | { page: "account" }
  | { page: "audit" }
  | { page: "platform-settings" }
  | { page: "mail-settings" }
  | { page: "system-settings" }
  | { page: "not-found" };

export type Route = PageRoute & { area: RouteArea };

export const serverTabs = [
  "overview",
  "metrics",
  "console",
  "configuration",
  "network",
  "storage",
  "backups",
  "access",
  "activity",
] as const;

export type ServerTab = typeof serverTabs[number];

export function parseRoute(location: Pick<Location, "pathname" | "search">): Route {
  const fullPath = normalizePath(location.pathname);
  const area = routeArea(fullPath);
  const path = area === "admin" ? normalizePath(fullPath.slice("/admin".length) || "/") : fullPath;
  return { area, ...parsePage(path, location.search, area) };
}

export function routeArea(pathname: string): RouteArea {
  const path = normalizePath(pathname);
  return path === "/admin" || path.startsWith("/admin/") ? "admin" : "user";
}

function parsePage(path: string, search: string, area: RouteArea): PageRoute {
  const segments = decodeSegments(path);
  if (segments === null) return { page: "not-found" };
  if (path === "/login") return { page: "login" };
  if (segments.length === 0 || path === "/overview") return { page: "dashboard" };
  if (path === "/servers") return { page: "servers" };
  if (segments[0] === "servers" && segments.length === 2 && segments[1]) {
    const selected = new URLSearchParams(search).get("tab") ?? "overview";
    const tab = serverTabs.includes(selected as ServerTab) ? (selected as ServerTab) : "overview";
    return { page: "server", id: segments[1], tab };
  }
  if (path === "/hosts") return { page: "hosts" };
  if (segments[0] === "hosts" && segments.length === 2 && /^[1-9]\d*$/.test(segments[1])) {
    const id = Number(segments[1]);
    if (Number.isSafeInteger(id)) return { page: "host", id };
  }
  if (path === "/availability-zones") return { page: "availability-zones" };
  if (path === "/ip") return { page: "ip" };
  if (path === "/media") return { page: "media" };
  if (segments[0] === "media" && segments[1] === "images" && segments.length === 3 && segments[2]) return { page: "image", id: segments[2] };
  if (path === "/tasks") return { page: "tasks" };
  if (path === "/notices") return { page: "maintenances" };
  if (segments[0] === "notices" && segments.length === 2 && segments[1]) return { page: "maintenance", id: segments[1] };
  if (segments[0] === "tasks" && segments.length === 2 && segments[1]) return { page: "task", id: segments[1] };
  if (path === "/users") return { page: "users" };
  if (segments[0] === "users" && segments.length === 2 && segments[1]) return { page: "user", id: segments[1] };
  if (path === "/plans") return { page: "plans" };
  if (segments[0] === "plans" && segments.length === 2 && segments[1]) return { page: "plan", id: segments[1] };
  if (path === "/backup-plans") return { page: "backup-plans" };
  if (segments[0] === "backup-plans" && segments.length === 2 && segments[1]) return { page: "backup-plan", id: segments[1] };
  if (path === "/usage") return { page: "usage" };
  if (area === "user" && segments[0] === "usage" && segments[1] === "cycles" && segments.length === 3 && segments[2]) return { page: "usage-cycle", id: segments[2] };
  if (path === "/notifications") return { page: "notifications" };
  if (path === "/queue") return { page: "queue" };
  if (path === "/groups") return { page: "groups" };
  if (segments[0] === "groups" && segments[2] === "members" && segments.length === 3 && segments[1]) return { page: "group-members", id: segments[1] };
  if (segments[0] === "groups" && segments[2] === "servers" && segments.length === 3 && segments[1]) return { page: "group-servers", id: segments[1] };
  if (segments[0] === "groups" && segments[2] === "servers" && segments.length === 4 && segments[1] && segments[3]) return { page: "group-server", id: segments[1], serverID: segments[3] };
  if (path === "/account") return { page: "account" };
  if (path === "/system/audit") return { page: "audit" };
  if (path === "/settings/mail") return { page: "mail-settings" };
  if (path === "/settings/platform") return { page: "platform-settings" };
  if (path === "/settings/system") return { page: "system-settings" };
  return { page: "not-found" };
}

export function areaPath(area: RouteArea, href: string) {
  if (!href.startsWith("/")) throw new Error("application paths must start with /");
  if (area === "user" || href === "/admin" || href.startsWith("/admin/")) return href;
  return href === "/" ? "/admin" : "/admin" + href;
}

export function adminPath(href: string) {
  return areaPath("admin", href);
}

export function groupMembersPath(id: string) {
  return "/groups/" + encodeURIComponent(id) + "/members";
}

export function serverPath(id: string, tab: ServerTab = "overview", area: RouteArea = "user") {
  const base = areaPath(area, "/servers/" + encodeURIComponent(id));
  return tab === "overview" ? base : base + "?tab=" + encodeURIComponent(tab);
}

function normalizePath(pathname: string) {
  if (pathname === "/") return pathname;
  return pathname.replace(/\/+$/, "") || "/";
}

function decodeSegments(path: string) {
  try {
    return path.split("/").filter(Boolean).map(decodeURIComponent);
  } catch {
    return null;
  }
}

export function navigate(href: string, replace = false) {
  if (replace) history.replaceState(null, "", href);
  else history.pushState(null, "", href);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

export function loginPath() {
  const { pathname, search, hash } = window.location;
  if (parseRoute(window.location).page === "login") return "/login";
  return "/login?" + new URLSearchParams({ next: pathname + search + hash });
}

export function loginDestination() {
  const next = new URLSearchParams(window.location.search).get("next");
  if (!next?.startsWith("/") || next.startsWith("//") || /[\\\u0000-\u001f\u007f]/.test(next)) return null;
  const url = new URL(next, window.location.origin);
  const page = parseRoute(url).page;
  if (url.origin !== window.location.origin || page === "login" || page === "not-found") return null;
  return url.pathname + url.search + url.hash;
}
