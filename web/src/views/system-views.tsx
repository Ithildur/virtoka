import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { CheckboxGroup } from "@heroui/react/checkbox-group";
import { Chip } from "@heroui/react/chip";
import { Label } from "@heroui/react/label";
import { Table } from "@heroui/react/table";
import { Segment } from "@heroui-pro/react";
import { Eye, KeyRound, Pencil, Power, RotateCcw } from "lucide-react";
import { Fragment, useCallback, useDeferredValue, useEffect, useMemo, useState, type FormEvent } from "react";

import type { ServerSummary } from "../api/portal";
import type { AuditEvent, HostSummary, MailSettings, MailTemplate, NetworkSummary, PlatformStatus, Principal, QueueEvent, ReverseDNSProvider, SystemSetting, SystemSettings, WebhookEndpoint } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { AuditActor } from "../components/audit-actor";
import { AccentColorSetting } from "../components/accent-color-setting";
import { useReloadAppearance } from "../components/appearance-provider";
import { SiteBrandingSettings } from "../components/site-branding-settings";
import { EmergencyNetworkCard } from "../components/emergency-network-card";
import { Area, Field } from "../components/fields";
import { UserNoticeList } from "../components/maintenance-notices";
import { NetworkPolicyManagement } from "../components/network-policy-management";
import { useKSMPolicyForm } from "../components/ksm-policy";
import { SelectField, SelectOption } from "../components/select-field";
import { SystemUpdate } from "../components/system-update";
import { RemoteVNCSetting } from "../components/remote-vnc-setting";
import { TrafficPolicyForm, useTrafficPolicyForm } from "../components/traffic-policy-editor";
import { DataTable, Detail, DetailGrid, IconButton, PageCard, PageContinuation, PageToolbar, SectionHeader, StatePanel, Status, formatBytes, formatDate } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { VirtualMachineSettingsForm, useVirtualizationDefaultsForm } from "../components/virtualization-defaults-editor";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { listSearchParams, useI18n } from "../i18n";
import { classicCPUModels } from "../lib/cpu-models";
import { isTrafficPolicy, isVirtualizationDefaults } from "../lib/host-settings";
import { adminPath } from "../routes";
import { isRGB } from "../theme";
import { ReverseDNSManagement } from "./reverse-dns-management";

const platformSettingsTabs = ["virtualization", "network"] as const;
const systemSettingsTabs = ["appearance", "status", "updates", "retention"] as const;
const webhookEventKinds = [
  "meter.integrity_failed",
  "migration.artifact_cleanup_failed",
  "migration.artifact_cleanup_recovered",
  "operation.cancelled",
  "operation.failed",
  "operation.succeeded",
  "usage.finalized",
] as const;

export function NotificationsView() {
  return <UserNoticeList />;
}

