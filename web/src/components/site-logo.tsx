import { defaultIcon, useBranding } from "./appearance-provider";

export function SiteLogo() {
  const { logo_url } = useBranding();
  return <img src={logo_url || defaultIcon} alt="" className="size-8 shrink-0 object-contain" />;
}
