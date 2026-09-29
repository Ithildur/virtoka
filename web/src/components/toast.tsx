import { Toast, toast, type ToastContentValue } from "@heroui/react/toast";
import { CircleX, Info, TriangleAlert, X, type LucideIcon } from "lucide-react";

import { useI18n } from "../i18n";
import { IconButton } from "./ui";

type ToastTone = "info" | "warning" | "error";

const toneStyles: Record<ToastTone, {
  accent: string;
  background: string;
  border: string;
  icon: LucideIcon;
  iconColor: string;
}> = {
  info: {
    accent: "bg-success",
    background: "bg-success-soft",
    border: "border-success/40",
    icon: Info,
    iconColor: "text-success-soft-foreground",
  },
  warning: {
    accent: "bg-warning",
    background: "bg-warning-soft",
    border: "border-warning/40",
    icon: TriangleAlert,
    iconColor: "text-warning-soft-foreground",
  },
  error: {
    accent: "bg-danger",
    background: "bg-danger-soft",
    border: "border-danger/40",
    icon: CircleX,
    iconColor: "text-danger-soft-foreground",
  },
};

function toneFor(variant: ToastContentValue["variant"]): ToastTone {
  if (variant === "warning") return "warning";
  if (variant === "danger") return "error";
  return "info";
}

export function ToastHost() {
  const { t } = useI18n();

  return (
    <Toast.Provider
      className="!inset-x-0 !top-4 !z-[70] !flex !w-auto !min-w-0 !translate-x-0 flex-col items-center gap-2 px-4 sm:px-6"
      gap={8}
      isExpanded
      maxVisibleToasts={4}
      placement="top"
      scaleFactor={0}
      width="auto"
    >
      {({ toast: item }) => {
        const content = item.content as ToastContentValue;
        const style = toneStyles[toneFor(content.variant)];
        const Indicator = style.icon;
        return (
          <Toast
            className="top-banner-toast !static !inset-auto !block !h-auto !w-auto !overflow-visible !bg-transparent !p-0 !shadow-none data-[hidden=true]:!hidden"
            style={{ maxWidth: "92vw" }}
            toast={item}
          >
            <div className={`relative inline-flex overflow-hidden rounded-lg border shadow-overlay backdrop-blur-3xl ${style.background} ${style.border}`}>
              <div className={`absolute inset-y-0 start-0 w-1 ${style.accent}`} />
              <div className="flex items-center gap-3 py-2.5 pe-2 ps-3.5 text-sm">
                <Toast.Indicator className="!p-0">
                  <Indicator aria-hidden="true" className={`size-[18px] shrink-0 ${style.iconColor}`} />
                </Toast.Indicator>
                <Toast.Content className="!block !h-auto min-w-0 flex-1 wrap-anywhere">
                  <Toast.Title className="!font-medium !text-foreground">{content.title}</Toast.Title>
                </Toast.Content>
                {content.actionProps ? <Toast.ActionButton {...content.actionProps} className="!mt-0 shrink-0" size="sm" variant="ghost" /> : null}
                <IconButton
                  className="!size-7 !min-w-7 shrink-0 text-muted"
                  label={t("关闭提示")}
                  size="sm"
                  variant="ghost"
                  onPress={() => toast.close(item.key)}
                >
                  <X className="size-4" />
                </IconButton>
              </div>
            </div>
          </Toast>
        );
      }}
    </Toast.Provider>
  );
}
