import { Button } from "@heroui/react/button";
import { FieldError } from "@heroui/react/field-error";
import { Input } from "@heroui/react/input";
import { Label } from "@heroui/react/label";
import { TextField } from "@heroui/react/textfield";
import { FileTrigger } from "react-aria-components";
import { RotateCcw, Upload } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import type { SystemSetting } from "../api/types";
import { useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { defaultIcon, useReloadAppearance } from "./appearance-provider";
import { PageCard, SectionHeader, StatePanel } from "./ui";

type SettingActions = {
  canEdit: boolean;
  onSaved: (setting: SystemSetting) => void;
  onReload: () => void;
};

type SettingProps = SettingActions & { setting: SystemSetting };

export function SiteBrandingSettings({ settings, ...actions }: SettingActions & { settings: SystemSetting[] }) {
  const name = settings.find(setting => setting.key === "site_name");
  const images = ["site_logo", "site_favicon"].flatMap(key => settings.filter(setting => setting.key === key));
  return <PageCard>
    <SectionHeader title="平台标识" />
    <div className="grid gap-5 p-4 sm:p-5">
      {name ? <SiteNameSetting setting={name} {...actions} /> : null}
      <div className="grid gap-5 md:grid-cols-2">
        {images.map(setting => <SiteImageSetting key={setting.key} setting={setting} {...actions} />)}
      </div>
    </div>
  </PageCard>;
}

function useBrandingSetting({ setting, canEdit, onSaved, onReload }: SettingProps) {
  const mutation = useMutation();
  const reloadAppearance = useReloadAppearance();
  const saved = useRef(setting);
  const saving = useRef(false);
  const [draft, setDraft] = useState(String(setting.value));
  useEffect(() => {
    if (saving.current || setting.revision <= saved.current.revision) return;
    const previous = String(saved.current.value);
    saved.current = setting;
    setDraft(current => current === previous ? String(setting.value) : current);
  }, [setting]);
  const save = async (next: string) => {
    if (!canEdit || saving.current || next === saved.current.value) return;
    saving.current = true;
    setDraft(next);
    try {
      const result = await mutation.run<{ setting: SystemSetting }>(`/api/v1/system/settings/${setting.key}`, {
        method: "PATCH", idempotencyKey: crypto.randomUUID(),
        body: { value: next, expected_revision: saved.current.revision },
      });
      if (!result) {
        onReload();
        return;
      }
      saved.current = result.setting;
      setDraft(String(result.setting.value));
      onSaved(result.setting);
      reloadAppearance();
    } finally {
      saving.current = false;
    }
  };
  return { draft, setDraft, save, mutation };
}

function SiteNameSetting(props: SettingProps) {
  const { t } = useI18n();
  const { draft, setDraft, save, mutation } = useBrandingSetting(props);
  const invalid = !draft.trim() || [...draft.trim()].length > 64 || /[\u0000-\u001f\u007f-\u009f]/u.test(draft);
  return <div className="grid max-w-lg gap-2">
    <TextField value={draft} onChange={setDraft} isRequired isInvalid={invalid}
      isDisabled={!props.canEdit || mutation.pending} onBlur={() => { if (!invalid) void save(draft.trim()); }}>
      <Label>{t("站点名称")}</Label>
      <Input maxLength={64} onKeyDown={event => { if (event.key === "Enter" && !event.nativeEvent.isComposing) event.currentTarget.blur(); }} />
      <FieldError>{t("请输入 1–64 个字符的站点名称")}</FieldError>
    </TextField>
    <StatePanel loading={false} error={mutation.error} onRetry={() => { if (!invalid) void save(draft.trim()); }} />
  </div>;
}

function SiteImageSetting(props: SettingProps) {
  const { t } = useI18n();
  const { draft, save, mutation } = useBrandingSetting(props);
  const [reading, setReading] = useState(false);
  const [fileError, setFileError] = useState<string | null>(null);
  const isLogo = props.setting.key === "site_logo";
  const label = t(isLogo ? "平台 Logo" : "浏览器图标");
  const limit = isLogo ? 1024 : 256;
  const disabled = !props.canEdit || mutation.pending || reading;
  const upload = async (files: FileList | null) => {
    const file = files?.[0];
    if (!file || disabled) return;
    setFileError(null);
    mutation.setError(null);
    if (!["image/png", "image/jpeg"].includes(file.type) || file.size > 256 * 1024) {
      setFileError(t("请选择不超过 256 KB 的 PNG 或 JPEG 图片"));
      return;
    }
    setReading(true);
    try {
      const bitmap = await createImageBitmap(file);
      const valid = bitmap.width <= limit && bitmap.height <= limit;
      bitmap.close();
      if (!valid) {
        setFileError(t("图片宽高不能超过 {size} px", { size: limit }));
        return;
      }
      const value = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result));
        reader.onerror = () => reject(reader.error);
        reader.readAsDataURL(file);
      });
      await save(value);
    } catch {
      setFileError(t("无法读取图片，请重新选择"));
    } finally {
      setReading(false);
    }
  };
  const source = String(props.setting.value);
  return <div className="grid content-start gap-2">
    <span className="text-sm font-medium">{label}</span>
    <div className="flex items-center gap-3">
      <div className="grid size-16 shrink-0 place-items-center rounded-lg border border-separator bg-default/40 p-2">
        <img src={source || defaultIcon} alt={label} className="max-h-full max-w-full object-contain" />
      </div>
      <div className="grid min-w-0 gap-2">
        <div className="flex flex-wrap gap-2">
          <FileTrigger acceptedFileTypes={["image/png", "image/jpeg"]} onSelect={files => { void upload(files); }}>
            <Button size="sm" variant="secondary" className="text-foreground" isDisabled={disabled} isPending={reading || (mutation.pending && draft !== "")} aria-label={t("上传{label}", { label })}><Upload className="size-4" />{t("上传图片")}</Button>
          </FileTrigger>
          {source ? <Button size="sm" variant="ghost" isDisabled={disabled} aria-label={t("重置{label}", { label })} onPress={() => { setFileError(null); void save(""); }}><RotateCcw className="size-4" />{t("恢复默认")}</Button> : null}
        </div>
        <span className="text-xs text-muted">PNG / JPEG · ≤ 256 KB · ≤ {limit} × {limit} px</span>
      </div>
    </div>
    {fileError ? <p role="alert" className="text-sm text-danger">{fileError}</p> : null}
    <StatePanel loading={false} error={mutation.error} onRetry={() => { void save(draft); }} />
  </div>;
}
