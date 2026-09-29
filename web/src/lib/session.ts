import { readStored, writeStored } from "./browser-storage";

const sessionChangeKey = "virtoka.session-change";
const targetKey = "virtoka.impersonated-user";
const tabPrefix = "#virtoka-tab=";
let source: BroadcastChannel | undefined;

export let impersonatedUserID = sessionStorage.getItem(targetKey);

// Native context menus do not copy sessionStorage. Ask the source tab for
// the target instead of accepting a user ID from an external link.
export function prepareTabLink(link: HTMLAnchorElement) {
  if (!impersonatedUserID || link.hash) return;
  if (!source) {
    source = new BroadcastChannel(tabPrefix + crypto.randomUUID());
    source.onmessage = (event) => {
      if (event.data === "request") source?.postMessage({ userID: impersonatedUserID });
    };
  }
  const href = link.getAttribute("href")!;
  link.hash = source.name;
  window.setTimeout(() => { if (link.hash === source?.name) link.href = href; }, 0);
}

export async function restoreTabSession() {
  if (!location.hash.startsWith(tabPrefix)) return true;
  const channel = new BroadcastChannel(location.hash);
  const userID = await new Promise<string | null>((resolve) => {
    const timeout = window.setTimeout(() => resolve(null), 3000);
    channel.onmessage = ({ data }) => {
      if (typeof data?.userID !== "string") return;
      window.clearTimeout(timeout);
      resolve(data.userID);
    };
    channel.postMessage("request");
  });
  channel.close();
  if (!userID || (impersonatedUserID && userID !== impersonatedUserID)) return false;
  sessionStorage.setItem(targetKey, userID);
  impersonatedUserID = userID;
  history.replaceState(history.state, "", location.pathname + location.search);
  return true;
}

export function openCustomerTab(userID: string) {
  const tab = window.open("about:blank", "_blank");
  if (!tab) return false;
  tab.opener = null;
  tab.sessionStorage.setItem(targetKey, userID);
  tab.location.replace("/overview#impersonate");
  return true;
}

export function leaveImpersonation() {
  source?.close();
  sessionStorage.removeItem(targetKey);
  window.close();
  if (!window.closed) window.location.replace("/admin/overview");
}

// Only changes to the shared login invalidate other tabs.
export function notifySessionChange() {
  writeStored(sessionChangeKey, String(Date.now()));
}

export function watchSessionChanges() {
  const initial = readStored(sessionChangeKey);
  const refresh = () => {
    if (impersonatedUserID) leaveImpersonation();
    else window.location.reload();
  };
  window.addEventListener("storage", (event) => {
    if (event.key === sessionChangeKey) refresh();
  });
  window.addEventListener("pageshow", (event) => {
    if (event.persisted && readStored(sessionChangeKey) !== initial) refresh();
  });
}
