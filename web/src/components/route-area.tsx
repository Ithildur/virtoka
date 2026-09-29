import { createContext, useContext, useMemo, type ReactNode } from "react";

import { adminAPI, customerAPI } from "../api/client";
import { areaPath, type RouteArea } from "../routes";

const RouteAreaContext = createContext<RouteArea | null>(null);

export function RouteAreaProvider({ area, children }: { area: RouteArea; children: ReactNode }) {
  return <RouteAreaContext value={area}>{children}</RouteAreaContext>;
}

export function useRouteArea() {
  const area = useContext(RouteAreaContext);
  if (area === null) throw new Error("useRouteArea must be used inside RouteAreaProvider");
  return area;
}

// Public pages and the appearance provider have no management scope.
export function usePortalClient() {
  return useContext(RouteAreaContext) === "admin" ? adminAPI : customerAPI;
}

export function useAreaPath() {
  const area = useRouteArea();
  return useMemo(() => (href: string) => areaPath(area, href), [area]);
}
