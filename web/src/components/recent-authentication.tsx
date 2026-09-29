import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
import { useEffect, useState, type FormEvent } from "react";

import { accountAPI, ApiError, apiMessage } from "../api/client";
import { useI18n } from "../i18n";
import { Field } from "./fields";

export function RecentAuthentication() {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const [password, setPassword] = useState("");
  const [secondFactor, setSecondFactor] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    const show = () => { setError(null); setPassword(""); setSecondFactor(""); setOpen(true); };
    window.addEventListener("virtoka:recent-authentication-required", show);
    return () => window.removeEventListener("virtoka:recent-authentication-required", show);
  }, []);
  const close = () => { if (!pending) { setOpen(false); setPassword(""); setSecondFactor(""); setError(null); } };
  const verify = async (event: FormEvent) => {
    event.preventDefault();
    setPending(true);
    setError(null);
    try {
      await accountAPI<void>("/api/v1/auth/session/verify", { method: "POST", unauthorized: "reject", body: { password, second_factor: secondFactor } });
      window.dispatchEvent(new Event("virtoka:recent-authentication-complete"));
      setOpen(false);
      setPassword("");
      setSecondFactor("");
    } catch (cause) {
      setError(cause instanceof ApiError && cause.code === "unauthorized" ? t("密码或验证码不正确") : apiMessage(cause));
    } finally { setPending(false); }
  };
  return <Modal.Backdrop isOpen={open} onOpenChange={value => { if (!value) close(); }}>
    <Modal.Container placement="auto"><Modal.Dialog className="sm:max-w-lg">
      <Modal.CloseTrigger aria-label={t("关闭")} isDisabled={pending} />
      <Modal.Header><Modal.Heading>{t("验证身份")}</Modal.Heading><p className="mt-1 text-sm text-muted">{t("验证后请再次确认原操作。")}</p></Modal.Header>
      <form onSubmit={verify}>
        <Modal.Body><div className="grid gap-4">
          {error ? <p role="alert" className="text-sm text-danger">{error}</p> : null}
          <Field label="密码" type="password" autoComplete="current-password" value={password} onChange={setPassword} required />
          <Field label="动态代码或恢复代码" autoComplete="one-time-code" value={secondFactor} onChange={setSecondFactor} />
        </div></Modal.Body>
        <Modal.Footer><Button variant="secondary" isDisabled={pending} onPress={close}>{t("取消")}</Button><Button type="submit" isPending={pending}>{t("验证")}</Button></Modal.Footer>
      </form>
    </Modal.Dialog></Modal.Container>
  </Modal.Backdrop>;
}
