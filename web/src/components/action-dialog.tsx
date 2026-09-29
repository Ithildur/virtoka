import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Modal } from "@heroui/react/modal";
import { AlertTriangle } from "lucide-react";
import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { useI18n } from "../i18n";

export function ActionDialog({
  open,
  title,
  description,
  error,
  pending,
  confirmLabel,
  confirmDisabled = false,
  destructive = false,
  dialogClassName = "sm:max-w-lg",
  compact = false,
  dismissOnly = false,
  children,
  onClose,
  onSubmit,
}: {
  open: boolean;
  title: string;
  description?: string;
  error?: string | null;
  pending: boolean;
  confirmLabel?: string;
  confirmDisabled?: boolean;
  destructive?: boolean;
  dialogClassName?: string;
  compact?: boolean;
  dismissOnly?: boolean;
  children?: ReactNode;
  onClose: () => void;
  onSubmit: (event: FormEvent<HTMLFormElement>) => void;
}) {
  const { t } = useI18n();
  const formID = useId();
  const footerButtonClass = compact ? "h-9 min-h-9!" : undefined;
  const [verified, setVerified] = useState(false);
  useEffect(() => {
    const complete = () => setVerified(true);
    const required = () => setVerified(false);
    window.addEventListener("virtoka:recent-authentication-complete", complete);
    window.addEventListener("virtoka:recent-authentication-required", required);
    return () => {
      window.removeEventListener("virtoka:recent-authentication-complete", complete);
      window.removeEventListener("virtoka:recent-authentication-required", required);
    };
  }, []);
  useEffect(() => setVerified(false), [error, open]);
  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(value) => { if (!value && !pending) onClose(); }}>
      <Modal.Container placement="auto">
        <Modal.Dialog className={dialogClassName}>
          <Modal.CloseTrigger aria-label={t("关闭")} isDisabled={pending} />
          <Modal.Header>
            <Modal.Heading>{t(title)}</Modal.Heading>
            {description ? <p className="mt-1 text-sm leading-5 text-muted">{t(description)}</p> : null}
          </Modal.Header>
          <Modal.Body>
            {error && !(verified && (error === "请重新验证身份" || error === "Verify your identity again")) ? <Alert className="mb-4" role="alert" status="danger"><Alert.Indicator><AlertTriangle aria-hidden="true" className="size-4" /></Alert.Indicator><Alert.Content><Alert.Description>{error}</Alert.Description></Alert.Content></Alert> : null}
            <form id={formID} className="grid gap-4" onSubmit={onSubmit}>{children}</form>
          </Modal.Body>
          <Modal.Footer>
            {dismissOnly ? <Button className={footerButtonClass} onPress={onClose}>{t("完成")}</Button> : <>
              <Button className={footerButtonClass} isDisabled={pending} variant="secondary" onPress={onClose}>{t("取消")}</Button>
              <Button className={footerButtonClass} form={formID} isDisabled={confirmDisabled || pending} isPending={pending} type="submit" variant={destructive ? "danger-soft" : "primary"}>{t(confirmLabel ?? "确认")}</Button>
            </>}
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
