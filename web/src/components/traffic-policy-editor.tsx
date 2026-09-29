import { Button } from "@heroui/react/button";
import { FieldError } from "@heroui/react/field-error";
import { Input } from "@heroui/react/input";
import { InputGroup } from "@heroui/react/input-group";
import { Radio } from "@heroui/react/radio";
import { RadioGroup } from "@heroui/react/radio-group";
import { Separator } from "@heroui/react/separator";
import { TextField } from "@heroui/react/textfield";
import { Plus, Trash2 } from "lucide-react";
import type { FormEvent, ReactNode } from "react";

import type { HostTrafficPolicyOverrides, TrafficPolicy } from "../api/types";
import { formatScaledInteger, scaleDecimal } from "../api/quantity";
import { useI18n } from "../i18n";
import { resolveTrafficPolicy } from "../lib/host-settings";
import { useVersionedDraft } from "../lib/versioned-draft";
import { HelpTip, PageCard, SectionHeader } from "./ui";

const help = {
  direction: "决定入站、出站或双向流量是否计入套餐额度。",
  warning: "按所设用量比例发送预警。",
  enforcement: "指定流量额度用尽后的处理方式。",
  rate: "限速生效后的双向最大速率，单位为 Mbps。",
} as const;
const followGlobalValue = "__follow_global__";

type TrafficPolicyInheritance = {
  global: TrafficPolicy;
  overrides: HostTrafficPolicyOverrides;
  onChange: (overrides: HostTrafficPolicyOverrides) => void;
};

export function useTrafficPolicyForm(sourceKey: string, value: TrafficPolicy | null, revision: number | null) {
  return useVersionedDraft(sourceKey, value, revision, samePolicy);
}

export function useHostTrafficPolicyForm(
  sourceKey: string,
  overrides: HostTrafficPolicyOverrides | null,
  revision: number | null,
  global: TrafficPolicy | null,
) {
  const form = useVersionedDraft(sourceKey, overrides, revision, sameOverrides);
  return { ...form, value: form.draft && global ? resolveTrafficPolicy(global, form.draft) : null };
}

