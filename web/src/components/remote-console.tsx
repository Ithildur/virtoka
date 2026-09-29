import { Input } from "@heroui/react/input";
import { Label } from "@heroui/react/label";
import { TextField } from "@heroui/react/textfield";
import { Eye, EyeOff } from "lucide-react";
import { useState } from "react";

import { useAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { IconButton, StatePanel } from "./ui";

type RemoteAccess = { enabled: boolean; url?: string; password?: string };

export function RemoteConsole({ serverID }: { serverID: string }) {
  const { t } = useI18n();
  const [passwordVisible, setPasswordVisible] = useState(false);
  const query = useAPI<RemoteAccess>("/api/v1/servers/" + encodeURIComponent(serverID) + "/remote-console");
  const access = query.data;
  const url = access?.url ? new URL(access.url, window.location.href) : null;
  if (url) url.protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  return (
    <section aria-label={t("远程 VNC")} className="grid min-w-0 content-start gap-3">
      <h3 className="text-sm font-medium">{t("远程 VNC")}</h3>
      <StatePanel loading={query.loading} error={query.error} onRetry={query.reload} />
      {access?.enabled && url ? <>
        <TextField isReadOnly value={url.toString()} className="min-w-0">
          <Label>{t("WebSocket 地址")}</Label><Input className="font-mono text-xs" onFocus={(event) => event.target.select()} />
        </TextField>
        <div className="flex min-w-0 items-end gap-2">
          <TextField isReadOnly type={passwordVisible ? "text" : "password"} value={access.password ?? ""} className="min-w-0 flex-1">
            <Label>{t("VNC 密码")}</Label><Input className="font-mono" autoComplete="off" onFocus={(event) => event.target.select()} />
          </TextField>
          <IconButton label={t(passwordVisible ? "隐藏 VNC 密码" : "显示 VNC 密码")} aria-pressed={passwordVisible} size="sm" variant="ghost" className="mb-1 shrink-0" onPress={() => setPasswordVisible((visible) => !visible)}>
            {passwordVisible ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
          </IconButton>
        </div>
      </> : null}
      {access && !access.enabled ? <p className="text-sm text-muted">{t("远程 VNC 已关闭")}</p> : null}
    </section>
  );
}
