import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Download, KeyRound } from "lucide-react";
import { useState, type ReactNode } from "react";

import type { UserSSHKey } from "../api/types";
import type { QueryState } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { generateSSHKey } from "../lib/ssh-key";
import { validGuestTimeZone } from "../lib/timezone";
import { Field } from "./fields";
import { StatePanel } from "./ui";

export function ReinstallDiskFields({ formatAllDisks, onChange }: { formatAllDisks: boolean; onChange: (value: boolean) => void }) {
  const { t } = useI18n();
  return <div className="grid gap-2">
    <Checkbox isSelected={formatAllDisks} onChange={onChange}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("同时格式化所有数据盘")}</Checkbox.Content></Checkbox>
    <p className="text-sm text-danger">{t(formatAllDisks ? "系统盘和数据盘将被清空。" : "系统盘将被清空。")}</p>
  </div>;
}

export function GuestTimezoneField({ value, defaultTimezone, onChange }: {
  value: string;
  defaultTimezone?: string;
  onChange: (value: string) => void;
}) {
  return <Field label="客户机时区" value={value} placeholder={defaultTimezone || "各宿主机默认时区"} error={validGuestTimeZone(value) ? undefined : "请输入有效的 IANA 时区。"} onChange={onChange} />;
}

export function SSHKeyPicker({ query, selected, onChange, children }: {
  query: QueryState<{ items: UserSSHKey[] }>;
  selected: string[];
  onChange: (ids: string[]) => void;
  children?: ReactNode;
}) {
  const { t } = useI18n();
  const keys = query.data?.items ?? [];
  return <fieldset className="grid gap-2 rounded-lg border border-separator p-3">
    <legend className="px-1 text-sm font-medium">{t("SSH 公钥")}</legend>
    <StatePanel loading={query.loading && !query.data} error={query.error} onRetry={query.reload} />
    {keys.map((key) => <Checkbox key={key.id} isSelected={selected.includes(key.id)} onChange={(checked) => onChange(checked ? [...selected, key.id] : selected.filter((id) => id !== key.id))}>
      <Checkbox.Content className="flex min-w-0 items-center gap-2 text-sm">
        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span className="min-w-0 truncate" title={key.fingerprint}>{key.name}</span>
      </Checkbox.Content>
    </Checkbox>)}
    {query.data && keys.length === 0 ? <p className="text-sm text-muted">{t("没有可用的 SSH 公钥")}</p> : null}
    {children}
  </fieldset>;
}

export function ReinstallSSHKey({ serverName, pending, disabled, atCapacity, error, onRegister }: {
  serverName: string;
  pending: boolean;
  disabled: boolean;
  atCapacity: boolean;
  error: string | null;
  onRegister: (name: string, publicKey: string) => Promise<boolean>;
}) {
  const { t } = useI18n();
  const [key, setKey] = useState<(Awaited<ReturnType<typeof generateSSHKey>> & { name: string }) | null>(null);
  const [registered, setRegistered] = useState(false);
  const [generating, setGenerating] = useState(false);
  const [generationFailed, setGenerationFailed] = useState(false);
  const handlePress = async () => {
    if (key) {
      const url = URL.createObjectURL(new Blob([key.privateKey], { type: "application/x-pem-file" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = key.name + ".pem";
      document.body.append(link);
      link.click();
      link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 0);
      if (!registered) setRegistered(await onRegister(key.name, key.publicKey));
      return;
    }

    setGenerating(true);
    setGenerationFailed(false);
    try {
      const basename = serverName.replace(/[^A-Za-z0-9._-]+/g, "-").slice(0, 48) || "server";
      const name = `${basename}-ecdsa-${crypto.randomUUID().slice(0, 8)}`;
      setKey({ ...await generateSSHKey(), name });
    } catch {
      setGenerationFailed(true);
    } finally {
      setGenerating(false);
    }
  };

  return <>
    <div className="flex flex-wrap items-center gap-2">
      <Button type="button" size="sm" variant="secondary" isDisabled={disabled || (atCapacity && !key)} isPending={generating || pending} onPress={handlePress}>
        {key ? <Download aria-hidden="true" className="size-4" /> : <KeyRound aria-hidden="true" className="size-4" />}
        {t(registered ? "下载私钥" : key ? "下载私钥并使用" : "生成 ECC 密钥")}
      </Button>
      {atCapacity && !registered ? <span className="text-sm text-muted">{t("账户公钥已达上限（10 把）")}</span> : null}
    </div>
    <StatePanel loading={false} error={generationFailed ? t("无法生成 SSH 密钥") : error} />
  </>;
}