export function TrafficPolicyForm({
  title,
  value,
  inheritance,
  canEdit,
  dirty,
  stale,
  pending,
  error,
  onChange,
  onReset,
  onClearError,
  onSubmit,
}: {
  title: string;
  value: TrafficPolicy;
  inheritance?: TrafficPolicyInheritance;
  canEdit: boolean;
  dirty: boolean;
  stale: boolean;
  pending: boolean;
  error: string | null;
  onChange: (value: TrafficPolicy) => void;
  onReset: () => void;
  onClearError: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}) {
  const { t } = useI18n();
  const disabled = !canEdit || pending || stale;
  const validationError = validateTrafficPolicy(value);
  const change = (next: TrafficPolicy) => {
    onClearError();
    onChange(next);
  };
  const changeOverrides = (next: HostTrafficPolicyOverrides) => {
    if (!inheritance) return;
    onClearError();
    inheritance.onChange(next);
  };
  const setOverride = <K extends keyof HostTrafficPolicyOverrides>(key: K, next: HostTrafficPolicyOverrides[K]) => {
    if (!inheritance) return;
    changeOverrides({ ...inheritance.overrides, [key]: next });
  };
  const set = <K extends keyof TrafficPolicy>(key: K, next: TrafficPolicy[K]) => change({ ...value, [key]: next });
  const setRate = (raw: string) => {
    const scaled = scaleDecimal(raw, 1_000n);
    if (scaled === null) return;
    const rateKbps = Number(scaled);
    if (!Number.isSafeInteger(rateKbps)) return;
    if (inheritance) setOverride("enforcement_rate_kbps", rateKbps);
    else set("enforcement_rate_kbps", rateKbps);
  };
  const setEnforcement = (enforcement: TrafficPolicy["enforcement"] | undefined) => {
    if (inheritance) {
      if (enforcement === undefined) {
        setOverride("enforcement", undefined);
        return;
      }
      const next = { ...inheritance.overrides, enforcement };
      if (enforcement === "rate_limit" &&
        next.enforcement_rate_kbps === undefined &&
        inheritance.global.enforcement_rate_kbps === 0) {
        next.enforcement_rate_kbps = 100;
      }
      changeOverrides(next);
      return;
    }
    if (enforcement === undefined) return;
    let rate = 0;
    if (enforcement === "rate_limit") rate = value.enforcement_rate_kbps > 0 ? value.enforcement_rate_kbps : 100;
    change({ ...value, enforcement, enforcement_rate_kbps: rate });
  };
  const setThreshold = (index: number, raw: string) => {
    const threshold = parseBasisPoints(raw);
    if (threshold === null) return;
    const thresholds = [...value.warning_thresholds_basis_points];
    thresholds[index] = threshold;
    if (inheritance) setOverride("warning_thresholds_basis_points", thresholds);
    else set("warning_thresholds_basis_points", thresholds);
  };
  const addThreshold = () => {
    const previous = value.warning_thresholds_basis_points.at(-1) ?? 0;
    const threshold = Math.min(previous + (previous < 8_000 ? 1_000 : 500), 10_000);
    if (threshold <= previous || value.warning_thresholds_basis_points.length >= 8) return;
    const thresholds = [...value.warning_thresholds_basis_points, threshold];
    if (inheritance) setOverride("warning_thresholds_basis_points", thresholds);
    else set("warning_thresholds_basis_points", thresholds);
  };
  const removeThreshold = (index: number) => {
    const thresholds = value.warning_thresholds_basis_points.filter((_, current) => current !== index);
    if (inheritance) setOverride("warning_thresholds_basis_points", thresholds);
    else set("warning_thresholds_basis_points", thresholds);
  };
  const submit = (event: FormEvent<HTMLFormElement>) => {
    if (validationError) {
      event.preventDefault();
      return;
    }
    onSubmit(event);
  };
  const reset = () => {
    onClearError();
    onReset();
  };

  return (
    <form className="min-w-0" onSubmit={submit}>
      <PageCard>
        <SectionHeader title={title} />
        {stale || error ? (
          <div className="grid gap-2 px-4 pb-2 sm:px-5 lg:px-6">
            {stale ? <p className="rounded-lg bg-warning-soft px-3 py-2 text-sm text-warning-soft-foreground" role="alert">{t("配置已在其他位置更新。放弃本地更改后可载入最新值。")}</p> : null}
            {error ? <p className="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger-soft-foreground" role="alert">{error}</p> : null}
          </div>
        ) : null}

        <PolicyBand title="流量统计">
          <PolicyChoice disabled={disabled} globalValue={inheritance?.global.direction} help={help.direction} label="额度计入方向" options={[["入站", "ingress"], ["出站", "egress"], ["双向", "both"]]} value={inheritance ? inheritance.overrides.direction : value.direction} onChange={(next) => inheritance ? setOverride("direction", next as TrafficPolicy["direction"] | undefined) : set("direction", next as TrafficPolicy["direction"])} />
          <PolicyRow help={help.warning} label="预警阈值（%）">
            <InheritedPolicyControl
              disabled={disabled}
              globalLabel={inheritance ? thresholdLabel(inheritance.global.warning_thresholds_basis_points) : undefined}
              inherited={inheritance ? inheritance.overrides.warning_thresholds_basis_points === undefined : false}
              onChange={inheritance ? (inherited) => setOverride("warning_thresholds_basis_points", inherited ? undefined : [...value.warning_thresholds_basis_points]) : undefined}
            >
              <div className="grid gap-2">
                {value.warning_thresholds_basis_points.map((threshold, index) => (
                  <div className="grid grid-cols-[minmax(0,12rem)_2.75rem] items-center gap-2" key={index}>
                    <TextField aria-label={t("预警阈值 {number}", { number: index + 1 })} fullWidth isDisabled={disabled} type="number" value={formatBasisPoints(threshold)} onChange={(raw) => setThreshold(index, raw)}><Input step={0.01} /><FieldError /></TextField>
                    <Button aria-label={t("删除预警阈值 {number}", { number: index + 1 })} isDisabled={disabled} isIconOnly size="sm" type="button" variant="ghost" onPress={() => removeThreshold(index)}><Trash2 aria-hidden="true" className="size-4" /></Button>
                  </div>
                ))}
                <Button className="w-fit" isDisabled={disabled || value.warning_thresholds_basis_points.length >= 8 || value.warning_thresholds_basis_points.at(-1) === 10_000} size="sm" type="button" variant="secondary" onPress={addThreshold}><Plus aria-hidden="true" className="size-4" />{t("添加阈值")}</Button>
              </div>
            </InheritedPolicyControl>
          </PolicyRow>
        </PolicyBand>

        <Separator variant="tertiary" />

        <PolicyBand title="超额处置">
          <PolicyChoice disabled={disabled} globalValue={inheritance?.global.enforcement} help={help.enforcement} label="超额策略" options={[["不处理", "none"], ["限速", "rate_limit"], ["断开网络", "disconnect"]]} value={inheritance ? inheritance.overrides.enforcement : value.enforcement} onChange={(next) => setEnforcement(next as TrafficPolicy["enforcement"] | undefined)} />
          {value.enforcement === "rate_limit" ? (
            <PolicyRow help={help.rate} label="限速值">
              <InheritedPolicyControl
                disabled={disabled}
                globalLabel={inheritance ? `${formatScaledInteger(inheritance.global.enforcement_rate_kbps, 1_000n)} Mbps` : undefined}
                inherited={inheritance ? inheritance.overrides.enforcement_rate_kbps === undefined : false}
                onChange={inheritance ? (inherited) => setOverride("enforcement_rate_kbps", inherited ? undefined : value.enforcement_rate_kbps) : undefined}
              >
                <PolicyInput accessibleLabel="限速值 Mbps" disabled={disabled} suffix="Mbps" type="number" step={0.001} value={formatScaledInteger(value.enforcement_rate_kbps, 1_000n)} onChange={setRate} />
              </InheritedPolicyControl>
            </PolicyRow>
          ) : null}
        </PolicyBand>

        {canEdit ? (
          <>
            <Separator variant="tertiary" />
            <div className="flex min-h-14 flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-5 lg:px-6">
              <p className="text-sm text-danger" role={validationError ? "alert" : undefined}>{validationError ? t(validationError) : null}</p>
              <div className="ml-auto flex flex-wrap items-center justify-end gap-2">
                {dirty || stale ? <Button isDisabled={pending} size="sm" variant="ghost" onPress={reset}>{t("放弃更改")}</Button> : null}
                <Button isDisabled={!dirty || stale || Boolean(validationError)} isPending={pending} size="sm" type="submit">{t("保存流量策略")}</Button>
              </div>
            </div>
          </>
        ) : null}
      </PageCard>
    </form>
  );
}

