import { Trash2 } from "lucide-react";

import type { NICDenyRule, NICFirewallRule, NICPolicyDirection, NICPolicyFamily, NICPolicyProtocol } from "../api/types";
import { useI18n } from "../i18n";
import { Field } from "./fields";
import { SelectField, SelectOption } from "./select-field";
import { IconButton } from "./ui";

export interface NICRuleDraft {
	direction: NICPolicyDirection;
	family: NICPolicyFamily;
	protocol: NICPolicyProtocol;
	action: "allow" | "deny";
	priority: string;
	sourcePrefix: string;
	destinationPrefix: string;
	sourcePortFrom: string;
	sourcePortTo: string;
	destinationPortFrom: string;
	destinationPortTo: string;
}

export function emptyNICRule(priority = 100): NICRuleDraft {
	return {
		direction: "ingress", family: "ipv4", protocol: "any", action: "deny", priority: String(priority),
		sourcePrefix: "", destinationPrefix: "", sourcePortFrom: "", sourcePortTo: "",
		destinationPortFrom: "", destinationPortTo: "",
	};
}

export function draftFromNICRule(rule: NICFirewallRule): NICRuleDraft {
	return {
		direction: rule.direction, family: rule.family, protocol: rule.protocol,
		action: rule.action, priority: String(rule.priority),
		sourcePrefix: rule.source_prefix ?? "", destinationPrefix: rule.destination_prefix ?? "",
		sourcePortFrom: portText(rule.source_port_from), sourcePortTo: portText(rule.source_port_to),
		destinationPortFrom: portText(rule.destination_port_from), destinationPortTo: portText(rule.destination_port_to),
	};
}

export function buildNICDenyRule(rule: NICRuleDraft): NICDenyRule {
	return { ...buildMatch(rule) };
}

export function buildNICFirewallRule(rule: NICRuleDraft): NICFirewallRule {
	return { ...buildMatch(rule), action: rule.action, priority: Number(rule.priority) };
}

export function nicRuleReady(rule: NICRuleDraft, firewall: boolean) {
	return portRangeReady(rule.sourcePortFrom, rule.sourcePortTo) &&
		portRangeReady(rule.destinationPortFrom, rule.destinationPortTo) &&
		(!firewall || integerInRange(rule.priority, 1, 4096));
}

export function nicRuleSummary(rule: NICDenyRule | NICFirewallRule) {
	const parts = [rule.direction, rule.family.toUpperCase(), rule.protocol.toUpperCase()];
	if ("action" in rule) parts.push(`${rule.action} @${rule.priority}`);
	if (rule.source_prefix) parts.push(`src ${rule.source_prefix}`);
	if (rule.destination_prefix) parts.push(`dst ${rule.destination_prefix}`);
	if (rule.source_port_from) parts.push(`src-port ${portRange(rule.source_port_from, rule.source_port_to)}`);
	if (rule.destination_port_from) parts.push(`dst-port ${portRange(rule.destination_port_from, rule.destination_port_to)}`);
	return parts.join(" · ");
}