export function QueueView() {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const events = usePageAPI<QueueEvent>("/api/v1/queue/events?limit=200&" + listSearchParams(search, t), 15_000);
  const items = events.data?.items ?? [];

  return (
    <PageCard>
      <PageToolbar search={search} searchLabel="搜索队列事件" onSearch={setSearch} onRefresh={events.reload} />
      <StatePanel
        loading={events.loading && !events.data}
        error={events.error}
        empty={!events.loading && items.length === 0 ? "暂无队列事件" : undefined}
        onRetry={events.reload}
      />
      {items.length ? (
        <DataTable label="队列事件" minWidth="min-w-[760px]">
          <Table.Header>
            <Table.Column isRowHeader>{t("事件类型")}</Table.Column>
            <Table.Column>{t("对象")}</Table.Column>
            <Table.Column>{t("状态")}</Table.Column>
            <Table.Column>{t("入队时间")}</Table.Column>
            <Table.Column>{t("投递时间")}</Table.Column>
          </Table.Header>
          <Table.Body>
            {items.map((item) => (
              <Table.Row id={item.id} key={item.id}>
                <Table.Cell>
                  <div className="min-w-0">
                    <p className="truncate font-medium">{t(item.kind)}</p>
                    <p className="truncate font-mono text-xs text-muted">{item.kind}</p>
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <div className="min-w-0">
                    <p className="truncate">{t(item.aggregate_kind)}</p>
                    <p className="truncate font-mono text-xs text-muted">{item.aggregate_id}</p>
                  </div>
                </Table.Cell>
                <Table.Cell><Status value={item.state} /></Table.Cell>
                <Table.Cell>{formatDate(item.created_at)}</Table.Cell>
                <Table.Cell>{item.delivered_at ? formatDate(item.delivered_at) : "-"}</Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </DataTable>
      ) : null}
      <PageContinuation hasMore={Boolean(events.data?.next_cursor)} loading={events.loadingMore} onLoad={events.loadMore} />
    </PageCard>
  );
}

export function MailSettingsView({ principal }: { principal: Principal }) {
  const { locale, t } = useI18n();
  const mail = useAPI<MailSettings>("/api/v1/notifications/email", 30_000);
  const mailTemplates = useAPI<{ items: MailTemplate[] }>("/api/v1/notifications/email/templates", 30_000);
  const webhooks = useAPI<WebhookEndpoint[]>("/api/v1/notifications/webhooks", 30_000);
  const mutation = useMutation();
  const [createOpen, setCreateOpen] = useState(false);
  const [mailOpen, setMailOpen] = useState(false);
  const [name, setName] = useState("");
  const [url, setURL] = useState("");
  const [selectedWebhookKinds, setSelectedWebhookKinds] = useState<string[]>(["operation.failed"]);
  const [secret, setSecret] = useState(() => generateSecret());
  const [mailDriver, setMailDriver] = useState<MailSettings["driver"]>("disabled");
  const [mailHost, setMailHost] = useState("");
  const [mailPort, setMailPort] = useState("587");
  const [mailFrom, setMailFrom] = useState("");
  const [mailFromName, setMailFromName] = useState("");
  const [mailUsername, setMailUsername] = useState("");
  const [mailPassword, setMailPassword] = useState("");
  const [mailTLS, setMailTLS] = useState<MailSettings["tls_mode"]>("starttls");
  const [mailOptionalKinds, setMailOptionalKinds] = useState<string[]>([]);
  const [templateLocale, setTemplateLocale] = useState<MailTemplate["locale"]>(() => locale === "en" ? "en-US" : "zh-CN");
  const [editingTemplate, setEditingTemplate] = useState<MailTemplate | null>(null);
  const [templateSubject, setTemplateSubject] = useState("");
  const [templateBody, setTemplateBody] = useState("");
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  const requiredMailKinds = useMemo(
    () => new Set((mailTemplates.data?.items ?? []).filter((item) => item.required).map((item) => item.event_kind)),
    [mailTemplates.data],
  );
  const optionalMailKinds = (mail.data?.supported_event_kinds ?? []).filter((kind) => !requiredMailKinds.has(kind));
  const localeTemplates = (mailTemplates.data?.items ?? []).filter((item) => item.locale === templateLocale);

  useEffect(() => {
    setTemplateLocale(locale === "en" ? "en-US" : "zh-CN");
  }, [locale]);

  const resetWebhookForm = () => {
    setName("");
    setURL("");
    setSelectedWebhookKinds(["operation.failed"]);
    setSecret(generateSecret());
  };
  const createWebhook = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ webhook: WebhookEndpoint }>("/api/v1/notifications/webhooks", {
      method: "POST",
      body: { name, url, event_kinds: selectedWebhookKinds, secret },
    });
    if (result) {
      setCreateOpen(false);
      resetWebhookForm();
      webhooks.reload();
    }
  };
  const setWebhookEnabled = async (webhook: WebhookEndpoint, enabled: boolean) => {
    const result = await mutation.run("/api/v1/notifications/webhooks/" + encodeURIComponent(webhook.id) + "/state", {
      method: "POST",
      body: { enabled },
    });
    if (result) webhooks.reload();
  };
  const openMail = () => {
    const settings = mail.data;
    setMailDriver(settings?.driver ?? "disabled");
    setMailHost(settings?.host ?? "");
    setMailPort(String(settings?.port || 587));
    setMailFrom(settings?.from_email ?? "");
    setMailFromName(settings?.from_name ?? "");
    setMailUsername(settings?.username ?? "");
    setMailPassword("");
    setMailTLS(settings?.tls_mode ?? "starttls");
    setMailOptionalKinds((settings?.event_kinds ?? []).filter((kind) => !requiredMailKinds.has(kind)));
    mutation.setError(null);
    setMailOpen(true);
  };
  const saveMail = async (event: FormEvent) => {
    event.preventDefault();
    const eventKinds = (mail.data?.supported_event_kinds ?? []).filter((kind) => requiredMailKinds.has(kind) || mailOptionalKinds.includes(kind));
    const result = await mutation.run<{ settings: MailSettings }>("/api/v1/notifications/email", {
      method: "PUT",
      body: {
        driver: mailDriver,
        host: mailHost,
        port: Number(mailPort),
        from_email: mailFrom,
        from_name: mailFromName,
        username: mailUsername,
        password: mailPassword,
        tls_mode: mailTLS,
        event_kinds: eventKinds,
      },
    });
    if (result) {
      setMailPassword("");
      setMailOpen(false);
      mail.reload();
    }
  };
  const openTemplate = (item: MailTemplate) => {
    setEditingTemplate(item);
    setTemplateSubject(item.subject);
    setTemplateBody(item.body);
    mutation.setError(null);
  };
  const saveTemplate = async (event: FormEvent) => {
    event.preventDefault();
    if (!editingTemplate) return;
    const result = await mutation.run<{ template: MailTemplate }>("/api/v1/notifications/email/templates/" + encodeURIComponent(editingTemplate.event_kind) + "/" + editingTemplate.locale, {
      method: "PUT",
      body: { subject: templateSubject, body: templateBody },
    });
    if (result) {
      setEditingTemplate(null);
      mailTemplates.reload();
    }
  };
  const resetTemplate = async (item: MailTemplate) => {
    const result = await mutation.run<{ template: MailTemplate }>("/api/v1/notifications/email/templates/" + encodeURIComponent(item.event_kind) + "/" + item.locale, {
      method: "DELETE",
    });
    if (result) mailTemplates.reload();
  };

  const mailAction = mail.data ? (
    <div aria-label={t("邮件发送状态")} className="flex items-center gap-2" role="group">
      {mail.data.driver === "disabled" ? (
        <Chip
          color="danger"
          key="disabled"
          size="sm"
          style={{ backgroundColor: "var(--danger-soft)", color: "var(--danger-soft-foreground)" }}
          variant="soft"
        >
          <Chip.Label>{t("停用")}</Chip.Label>
        </Chip>
      ) : (
        <Chip color="success" key={mail.data.driver} size="sm" variant="soft"><Chip.Label>{mailDriverLabel(mail.data.driver, t)}</Chip.Label></Chip>
      )}
      {canWrite ? <Button isDisabled={!mailTemplates.data} size="sm" variant="secondary" onPress={openMail}>{t("配置")}</Button> : null}
    </div>
  ) : undefined;

  return (
    <div className="grid min-w-0 gap-3">
      <PageCard>
        <SectionHeader title="邮件发送" action={mailAction} />
        <StatePanel loading={(mail.loading && !mail.data) || (mailTemplates.loading && !mailTemplates.data)} error={mail.error || mailTemplates.error} onRetry={() => { mail.reload(); mailTemplates.reload(); }} />
        {mail.data && mail.data.driver !== "disabled" ? (
          <DetailGrid>
            <Detail label="发送方式">{mailDriverLabel(mail.data.driver, t)}</Detail>
            <Detail label="发件人">{mail.data.from_name ? `${mail.data.from_name} · ${mail.data.from_email}` : mail.data.from_email || "-"}</Detail>
            {mail.data.driver === "smtp" ? <Detail label="邮件服务器">{mail.data.host ? `${mail.data.host}:${mail.data.port}` : "-"}</Detail> : null}
            {mail.data.driver === "smtp" ? <Detail label="加密方式">{t(mail.data.tls_mode)}</Detail> : null}
            {mail.data.driver === "smtp" ? <Detail label="认证账号">{mail.data.username || t("无")}</Detail> : null}
            <Detail label="更新时间">{formatDate(mail.data.updated_at)}</Detail>
          </DetailGrid>
        ) : null}
      </PageCard>

      <PageCard>
        <SectionHeader
          title="邮件模板"
          action={<div className="w-36"><SelectField aria-label="模板语言" triggerClassName="md:h-8 md:min-h-8 md:py-1" value={templateLocale} onValueChange={(value) => setTemplateLocale(value as MailTemplate["locale"])}><SelectOption value="zh-CN">{t("简体中文")}</SelectOption><SelectOption value="en-US">{t("English")}</SelectOption></SelectField></div>}
        />
        <StatePanel loading={mailTemplates.loading && !mailTemplates.data} error={mailTemplates.error} empty={!mailTemplates.loading && localeTemplates.length === 0 ? "暂无邮件模板" : undefined} onRetry={mailTemplates.reload} />
        {localeTemplates.length ? (
          <DataTable label="邮件模板" minWidth="min-w-[640px]">
            <Table.Header>
              <Table.Column isRowHeader>{t("模板")}</Table.Column>
              <Table.Column>{t("版本")}</Table.Column>
              <Table.Column>{t("状态")}</Table.Column>
              <Table.Column>{t("操作")}</Table.Column>
            </Table.Header>
            <Table.Body>{localeTemplates.map((item) => (
              <Table.Row key={item.event_kind}>
                <Table.Cell><div className="font-medium">{item.name}</div>{item.subject !== item.name ? <div className="text-xs text-muted">{item.subject}</div> : null}</Table.Cell>
                <Table.Cell>v{item.version}</Table.Cell>
                <Table.Cell><Status label={t(item.overridden ? "已覆盖" : "内置")} value={item.overridden ? "enabled" : "ready"} /></Table.Cell>
                <Table.Cell>{canWrite ? <div className="flex gap-1"><IconButton label={t("编辑模板")} size="sm" variant="ghost" onPress={() => openTemplate(item)}><Pencil className="size-4" /></IconButton>{item.overridden ? <IconButton label={t("恢复内置模板")} size="sm" variant="ghost" onPress={() => void resetTemplate(item)}><RotateCcw className="size-4" /></IconButton> : null}</div> : "-"}</Table.Cell>
              </Table.Row>
            ))}</Table.Body>
          </DataTable>
        ) : null}
      </PageCard>

      <PageCard>
        <SectionHeader title="Webhook" action={canWrite ? <Button size="sm" onPress={() => { mutation.setError(null); setCreateOpen(true); }}>{t("创建 Webhook")}</Button> : undefined} />
        <StatePanel loading={webhooks.loading && !webhooks.data} error={webhooks.error} empty={!webhooks.loading && (webhooks.data?.length ?? 0) === 0 ? "暂无 Webhook" : undefined} onRetry={webhooks.reload} />
        {webhooks.data?.length ? (
          <DataTable label="Webhook" minWidth="min-w-[760px]">
            <Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>URL</Table.Column><Table.Column>{t("事件")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header>
            <Table.Body>{webhooks.data.map((item) => (
              <Table.Row key={item.id}>
                <Table.Cell>{item.name}</Table.Cell>
                <Table.Cell><span className="break-all text-xs">{item.url}</span></Table.Cell>
                <Table.Cell><span className="text-xs">{item.event_kinds.map((kind) => t(webhookEventLabel(kind))).join(locale === "en" ? ", " : "、")}</span></Table.Cell>
                <Table.Cell><Status value={item.enabled ? "enabled" : "disabled"} /></Table.Cell>
                <Table.Cell>{canWrite ? <IconButton label={t(item.enabled ? "停用 Webhook" : "启用 Webhook")} size="sm" variant="ghost" onPress={() => void setWebhookEnabled(item, !item.enabled)}><Power className="size-4" /></IconButton> : "-"}</Table.Cell>
              </Table.Row>
            ))}</Table.Body>
          </DataTable>
        ) : null}
      </PageCard>

      <ActionDialog
        open={mailOpen}
        title="邮件发送"
        dialogClassName="sm:max-w-2xl"
        error={mutation.error}
        pending={mutation.pending}
        confirmDisabled={mailDriver !== "disabled" && (!mailFrom.trim() || !mailFromName.trim()) || mailDriver === "smtp" && (!mailHost.trim() || !mailPort)}
        confirmLabel={mailDriver === "disabled" ? "停用邮件" : "保存配置"}
        destructive={mailDriver === "disabled"}
        onClose={() => { setMailOpen(false); setMailPassword(""); mutation.setError(null); }}
        onSubmit={saveMail}
      >
        <div className="grid gap-2">
          <span className="text-sm font-medium">{t("发送方式")}</span>
          <Segment aria-label={t("发送方式")} className="w-full" selectedKey={mailDriver} onSelectionChange={(key) => setMailDriver(String(key) as MailSettings["driver"])}>
            <Segment.Item className="flex-1" id="disabled">{t("停用")}</Segment.Item>
            <Segment.Item className="flex-1" id="sendmail">Sendmail</Segment.Item>
            <Segment.Item className="flex-1" id="smtp">SMTP</Segment.Item>
          </Segment>
        </div>
        {mailDriver !== "disabled" ? (
          <>
            <fieldset className="grid gap-3">
              <legend className="mb-3 text-sm font-semibold">{t("发件人")}</legend>
              <div className="grid gap-3 sm:grid-cols-2">
                <Field label="发件名称" value={mailFromName} required onChange={setMailFromName} />
                <Field label="发件邮箱" value={mailFrom} type="email" required onChange={setMailFrom} />
              </div>
            </fieldset>
            {mailDriver === "smtp" ? (
              <fieldset className="grid gap-3">
                <legend className="mb-3 text-sm font-semibold">{t("SMTP 连接")}</legend>
                <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_7rem_minmax(9rem,.75fr)]">
                  <Field label="SMTP 主机" value={mailHost} required onChange={setMailHost} />
                  <Field label="端口" value={mailPort} type="number" required onChange={setMailPort} />
                  <div className="grid content-start gap-2"><span className="text-sm font-medium">{t("加密方式")}</span><SelectField aria-label="加密方式" value={mailTLS} onValueChange={(value) => setMailTLS(value as MailSettings["tls_mode"])}><SelectOption value="starttls">{t("STARTTLS")}</SelectOption><SelectOption value="tls">{t("TLS")}</SelectOption><SelectOption value="none">{t("无")}</SelectOption></SelectField></div>
                </div>
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="认证账号" value={mailUsername} onChange={setMailUsername} />
                  <Field label={mail.data?.has_password ? "新密码（留空保持不变）" : "密码"} value={mailPassword} type="password" onChange={setMailPassword} />
                </div>
              </fieldset>
            ) : null}
            {optionalMailKinds.length ? (
              <CheckboxGroup className="grid gap-2 sm:grid-cols-2" name="mail-events" value={mailOptionalKinds} onChange={setMailOptionalKinds}>
                <Label className="text-sm font-semibold sm:col-span-2">{t("可选通知")}</Label>
                {optionalMailKinds.map((kind) => <Checkbox key={kind} value={kind}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(mailEventLabel(kind))}</Checkbox.Content></Checkbox>)}
              </CheckboxGroup>
            ) : null}
          </>
        ) : null}
      </ActionDialog>

      <ActionDialog open={editingTemplate !== null} title={editingTemplate?.name ?? "邮件模板"} dialogClassName="sm:max-w-2xl" error={mutation.error} pending={mutation.pending} confirmDisabled={!templateSubject.trim() || !templateBody.trim()} confirmLabel="保存模板" onClose={() => { setEditingTemplate(null); mutation.setError(null); }} onSubmit={saveTemplate}><Field label="主题" value={templateSubject} required onChange={setTemplateSubject} /><Area label="正文" value={templateBody} required onChange={setTemplateBody} />{editingTemplate?.variables.length ? <div><p className="mb-2 text-xs font-medium text-muted">{t("可用变量")}</p><div className="flex flex-wrap gap-1.5">{editingTemplate.variables.map((variable) => <code className="rounded-md bg-surface-secondary px-2 py-1 text-xs" key={variable}>{`{{.${variable}}}`}</code>)}</div></div> : null}</ActionDialog>

      <ActionDialog
        open={createOpen}
        title="创建 Webhook"
        error={mutation.error}
        pending={mutation.pending}
        confirmDisabled={!name.trim() || !url.trim() || selectedWebhookKinds.length === 0}
        confirmLabel="创建 Webhook"
        onClose={() => { setCreateOpen(false); resetWebhookForm(); mutation.setError(null); }}
        onSubmit={createWebhook}
      >
        <Field label="名称" value={name} required onChange={setName} />
        <Field label="HTTPS URL" value={url} type="url" required onChange={setURL} />
        <CheckboxGroup className="grid gap-2 sm:grid-cols-2" isRequired name="webhook-events" value={selectedWebhookKinds} onChange={setSelectedWebhookKinds}>
          <Label className="text-sm font-semibold sm:col-span-2">{t("发送事件")}</Label>
          {webhookEventKinds.map((kind) => <Checkbox key={kind} value={kind}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(webhookEventLabel(kind))}</Checkbox.Content></Checkbox>)}
        </CheckboxGroup>
        <div><p className="mb-1 text-xs text-muted">{t("HMAC 密钥（仅显示一次）")}</p><div className="flex gap-2"><code className="min-w-0 flex-1 break-all rounded-lg bg-surface-secondary p-3 text-xs">{secret}</code><IconButton label={t("重新生成密钥")} size="sm" variant="secondary" onPress={() => setSecret(generateSecret())}><KeyRound className="size-4" /></IconButton></div></div>
      </ActionDialog>
    </div>
  );
}