function PolicyBand({ title, children }: { title: string; children: ReactNode }) {
  const { t } = useI18n();
  return <section className="grid min-w-0 content-start gap-4 px-4 py-5 sm:px-5 lg:grid-cols-[11.5rem_minmax(0,1fr)] lg:gap-8 lg:px-6 lg:py-6"><h3 className="pt-0.5 text-sm font-semibold leading-5 text-foreground">{t(title)}</h3><div className="grid min-w-0 w-full max-w-5xl content-start gap-3">{children}</div></section>;
}

function PolicyInput({ accessibleLabel, suffix, value, type = "text", step, disabled, onChange }: { accessibleLabel: string; suffix?: string; value: string; type?: string; step?: number; disabled: boolean; onChange: (value: string) => void }) {
  const { t } = useI18n();
  return <TextField aria-label={t(accessibleLabel)} className="max-w-sm" fullWidth isDisabled={disabled} type={type} value={value} onChange={onChange}><InputGroup fullWidth><InputGroup.Input className="min-w-0 tabular-nums" type={type} step={step} />{suffix ? <InputGroup.Suffix aria-hidden="true" className="select-none font-medium text-muted">{suffix}</InputGroup.Suffix> : null}</InputGroup><FieldError /></TextField>;
}

function PolicyChoice({ label, help: description, value, globalValue, options, disabled, onChange }: { label: string; help: string; value: string | undefined; globalValue?: string; options: Array<[string, string]>; disabled: boolean; onChange: (value: string | undefined) => void }) {
  const { t } = useI18n();
  const selected = globalValue !== undefined && value === undefined ? followGlobalValue : value;
  const globalLabel = options.find(([, option]) => option === globalValue)?.[0] ?? globalValue;
  return <PolicyRow help={description} label={label}><RadioGroup aria-label={t(label)} className="flex flex-wrap gap-x-5 gap-y-1" isDisabled={disabled} orientation="horizontal" value={selected} onChange={(next) => onChange(next === followGlobalValue ? undefined : next)}>{globalValue !== undefined ? <Radio value={followGlobalValue}><Radio.Content className="min-h-11"><Radio.Control><Radio.Indicator /></Radio.Control>{t("跟随全局")}<span className="text-xs text-muted">{t(globalLabel ?? "")}</span></Radio.Content></Radio> : null}{options.map(([label, option]) => <Radio key={option} value={option}><Radio.Content className="min-h-11"><Radio.Control><Radio.Indicator /></Radio.Control>{t(label)}</Radio.Content></Radio>)}</RadioGroup></PolicyRow>;
}

