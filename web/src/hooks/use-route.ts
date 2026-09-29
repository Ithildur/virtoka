import { useEffect, useState } from "react";

import { impersonatedUserID, prepareTabLink } from "../lib/session";
import { navigate, parseRoute } from "../routes";

export function useRoute() {
  const [route, setRoute] = useState(() => parseRoute(window.location));

  useEffect(() => {
    const update = () => setRoute(parseRoute(window.location));
    const followLink = (event: MouseEvent) => {
      if (event.defaultPrevented || event.altKey) return;
      const target = event.target instanceof Element ? event.target.closest("a[href]") : null;
      if (!(target instanceof HTMLAnchorElement) || target.hasAttribute("download")) return;
      const url = new URL(target.href, window.location.href);
      if (url.origin !== window.location.origin) return;
      if (event.type === "contextmenu") return prepareTabLink(target);
      if (event.button > 1) return;
      if (event.button === 1 || event.metaKey || event.ctrlKey || event.shiftKey || target.target === "_blank") {
        if (!impersonatedUserID) return;
        event.preventDefault();
        // window.open copies this tab's sessionStorage before we detach the opener.
        const tab = window.open(url.href, "_blank");
        if (tab) tab.opener = null;
        return;
      }
      if (target.target) return;
      event.preventDefault();
      navigate(url.pathname + url.search + url.hash);
    };
    window.addEventListener("popstate", update);
    document.addEventListener("click", followLink);
    document.addEventListener("auxclick", followLink);
    document.addEventListener("contextmenu", followLink);
    return () => {
      window.removeEventListener("popstate", update);
      document.removeEventListener("click", followLink);
      document.removeEventListener("auxclick", followLink);
      document.removeEventListener("contextmenu", followLink);
    };
  }, []);

  return route;
}
