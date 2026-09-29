import { useI18n } from "../i18n";
import { SelectField, SelectOption } from "./select-field";

type Pool = { id: string; name: string };
export type NICSelection = { networkID?: string; ipv4ID?: string; ipv6ID?: string; delegationID?: string };

export function NICAddressFields({ ipv4, ipv6, delegation, delegationRequired = false, value, onChange }: {
  ipv4: Pool[];
  ipv6: Pool[];
  delegation: Pool[];
  delegationRequired?: boolean;
  value: NICSelection;
  onChange: (value: NICSelection) => void;
}) {
  const { t } = useI18n();
  const options = (pools: Pool[]) => pools.map((pool) => <SelectOption key={pool.id} value={pool.id}>{pool.name}</SelectOption>);
  return <>
    {ipv4.length ? <SelectField label="IPv4 地址池" value={value.ipv4ID ?? ""} onValueChange={(ipv4ID) => onChange({ ...value, ipv4ID })}>
      <SelectOption value="">{t("不分配 IPv4")}</SelectOption>{options(ipv4)}
    </SelectField> : null}
    {ipv6.length ? <SelectField label="IPv6 地址池" value={value.ipv6ID ?? ""} onValueChange={(ipv6ID) => onChange({ ...value, ipv6ID, delegationID: undefined })}>
      <SelectOption value="">{t("不分配 IPv6")}</SelectOption>{options(ipv6)}
    </SelectField> : null}
    {value.ipv6ID && delegation.length ? <SelectField label="IPv6 委派池" isRequired={delegationRequired} placeholder="选择地址池" value={value.delegationID ?? ""} onValueChange={(delegationID) => onChange({ ...value, delegationID })}>
      {!delegationRequired ? <SelectOption value="">{t("不委派")}</SelectOption> : null}{options(delegation)}
    </SelectField> : null}
  </>;
}