function InheritedPolicyControl({ globalLabel, inherited, disabled, children, onChange }: { globalLabel?: string; inherited: boolean; disabled: boolean; children: ReactNode; onChange?: (inherited: boolean) => void }) {
  const { t } = useI18n();
  if (!onChange || globalLabel === undefined) return children;
  return <div className="grid gap-2"><RadioGroup aria-label={t("配置来源")} className="flex flex-wrap gap-x-5 gap-y-1" isDisabled={disabled} orientation="horizontal" value={inherited ? "global" : "host"} onChange={(next) => onChange(next === "global")}><Radio value="global"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("跟随全局")}<span className="text-xs text-muted">{globalLabel}</span></Radio.Content></Radio><Radio value="host"><Radio.Content className="min-h-9"><Radio.Control><Radio.Indicator /></Radio.Control>{t("自定义")}</Radio.Content></Radio></RadioGroup>{!inherited ? children : null}</div>;
}

function PolicyRow({ label, help: description, children }: { label: string; help: string; children: ReactNode }) {
  const { t } = useI18n();
  return <div className="grid min-w-0 items-center gap-x-3 gap-y-1.5 md:grid-cols-[12rem_minmax(0,1fr)]"><div className="flex w-fit max-w-full min-w-0 items-center gap-1.5"><span className="min-w-0 whitespace-nowrap text-sm leading-5 text-foreground">{t(label)}</span><HelpTip description={description} label={label} /></div><div className="min-w-0 md:col-start-2 md:row-start-1">{children}</div></div>;
}

function samePolicy(left: TrafficPolicy, right: TrafficPolicy) {
  return JSON.stringify(left) === JSON.stringify(right);
}

function sameOverrides(left: HostTrafficPolicyOverrides, right: HostTrafficPolicyOverrides) {
  return JSON.stringify(left) === JSON.stringify(right);
}

function thresholdLabel(thresholds: number[]) {
  return thresholds.map((threshold) => `${formatBasisPoints(threshold)}%`).join("、") || "无";
}

function validateTrafficPolicy(policy: TrafficPolicy) {
  const thresholds = policy.warning_thresholds_basis_points;
  if (thresholds.length > 8 || thresholds.some((threshold, index) => !Number.isInteger(threshold) || threshold <= 0 || threshold > 10_000 || index > 0 && threshold <= thresholds[index - 1])) {
    return "预警阈值必须唯一，并按从低到高排列";
  }
  if (policy.enforcement === "rate_limit" && (!Number.isInteger(policy.enforcement_rate_kbps) || policy.enforcement_rate_kbps < 1 || policy.enforcement_rate_kbps > 100_000_000)) {
    return "限速值必须为 0.001 至 100000 Mbps";
  }
  if (policy.enforcement !== "rate_limit" && policy.enforcement_rate_kbps !== 0) {
    return "仅限速策略可以设置限速值";
  }
  return null;
}

function formatBasisPoints(value: number) {
  return String(value / 100);
}

function parseBasisPoints(raw: string) {
  const scaled = scaleDecimal(raw, 100n);
  if (scaled === null) return null;
  const basisPoints = BigInt(scaled);
  return basisPoints > 0n && basisPoints <= 10_000n ? Number(basisPoints) : null;
}
