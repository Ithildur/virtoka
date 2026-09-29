import { Button } from "@heroui/react/button";
import { Switch } from "@heroui/react/switch";
import { useState, type FormEvent } from "react";

import type { OperationStatus, OperationSubmission, ServerNICDetail } from "../api/portal";
import type { RouteArea } from "../routes";
import type { FirewallPolicy, NICFirewallRule, NICFirewallRules, NICFirewallStatus } from "../api/types";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { buildNICFirewallRule, draftFromNICRule, emptyNICRule, nicRuleReady, nicRuleSummary, NICPolicyRuleEditor, type NICRuleDraft } from "./nic-policy-rule-editor";
import { SelectField, SelectOption } from "./select-field";
import { PageContinuation, StatePanel } from "./ui";

export function NICFirewallDialog({ serverID, tenant, nic, onClose, onApplied }: {
  serverID: string;
  tenant: boolean;
  nic: ServerNICDetail[RouteArea]["nic"];
  onClose: () => void;
  onApplied: (operation: OperationStatus) => void;
}) {
  const { t } = useI18n();
  const nicPath = `/api/v1/servers/${encodeURIComponent(serverID)}/network-interfaces/${encodeURIComponent(nic.id)}`;
  const path = tenant ? nicPath + "/tenant-firewall" : "/api/v1/firewall-policy-assignments/nic/" + encodeURIComponent(nic.id) + "/rules";
  const current = useAPI<NICFirewallRules>(path);
  const tenantRules = useAPI<NICFirewallRules>(tenant ? null : nicPath + "/tenant-firewall");
  const [showStatus, setShowStatus] = useState(false);
  const status = useAPI<NICFirewallStatus>(!tenant && showStatus ? nicPath + "/firewall-status" : null);
  const mutation = useMutation();
  const [draft, setDraft] = useState<NICFirewallRule[] | null>(null);
  const [enabled, setEnabled] = useState<boolean | null>(null);
  const [clearTenantSequence, setClearTenantSequence] = useState<number | null>(null);
  const [editing, setEditing] = useState<{ priority: number | null; rule: NICRuleDraft } | null>(null);
  const [showTemplates, setShowTemplates] = useState(false);
  const [templateID, setTemplateID] = useState("");
  const templates = usePageAPI<FirewallPolicy>(showTemplates ? "/api/v1/firewall-policies?limit=200" : null);
  const rules = draft ?? current.data?.rules ?? [];
  const maximumRules = tenant ? 100 : 512;
  const templateOptions = templates.data?.items.filter((policy) => policy.lifecycle === "active" && policy.latest_revision?.rules?.length) ?? [];
  const templateRules = templateOptions.find((policy) => policy.id === templateID)?.latest_revision?.rules ?? [];
  const lastPriority = rules.at(-1)?.priority ?? 0;
  const importFits = lastPriority + templateRules.length <= 4096 && rules.length + templateRules.length <= maximumRules;
  const priorityInUse = editing && rules.some((rule) => rule.priority !== editing.priority && rule.priority === Number(editing.rule.priority));
  const canSaveRule = editing && nicRuleReady(editing.rule, true) && !priorityInUse;

  const replaceRules = (next: NICFirewallRule[]) => {
    setDraft(next);
    mutation.setError(null);
  };
  const saveRule = () => {
    if (!canSaveRule || !editing) return;
    replaceRules([...rules.filter((rule) => rule.priority !== editing.priority), buildNICFirewallRule(editing.rule)]
      .toSorted((left, right) => left.priority - right.priority));
    setEditing(null);
  };
  const appendTemplate = () => {
    if (!templateRules.length || !importFits) return;
    replaceRules([...rules, ...templateRules.map((rule, index) => ({ ...rule, priority: lastPriority + index + 1 }))]);
    setShowTemplates(false);
    setTemplateID("");
  };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!current.data || editing || (draft === null && enabled === null && clearTenantSequence === null)) return;
    const clearTenant = clearTenantSequence !== null;
    const result = await mutation.run<OperationSubmission>(clearTenant ? nicPath + "/tenant-firewall" : path, {
      method: "PUT",
      body: clearTenant ? { expected_sequence: clearTenantSequence, rules: [] } : {
        expected_sequence: current.data.sequence, rules, ...(enabled === null ? {} : { enabled }),
      },
    });
    if (result) onApplied(result.operation);
  };

  return <ActionDialog open title={t("网卡 {index} 防火墙规则", { index: nic.device_index })}
    pending={mutation.pending} error={mutation.error}
    confirmDisabled={!current.data || (draft === null && enabled === null && clearTenantSequence === null) || editing !== null}
    confirmLabel={clearTenantSequence === null ? "应用变更" : "确认清空租户规则"}
    destructive={clearTenantSequence !== null}
    dialogClassName="sm:max-w-4xl" onClose={onClose} onSubmit={submit}>
    <StatePanel loading={current.loading} error={current.error} onRetry={current.reload} />
    {current.data ? <>
      {tenant ? <Switch isSelected={enabled ?? current.data.enabled ?? true} isDisabled={mutation.pending} onChange={setEnabled}>
        <Switch.Content className="flex items-center justify-between gap-3 text-sm font-medium">
          {t("启用我的防火墙规则")}
          <Switch.Control><Switch.Thumb /></Switch.Control>
        </Switch.Content>
      </Switch> : <h3 className="text-sm font-medium">{t("运营商规则")}</h3>}
      {!tenant && "firewall_enabled" in nic && !nic.firewall_enabled ? <p className="text-sm text-muted">{t("网卡防火墙启用后，规则才会生效。")}</p> : null}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" size="sm" variant="secondary" isDisabled={mutation.pending || editing !== null || clearTenantSequence !== null || rules.length >= maximumRules}
          onPress={() => setEditing({ priority: null, rule: emptyNICRule(Math.min(4096, lastPriority + 1)) })}>{t("添加规则")}</Button>
        {!tenant ? <Button type="button" size="sm" variant="secondary" isDisabled={mutation.pending || editing !== null || clearTenantSequence !== null}
          onPress={() => setShowTemplates(!showTemplates)}>{t("应用模板")}</Button> : null}
        <Button type="button" size="sm" variant="danger-soft" isDisabled={mutation.pending || editing !== null || clearTenantSequence !== null || rules.length === 0}
          onPress={() => replaceRules([])}>{t("清空规则")}</Button>
      </div>
      {showTemplates ? <div className="grid gap-2">
        <StatePanel loading={templates.loading} error={templates.error} onRetry={templates.reload}
          empty={!templates.loading && !templates.error && templateOptions.length === 0 && !templates.data?.next_cursor ? "暂无防火墙模板" : undefined} />
        {templateOptions.length ? <div className="flex flex-wrap items-end gap-2">
          <SelectField label="防火墙模板" value={templateID} onValueChange={setTemplateID} className="w-full sm:max-w-72">
            {templateOptions.map((policy) => <SelectOption key={policy.id} value={policy.id}>{policy.name}</SelectOption>)}
          </SelectField>
          <Button type="button" variant="secondary" isDisabled={mutation.pending || editing !== null || !templateRules.length || !importFits}
            onPress={appendTemplate}>{t("添加模板规则")}</Button>
        </div> : null}
        {!importFits ? <p role="alert" className="text-sm text-danger">{t("规则数量或优先级超出范围")}</p> : null}
        <PageContinuation hasMore={Boolean(templates.data?.next_cursor)} loading={templates.loadingMore} onLoad={templates.loadMore} />
      </div> : null}
      {editing ? <div className="grid gap-2">
        <NICPolicyRuleEditor rule={editing.rule} firewall onChange={(rule) => setEditing({ ...editing, rule })} />
        {priorityInUse ? <p role="alert" className="text-sm text-danger">{t("优先级不能重复")}</p> : null}
        <div className="flex gap-2">
          <Button type="button" size="sm" variant="secondary" onPress={() => setEditing(null)}>{t("取消编辑")}</Button>
          <Button type="button" size="sm" variant="secondary" isDisabled={!canSaveRule} onPress={saveRule}>{t("保存规则")}</Button>
        </div>
      </div> : null}
      {rules.length ? <ul className="divide-y divide-separator border-y border-separator">
        {rules.map((rule) => <li key={rule.priority} className="grid gap-1 py-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center sm:gap-3">
          <span className="min-w-0 wrap-break-word font-mono text-xs leading-5">{nicRuleSummary(rule)}</span>
          <div className="flex justify-end gap-1">
            <Button type="button" size="sm" variant="ghost" isDisabled={mutation.pending || editing !== null || clearTenantSequence !== null}
              onPress={() => setEditing({ priority: rule.priority, rule: draftFromNICRule(rule) })}>{t("编辑")}</Button>
            <Button type="button" size="sm" variant="danger-soft" isDisabled={mutation.pending || editing !== null || clearTenantSequence !== null}
              onPress={() => replaceRules(rules.filter((item) => item.priority !== rule.priority))}>{t("删除规则")}</Button>
          </div>
        </li>)}
      </ul> : <p className="text-sm text-muted">{t(tenant ? "暂无租户规则" : "此网卡暂无独立规则，沿用继承的策略。")}</p>}
    </> : null}
    {!tenant ? <section className="grid gap-2" aria-label={t("租户规则")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-medium">{t("租户规则")}</h3>
        {tenantRules.data && (tenantRules.data.rules.length > 0 || tenantRules.data.pending) ? clearTenantSequence === null
          ? <Button type="button" size="sm" variant="danger-soft" isDisabled={mutation.pending || draft !== null || editing !== null || showTemplates}
            onPress={() => { setClearTenantSequence(tenantRules.data?.sequence ?? null); mutation.setError(null); }}>{t("清空租户规则")}</Button>
          : <Button type="button" size="sm" variant="secondary" isDisabled={mutation.pending}
            onPress={() => { setClearTenantSequence(null); mutation.setError(null); }}>{t("取消清空")}</Button> : null}
      </div>
      <StatePanel loading={tenantRules.loading} error={tenantRules.error} onRetry={tenantRules.reload} />
      {tenantRules.data ? <>
        {tenantRules.data.pending ? <p className="text-sm text-muted">{t("租户规则等待节点确认")}</p> : null}
        {tenantRules.data.enabled === false && tenantRules.data.rules.length ? <p className="text-sm text-muted">{t("租户规则已停用")}</p> : null}
        {tenantRules.data.rules.length ? <ul className="divide-y divide-separator border-y border-separator">
          {tenantRules.data.rules.map((rule) => <li key={rule.priority} className="wrap-break-word py-2 font-mono text-xs leading-5">{nicRuleSummary(rule)}</li>)}
        </ul> : <p className="text-sm text-muted">{t("暂无租户规则")}</p>}
      </> : null}
    </section> : null}
    {!tenant ? <details className="rounded-lg border border-separator px-3 py-2 text-sm" onToggle={(event) => setShowStatus(event.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">{t("节点生效状态与命中数")}</summary>
      <div className="mt-2 grid gap-2">
        <StatePanel loading={status.loading} error={status.error} onRetry={status.reload} />
        {status.data ? <>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>{t(status.data.applied ? "节点确认代次 {generation}" : "内核未确认代次 {generation}", { generation: status.data.generation })}</span>
            <Button type="button" size="sm" variant="ghost" onPress={status.reload}>{t("刷新")}</Button>
          </div>
          {status.data.hits.length ? <ul className="divide-y divide-separator">
            {status.data.hits.map((hit) => <li key={JSON.stringify([hit.layer, hit.priority, hit.match])} className="flex flex-wrap justify-between gap-x-3 gap-y-1 py-1.5">
              <span className="min-w-0 break-words">{t(hit.layer ?? "强制拒绝")} · {t(hit.action === "allow" ? "允许" : "丢弃")} · {hit.priority ? `${hit.priority} · ` : ""}{nicRuleSummary(hit.match)}</span>
              <span className="shrink-0 tabular-nums text-muted">{t("{packets} 包 · {bytes} 字节", { packets: hit.packets, bytes: hit.bytes })}</span>
            </li>)}
          </ul> : null}
        </> : null}
      </div>
    </details> : null}
  </ActionDialog>;
}