function mailEventLabel(kind: string) {
  return ({
    "backup.health_changed": "备份健康变化",
    "group.invitation.created": "用户组邀请",
    "operation.failed": "任务失败",
    "operation.succeeded": "任务完成",
    "usage.finalized": "用量周期已结算",
  } as Record<string, string>)[kind] ?? kind;
}

function webhookEventLabel(kind: string) {
  return ({
    "meter.integrity_failed": "计量完整性异常",
    "migration.artifact_cleanup_failed": "迁移文件清理未确认",
    "migration.artifact_cleanup_recovered": "迁移文件清理完成",
    "operation.cancelled": "任务已取消",
    "operation.failed": "任务失败",
    "operation.succeeded": "任务完成",
    "usage.finalized": "用量周期已结算",
    "usage.incomplete": "用量数据不完整",
  } as Record<string, string>)[kind] ?? kind;
}

function mailDriverLabel(driver: MailSettings["driver"], t: ReturnType<typeof useI18n>["t"]) {
  if (driver === "disabled") return t("停用");
  return driver === "sendmail" ? "Sendmail" : "SMTP";
}

export function AuditView() {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const query = usePageAPI<AuditEvent>("/api/v1/system/audit?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 20_000);
  const [detailID, setDetailID] = useState("");
  const items = query.data?.items ?? [];
  return (
    <PageCard>
      <PageToolbar search={search} searchLabel="搜索审计" onSearch={setSearch} onRefresh={query.reload} />
      <StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无审计事件" : undefined} onRetry={query.reload} />
      {items.length ? (
        <DataTable label="审计事件" minWidth="min-w-[920px]">
          <Table.Header>
            <Table.Column isRowHeader>{t("动作")}</Table.Column>
            <Table.Column>{t("操作人")}</Table.Column>
            <Table.Column>{t("资源")}</Table.Column>
            <Table.Column>{t("结果")}</Table.Column>
            <Table.Column>{t("任务")}</Table.Column>
            <Table.Column>{t("时间")}</Table.Column>
            <Table.Column>{t("详情")}</Table.Column>
          </Table.Header>
          <Table.Body>{items.map((item) => {
            const expanded = detailID === item.id;
            const panelID = `audit-detail-${item.id}`;
            const hasChanges = [item.before, item.after].some(value =>
              value != null && (typeof value !== "object" || Object.keys(value).length > 0)
            );
            return (
              <Fragment key={item.id}>
                <Table.Row id={item.id} textValue={item.action}>
                  <Table.Cell>{t(item.action)}</Table.Cell>
                  <Table.Cell><AuditActor event={item} /></Table.Cell>
                  <Table.Cell>{t(item.resource.kind)}</Table.Cell>
                  <Table.Cell><Status value={item.result} /></Table.Cell>
                  <Table.Cell>{item.operation_id ? <a className="text-accent" href={adminPath("/tasks/" + encodeURIComponent(item.operation_id))}>{t("查看任务")}</a> : "-"}</Table.Cell>
                  <Table.Cell>{formatDate(item.created_at)}</Table.Cell>
                  <Table.Cell>
                    {hasChanges ? <Button aria-controls={panelID} aria-expanded={expanded} size="sm" variant="ghost" onPress={() => setDetailID(expanded ? "" : item.id)}>
                      <Eye className="size-4" />
                      {t(expanded ? "收起" : "查看变更")}
                    </Button> : "-"}
                  </Table.Cell>
                </Table.Row>
                {expanded ? (
                  <Table.Row id={`${item.id}:detail`} data-audit-detail-for={item.id}>
                    <Table.Cell className="bg-surface-secondary/40 align-top" colSpan={7} style={{ padding: 0 }}>
                      <div id={panelID} className="table-detail-panel sticky left-0 w-[100cqw]">
                        <SectionHeader title="变更详情" />
                        <div className="grid gap-3 px-4 pb-4 md:grid-cols-2">
                          {([
                            { label: "变更前", value: item.before },
                            { label: "变更后", value: item.after },
                          ] as const).map(({ label, value }) => (
                            <section className="min-w-0" key={label}>
                              <h3 className="mb-2 text-xs font-medium text-muted">{t(label)}</h3>
                              <pre className="max-h-[420px] overflow-auto whitespace-pre-wrap break-all rounded-lg border border-border bg-background p-3 text-xs leading-5">{JSON.stringify(value ?? null, null, 2)}</pre>
                            </section>
                          ))}
                        </div>
                      </div>
                    </Table.Cell>
                  </Table.Row>
                ) : null}
              </Fragment>
            );
          })}</Table.Body>
        </DataTable>
      ) : null}
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
    </PageCard>
  );
}

function useSystemSettings(enabled = true) {
  const query = useAPI<SystemSettings>(enabled ? "/api/v1/system/settings" : null, 30_000);
  const { updateData } = query;
  const commit = useCallback((...updated: SystemSetting[]) => {
    updateData(({ settings }) => ({
      settings: settings.map(setting => updated.find(next => next.key === setting.key && next.revision > setting.revision) ?? setting),
    }));
  }, [updateData]);
  return { ...query, commit };
}

export function PlatformSettingsView({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const [tab, selectTab] = useWorkspaceTab("virtoka.platform-settings.tab", platformSettingsTabs, "virtualization");
  const query = useSystemSettings();
  const hosts = usePageAPI<HostSummary>(tab === "network" ? "/api/v1/hosts?limit=200" : null, 30_000);
  const networks = usePageAPI<NetworkSummary>(tab === "network" ? "/api/v1/networks?limit=200" : null, 30_000);
  const servers = usePageAPI<ServerSummary["admin"]>(tab === "network" ? "/api/v1/servers?limit=200" : null, 30_000);
  const nativeServers = useMemo(() => (servers.data?.items ?? []).filter((item) =>
    item.provider_profile === "native_qemu" || item.provider_profile === "virtfusion"), [servers.data]);
  const reverseDNS = useAPI<{ items: ReverseDNSProvider[] }>(tab === "network" ? "/api/v1/reverse-dns-providers" : null, 30_000);
  const mutation = useMutation();
  const trafficMutation = useMutation();
  const virtualizationMutation = useMutation();
  const [emergencyOpen, setEmergencyOpen] = useState(false);
  const virtualizationSetting = query.data?.settings.find((setting) => setting.key === "virtualization_defaults");
  const trafficSetting = query.data?.settings.find((setting) => setting.key === "traffic_policy_defaults");
  const ksmSetting = query.data?.settings.find((setting) => setting.key === "ksm_enabled");
  const remoteVNCSetting = query.data?.settings.find((setting) => setting.key === "remote_vnc_enabled");
  const emergencySetting = query.data?.settings.find((setting) => setting.key === "emergency_dual_control");
  const virtualizationDefaults = virtualizationSetting && isVirtualizationDefaults(virtualizationSetting.value) ? virtualizationSetting.value : null;
  const trafficPolicy = trafficSetting && isTrafficPolicy(trafficSetting.value) ? trafficSetting.value : null;
  const ksmEnabled = typeof ksmSetting?.value === "boolean" ? ksmSetting.value : null;
  const virtualizationForm = useVirtualizationDefaultsForm(
    "global",
    virtualizationDefaults,
    virtualizationSetting?.revision ?? null,
  );
  const trafficForm = useTrafficPolicyForm("global", trafficPolicy, trafficSetting?.revision ?? null);
  const ksmForm = useKSMPolicyForm(
    "global",
    ksmEnabled === null ? null : ksmEnabled ? "enabled" : "disabled",
    ksmSetting?.revision ?? null,
  );
  const saveEmergencyPolicy = async (event: FormEvent) => {
    event.preventDefault();
    if (!emergencySetting) return;
    const result = await mutation.run<{ setting: SystemSetting }>("/api/v1/system/settings/emergency_dual_control", {
      method: "PATCH",
      body: { value: !Boolean(emergencySetting.value), expected_revision: emergencySetting.revision },
    });
    if (result) {
      setEmergencyOpen(false);
      query.commit(result.setting);
    }
  };
  const saveVirtualizationSettings = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!virtualizationSetting || !virtualizationForm.draft || virtualizationForm.expectedRevision === null || virtualizationForm.stale ||
      !ksmSetting || !ksmForm.draft || ksmForm.expectedRevision === null || ksmForm.stale) return;
    const result = await virtualizationMutation.run<{ virtualization?: SystemSetting; ksm?: SystemSetting }>("/api/v1/system/virtualization-settings", {
      method: "PATCH",
      body: {
        ...(virtualizationForm.dirty ? { virtualization: { value: virtualizationForm.draft, expected_revision: virtualizationForm.expectedRevision } } : {}),
        ...(ksmForm.dirty ? { ksm: { value: ksmForm.draft === "enabled", expected_revision: ksmForm.expectedRevision } } : {}),
      },
    });
    if (!result) return;
    if ((virtualizationForm.dirty && (!result.virtualization || !isVirtualizationDefaults(result.virtualization.value))) || (ksmForm.dirty && (!result.ksm || typeof result.ksm.value !== "boolean"))) {
      virtualizationMutation.setError(t("虚拟化默认值无效"));
      return;
    }
    if (result.virtualization && isVirtualizationDefaults(result.virtualization.value)) virtualizationForm.commit(result.virtualization.value, result.virtualization.revision);
    if (result.ksm && typeof result.ksm.value === "boolean") ksmForm.commit(result.ksm.value ? "enabled" : "disabled", result.ksm.revision);
    query.commit(...[result.virtualization, result.ksm].filter(setting => setting !== undefined));
  };
  const saveTrafficPolicy = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!trafficSetting || !trafficForm.draft || trafficForm.expectedRevision === null || trafficForm.stale) return;
    const result = await trafficMutation.run<{ setting: SystemSetting }>("/api/v1/system/settings/traffic_policy_defaults", {
      method: "PATCH",
      body: { value: trafficForm.draft, expected_revision: trafficForm.expectedRevision },
    });
    if (!result) return;
    if (!isTrafficPolicy(result.setting.value)) {
      trafficMutation.setError(t("流量策略无效"));
      return;
    }
    trafficForm.commit(result.setting.value, result.setting.revision);
    query.commit(result.setting);
  };
  const ksmSettings = ksmForm.draft && ksmEnabled !== null ? {
    value: ksmForm.draft,
    effectiveEnabled: ksmEnabled,
    onChange: ksmForm.setDraft,
  } : undefined;
  return (
    <div className="grid min-w-0 gap-3">
    <WorkspaceTabs
      ariaLabel={t("虚拟化配置")}
      items={[
        { id: "virtualization", label: t("虚拟化") },
        { id: "network", label: t("网络策略") },
      ]}
      selectedKey={tab}
      onSelectionChange={selectTab}
    >
      {tab === "virtualization" && remoteVNCSetting ? <RemoteVNCSetting setting={remoteVNCSetting} canEdit={principal.role === "administrator"} onSaved={query.commit} /> : null}
      {tab === "virtualization" ? <div className="grid min-w-0 gap-3"><StatePanel loading={query.loading} error={query.error || (!query.loading && virtualizationSetting && !virtualizationDefaults ? t("虚拟化默认值无效") : null) || (!query.loading && trafficSetting && !trafficPolicy ? t("流量策略无效") : null) || (!query.loading && ksmSetting && ksmEnabled === null ? t("KSM 默认设置无效") : null)} onRetry={query.reload} />{virtualizationForm.draft && ksmSettings ? <VirtualMachineSettingsForm ksmPolicy={ksmSettings} value={virtualizationForm.draft} canEdit={principal.role === "administrator"} dirty={virtualizationForm.dirty || ksmForm.dirty} stale={virtualizationForm.stale || ksmForm.stale} pending={virtualizationMutation.pending} error={virtualizationMutation.error} cpuTypes={classicCPUModels[virtualizationForm.draft.qemu.machine_family]} onChange={virtualizationForm.setDraft} onReset={() => { virtualizationForm.reset(); ksmForm.reset(); }} onClearError={() => virtualizationMutation.setError(null)} onSubmit={saveVirtualizationSettings} /> : null}{trafficForm.draft ? <TrafficPolicyForm title="流量统计与超额默认值" value={trafficForm.draft} canEdit={principal.role === "administrator"} dirty={trafficForm.dirty} stale={trafficForm.stale} pending={trafficMutation.pending} error={trafficMutation.error} onChange={trafficForm.setDraft} onReset={trafficForm.reset} onClearError={() => trafficMutation.setError(null)} onSubmit={saveTrafficPolicy} /> : null}</div> : null}
      {tab === "network" ? <div className="network-policy-settings grid min-w-0 gap-3">
        <StatePanel loading={query.loading && !query.data} error={query.error} onRetry={query.reload} />
        {emergencySetting ? <PageCard><SectionHeader title="紧急阻断策略" action={principal.role === "administrator" ? <Button size="sm" variant="secondary" onPress={() => setEmergencyOpen(true)}><Pencil className="size-4" />{t("编辑")}</Button> : undefined} /><DetailGrid><Detail label="全局阻断双人审批"><Status value={emergencySetting.value ? "enabled" : "disabled"} /></Detail><Detail label="修订">{emergencySetting.revision}</Detail></DetailGrid></PageCard> : null}
        <NetworkPolicyManagement principal={principal} networks={networks.data?.items ?? []} servers={nativeServers} serverQuery={servers} />
        <EmergencyNetworkCard principal={principal} hosts={hosts.data?.items ?? []} networks={networks.data?.items ?? []} servers={servers.data?.items ?? []} serverQuery={servers} />
        <ReverseDNSManagement principal={principal} providers={reverseDNS} />
        <PageContinuation hasMore={Boolean(hosts.data?.next_cursor)} loading={hosts.loadingMore} label="加载更多宿主机" onLoad={hosts.loadMore} />
        <PageContinuation hasMore={Boolean(networks.data?.next_cursor)} loading={networks.loadingMore} label="加载更多网络" onLoad={networks.loadMore} />
      </div> : null}
    </WorkspaceTabs>
    <ActionDialog open={emergencyOpen} title="全局紧急阻断双人审批" error={mutation.error} pending={mutation.pending} confirmLabel={emergencySetting?.value ? "关闭双人审批" : "启用双人审批"} destructive={Boolean(emergencySetting?.value)} onClose={() => { setEmergencyOpen(false); mutation.setError(null); }} onSubmit={saveEmergencyPolicy} />
    </div>
  );
}