export function NICPolicyRuleEditor({ rule, firewall, removeDisabled, onChange, onRemove }: {
	rule: NICRuleDraft;
	firewall: boolean;
	removeDisabled?: boolean;
	onChange: (rule: NICRuleDraft) => void;
	onRemove?: () => void;
}) {
	const { t } = useI18n();
	const set = <K extends keyof NICRuleDraft>(key: K, value: NICRuleDraft[K]) => onChange({ ...rule, [key]: value });
	const setFamily = (family: string) => {
		const next = family as NICPolicyFamily;
		set("family", next);
		if (rule.protocol === "icmp" || rule.protocol === "icmpv6") {
			onChange({ ...rule, family: next, protocol: next === "ipv4" ? "icmp" : "icmpv6" });
		}
	};
	const setProtocol = (protocol: string) => onChange({
		...rule, protocol: protocol as NICPolicyProtocol,
		...(protocol === "tcp" || protocol === "udp" ? {} : {
			sourcePortFrom: "", sourcePortTo: "", destinationPortFrom: "", destinationPortTo: "",
		}),
	});
	const portsDisabled = rule.protocol !== "tcp" && rule.protocol !== "udp";
	return <div className="grid gap-3 rounded-xl border border-border p-3">
		<div className={`grid gap-3 sm:grid-cols-2 ${firewall ? "lg:grid-cols-5" : "lg:grid-cols-3"}`}>
			<SelectField aria-label="方向" value={rule.direction} onValueChange={(value) => set("direction", value as NICPolicyDirection)}><SelectOption value="ingress">{t("入站")}</SelectOption><SelectOption value="egress">{t("出站")}</SelectOption></SelectField>
			<SelectField aria-label="地址族" value={rule.family} onValueChange={setFamily}><SelectOption value="ipv4">{t("IPv4")}</SelectOption><SelectOption value="ipv6">{t("IPv6")}</SelectOption></SelectField>
			<SelectField aria-label="协议" value={rule.protocol} onValueChange={setProtocol}><SelectOption value="any">{t("任意")}</SelectOption><SelectOption value="tcp">{t("TCP")}</SelectOption><SelectOption value="udp">{t("UDP")}</SelectOption>{rule.family === "ipv4" ? <SelectOption value="icmp">{t("ICMP")}</SelectOption> : <SelectOption value="icmpv6">{t("ICMPv6")}</SelectOption>}</SelectField>
			{firewall ? <SelectField aria-label="动作" value={rule.action} onValueChange={(value) => set("action", value as NICRuleDraft["action"])}><SelectOption value="allow">{t("允许")}</SelectOption><SelectOption value="deny">{t("拒绝")}</SelectOption></SelectField> : null}
			{firewall ? <Field label="优先级" value={rule.priority} type="number" required onChange={(value) => set("priority", value)} /> : null}
		</div>
		<div className="grid gap-3 sm:grid-cols-2"><Field label="源 CIDR" value={rule.sourcePrefix} onChange={(value) => set("sourcePrefix", value)} /><Field label="目标 CIDR" value={rule.destinationPrefix} onChange={(value) => set("destinationPrefix", value)} /></div>
		<div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-[repeat(4,minmax(0,1fr))_auto]">
			<Field label="源端口起始" type="number" disabled={portsDisabled} value={rule.sourcePortFrom} onChange={(value) => set("sourcePortFrom", value)} />
			<Field label="源端口结束" type="number" disabled={portsDisabled} value={rule.sourcePortTo} onChange={(value) => set("sourcePortTo", value)} />
			<Field label="目标端口起始" type="number" disabled={portsDisabled} value={rule.destinationPortFrom} onChange={(value) => set("destinationPortFrom", value)} />
			<Field label="目标端口结束" type="number" disabled={portsDisabled} value={rule.destinationPortTo} onChange={(value) => set("destinationPortTo", value)} />
			{onRemove ? <div className="flex items-end"><IconButton label={t("删除规则")} isDisabled={removeDisabled} size="sm" variant="ghost" onPress={onRemove}><Trash2 className="size-4 text-danger" /></IconButton></div> : null}
		</div>
	</div>;
}

function buildMatch(rule: NICRuleDraft): NICDenyRule {
	return {
		direction: rule.direction, family: rule.family, protocol: rule.protocol,
		...(rule.sourcePrefix ? { source_prefix: rule.sourcePrefix } : {}),
		...(rule.destinationPrefix ? { destination_prefix: rule.destinationPrefix } : {}),
		...(rule.sourcePortFrom && rule.sourcePortTo ? { source_port_from: Number(rule.sourcePortFrom), source_port_to: Number(rule.sourcePortTo) } : {}),
		...(rule.destinationPortFrom && rule.destinationPortTo ? { destination_port_from: Number(rule.destinationPortFrom), destination_port_to: Number(rule.destinationPortTo) } : {}),
	};
}

function portText(value?: number) { return value ? String(value) : ""; }

function portRange(from: number, to?: number) { return !to || from === to ? String(from) : `${from}-${to}`; }

function portRangeReady(from: string, to: string) {
	return !from && !to || integerInRange(from, 1, 65535) && integerInRange(to, 1, 65535) && Number(from) <= Number(to);
}

function integerInRange(value: string, minimum: number, maximum: number) {
	const number = Number(value);
	return Number.isInteger(number) && number >= minimum && number <= maximum;
}
