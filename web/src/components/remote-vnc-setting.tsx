import { Switch } from "@heroui/react/switch";

import type { SystemSetting } from "../api/types";
import { useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { PageCard, StatePanel } from "./ui";

export function RemoteVNCSetting({ setting, canEdit, onSaved }: {
  setting: SystemSetting;
  canEdit: boolean;
  onSaved: (setting: SystemSetting) => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const save = async (enabled: boolean) => {
    const result = await mutation.run<{ setting: SystemSetting }>("/api/v1/system/settings/remote_vnc_enabled", {
      method: "PATCH",
      body: { value: enabled, expected_revision: setting.revision },
    });
    if (result) onSaved(result.setting);
  };
  return (
    <PageCard>
      <Switch className="w-full p-4" isSelected={setting.value === true} isDisabled={!canEdit || mutation.pending} onChange={(enabled) => void save(enabled)}>
        <Switch.Content className="flex w-full items-center justify-between gap-4 text-sm">
          {t("允许外部 VNC 连接")}
          <Switch.Control><Switch.Thumb /></Switch.Control>
        </Switch.Content>
      </Switch>
      <StatePanel loading={false} error={mutation.error} />
    </PageCard>
  );
}