export function SystemSettingsView({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const reloadAppearance = useReloadAppearance();
  const [tab, selectTab] = useWorkspaceTab("virtoka.system-settings.tab", systemSettingsTabs, "appearance");
  const query = useSystemSettings(tab === "appearance" || tab === "retention");
  const status = useAPI<PlatformStatus>(tab === "status" ? "/api/v1/system/status" : null, 30_000);
  const platform = status.data;
  const mutation = useMutation();
  const [editing, setEditing] = useState<SystemSetting | null>(null);
  const [value, setValue] = useState("");
  const [timezoneError, setTimezoneError] = useState("");
  const accent = query.data?.settings.find(setting => setting.key === "accent_rgb");
  const retentionSettings = query.data?.settings.filter((setting) =>
    !["site_name", "site_logo", "site_favicon", "panel_timezone"].includes(setting.key) && setting.key !== "accent_rgb" && setting.key !== "traffic_policy_defaults" && setting.key !== "virtualization_defaults" && setting.key !== "ksm_enabled" &&
    setting.key !== "emergency_dual_control" && setting.key !== "remote_vnc_enabled") ?? [];
  const canEdit = principal.role === "administrator" || principal.role === "operator";
  const open = (setting: SystemSetting) => {
    setEditing(setting);
    setValue(String(setting.value));
    setTimezoneError("");
    mutation.setError(null);
  };
  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!editing) return;
    if (editing.key === "panel_timezone") {
      try {
        if (!value.trim() || value.trim() === "Local") throw new Error();
        new Intl.DateTimeFormat("en", { timeZone: value.trim() });
      } catch {
        setTimezoneError("请输入有效的 IANA 时区，例如 Asia/Shanghai");
        return;
      }
    }
    const result = await mutation.run<{ setting: SystemSetting }>("/api/v1/system/settings/" + encodeURIComponent(editing.key), {
      method: "PATCH",
      body: { value: editing.key === "panel_timezone" ? value.trim() : Number(value), expected_revision: editing.revision },
    });
    if (result) {
      if (editing.key === "panel_timezone") reloadAppearance();
      setEditing(null);
      query.commit(result.setting);
    }
  };

  return (
    <div className="grid min-w-0 gap-3">
      <WorkspaceTabs
        ariaLabel={t("系统设置")}
        items={[{ id: "appearance", label: t("基础设置") }, { id: "status", label: t("运行状态") }, { id: "updates", label: t("软件更新") }, { id: "retention", label: t("数据留存") }]}
        selectedKey={tab}
        onSelectionChange={selectTab}
      >
        {tab === "status" ? <PageCard><StatePanel loading={status.loading && !platform} error={status.error} onRetry={status.reload} />{platform ? <DetailGrid>
          <Detail label="模式"><Status value={platform.mode} /></Detail>
          <Detail label="数据库">{platform.database.engine} {platform.database.version}</Detail>
          <Detail label="TimescaleDB">{platform.database.timescale_version}</Detail>
          <Detail label="数据量">{formatBytes(platform.database.size_bytes)}</Detail>
          <Detail label="架构版本">{platform.database.schema_version}</Detail>
          <Detail label="时序对象">{platform.database.hypertables} / {platform.database.continuous_aggregates}</Detail>
          <Detail label="维护任务">{t("{count} 项", { count: platform.database.policy_jobs })} · {t("{count} 项失败", { count: platform.database.failed_jobs })} · {t("{count} 项延迟", { count: platform.database.overdue_jobs })}</Detail>
          <Detail label="策略延迟">{formatOperationalLag(platform.database.policy_job_lag_seconds, t)}</Detail>
          <Detail label="留存延迟">{formatOperationalLag(platform.database.retention_lag_seconds, t)}</Detail>
          <Detail label="数据库连接">{platform.database.active_connections} / {platform.database.max_connections}</Detail>
          <Detail label="维护状态"><Status value={platform.database.state} /></Detail>
          <Detail label="更新时间">{formatDate(platform.updated_at)}</Detail>
        </DetailGrid> : null}</PageCard> : null}
        {tab === "updates" ? <SystemUpdate principal={principal} /> : null}
        {tab === "appearance" ? <>
          <StatePanel loading={query.loading && !query.data} error={query.error || (query.data && (!accent || !isRGB(accent.value)) ? t("强调色配置无效") : null)} onRetry={query.reload} />
          {query.data ? <SiteBrandingSettings settings={query.data.settings} canEdit={principal.role === "administrator"} onSaved={query.commit} onReload={query.reload} /> : null}
          {accent && isRGB(accent.value) ? <AccentColorSetting color={accent.value} revision={accent.revision} canEdit={principal.role === "administrator"} onSaved={query.commit} onReload={query.reload} /> : null}
          {query.data?.settings.filter(setting => setting.key === "panel_timezone").map(setting => <PageCard key={setting.key}><SectionHeader title="时区" action={principal.role === "administrator" ? <Button size="sm" variant="secondary" onPress={() => open(setting)}><Pencil className="size-4" />{t("编辑")}</Button> : undefined} /><DetailGrid><Detail label="Panel 时区">{String(setting.value)}</Detail></DetailGrid></PageCard>)}
        </> : null}
        {tab === "retention" ? <PageCard><StatePanel loading={query.loading && !query.data} error={query.error} empty={!query.loading && retentionSettings.length === 0 ? "暂无留存策略" : undefined} onRetry={query.reload} />{retentionSettings.length ? <DataTable label="留存策略" minWidth="min-w-[640px]"><Table.Header><Table.Column isRowHeader>{t("设置")}</Table.Column><Table.Column>{t("值")}</Table.Column><Table.Column>{t("更新人")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{retentionSettings.map((setting) => <Table.Row key={setting.key}><Table.Cell><div className="font-medium">{t(settingLabel(setting.key))}</div></Table.Cell><Table.Cell>{String(setting.value)}</Table.Cell><Table.Cell>{setting.updated_by ? t("账户") : t("系统")}</Table.Cell><Table.Cell>{canEdit ? <IconButton label={t("修改设置")} size="sm" variant="ghost" onPress={() => open(setting)}><Pencil className="size-4" /></IconButton> : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}</PageCard> : null}
      </WorkspaceTabs>
      <ActionDialog open={editing !== null} title={editing ? settingLabel(editing.key) : "修改设置"} error={mutation.error} pending={mutation.pending} confirmLabel="保存设置" onClose={() => { setEditing(null); mutation.setError(null); }} onSubmit={save}><Field label={editing?.key === "panel_timezone" ? "IANA 时区" : "数值"} value={value} type={editing?.key === "panel_timezone" ? "text" : "number"} error={editing?.key === "panel_timezone" ? timezoneError : undefined} required onChange={next => { setValue(next); setTimezoneError(""); }} /></ActionDialog>
    </div>
  );
}

function formatOperationalLag(seconds: number, t: (key: string, values?: Record<string, string | number>) => string) {
  if (seconds < 60) return t("{count} 秒", { count: seconds });
  if (seconds < 3600) return t("{count} 分钟", { count: Math.ceil(seconds / 60) });
  return t("{count} 小时", { count: Math.ceil(seconds / 3600) });
}

function generateSecret() { const bytes = crypto.getRandomValues(new Uint8Array(32)); let value = ""; for (const byte of bytes) value += String.fromCharCode(byte); return btoa(value).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", ""); }
function settingLabel(key: string) { return ({ panel_timezone: "Panel 时区", usage_cycle_retention_days: "用量周期保留天数", emergency_dual_control: "全局紧急阻断双人审批", notification_retention_days: "通知保留天数", operation_retention_days: "任务及步骤日志保留天数", usage_raw_retention_days: "原始用量保留天数" } as Record<string, string>)[key] ?? key; }
