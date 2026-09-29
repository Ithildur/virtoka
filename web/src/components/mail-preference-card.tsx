import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { CheckboxGroup } from "@heroui/react/checkbox-group";
import { Label } from "@heroui/react/label";
import { useState, type FormEvent } from "react";

import type { MailPreference } from "../api/types";
import { useAPI, useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { ActionDialog } from "./action-dialog";
import { SelectField, SelectOption } from "./select-field";
import { Detail, DetailGrid, PageCard, SectionHeader, StatePanel } from "./ui";

export function MailPreferenceCard({ path, canWrite = true }: { path: string; canWrite?: boolean }) {
  const { t } = useI18n();
  const query = useAPI<MailPreference>(path, 30_000);
  const mutation = useMutation();
  const [open, setOpen] = useState(false);
  const [locale, setLocale] = useState<MailPreference["locale"]>("zh-CN");
  const [enabledKinds, setEnabledKinds] = useState<string[]>([]);

  const edit = () => {
    const preference = query.data;
    if (!preference) return;
    setLocale(preference.locale);
    setEnabledKinds(preference.optional_event_kinds.filter((kind) => !preference.disabled_event_kinds.includes(kind)));
    mutation.setError(null);
    setOpen(true);
  };
  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!query.data) return;
    const disabled = query.data.optional_event_kinds.filter((kind) => !enabledKinds.includes(kind));
    const result = await mutation.run<{ preference: MailPreference }>(path, {
      method: "PUT",
      body: { locale, disabled_event_kinds: disabled },
    });
    if (result) {
      query.replaceData(result.preference);
      setOpen(false);
    }
  };

  return <>
    <PageCard>
      <SectionHeader title="邮件通知" action={canWrite ? <Button isDisabled={!query.data} size="sm" variant="secondary" onPress={edit}>{t("设置")}</Button> : undefined} />
      <StatePanel loading={query.loading} error={query.error} onRetry={query.reload} />
      {query.data ? <DetailGrid><Detail label="语言">{query.data.locale === "zh-CN" ? "简体中文" : "English"}</Detail><Detail label="可选通知">{query.data.optional_event_kinds.length - query.data.disabled_event_kinds.length} / {query.data.optional_event_kinds.length}</Detail></DetailGrid> : null}
    </PageCard>
    <ActionDialog open={open} title="邮件通知" error={mutation.error} pending={mutation.pending} confirmLabel="保存设置" onClose={() => { setOpen(false); mutation.setError(null); }} onSubmit={save}>
      <div className="grid gap-2"><span className="text-sm font-medium">{t("邮件语言")}</span><SelectField aria-label="邮件语言" value={locale} onValueChange={(value) => setLocale(value as MailPreference["locale"])}><SelectOption value="zh-CN">{t("简体中文")}</SelectOption><SelectOption value="en-US">{t("English")}</SelectOption></SelectField></div>
      <CheckboxGroup className="grid gap-2" name="optional-mail-events" value={enabledKinds} onChange={setEnabledKinds}>
        <Label className="text-sm font-semibold">{t("可选通知")}</Label>
        {query.data?.optional_event_kinds.map((kind) => <Checkbox key={kind} value={kind}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(preferenceEventLabel(kind))}</Checkbox.Content></Checkbox>)}
      </CheckboxGroup>
    </ActionDialog>
  </>;
}

function preferenceEventLabel(kind: string) {
  return ({
    "operation.succeeded": "任务完成",
    "usage.finalized": "用量周期已结算",
  } as Record<string, string>)[kind] ?? kind;
}
