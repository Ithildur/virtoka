import { ColorSwatch } from "@heroui/react/color-swatch";
import { Label } from "@heroui/react/label";
import { NumberField } from "@heroui/react/number-field";
import { RadioButtonGroup } from "@heroui-pro/react";
import { SlidersHorizontal } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import type { SystemSetting } from "../api/types";
import { useMutation } from "../hooks/use-api";
import { useI18n } from "../i18n";
import { applyAccentRGB, defaultAccentRGB, isRGB, type RGB } from "../theme";
import { useReloadAppearance } from "./appearance-provider";
import { PageCard, SectionHeader, StatePanel } from "./ui";

const presets: { name: string; color: RGB }[] = [
  { name: "蓝色", color: defaultAccentRGB },
  { name: "靛蓝", color: [79, 70, 229] },
  { name: "紫色", color: [124, 58, 237] },
  { name: "青蓝", color: [14, 116, 144] },
  { name: "青绿", color: [15, 118, 110] },
  { name: "绿色", color: [21, 128, 61] },
  { name: "琥珀", color: [161, 98, 7] },
  { name: "橙色", color: [194, 65, 12] },
  { name: "玫红", color: [190, 24, 93] },
];

type ColorChoice = { color: RGB; choice: string };

export function AccentColorSetting({ color, revision, canEdit, onSaved, onReload }: {
  color: RGB;
  revision: number;
  canEdit: boolean;
  onSaved: (setting: SystemSetting) => void;
  onReload: () => void;
}) {
  const { t } = useI18n();
  const mutation = useMutation();
  const reloadAppearance = useReloadAppearance();
  const [choice, setChoice] = useState(() => colorChoice(color));
  const [customColor, setCustomColor] = useState<RGB>(color);
  const saved = useRef({ color, revision, choice: colorChoice(color) });
  const saving = useRef(false);
  const queued = useRef<ColorChoice | null>(null);
  const failed = useRef<ColorChoice | null>(null);

  useEffect(() => {
    if (saving.current || revision <= saved.current.revision) return;
    const nextChoice = colorChoice(color);
    saved.current = { color, revision, choice: nextChoice };
    setChoice(nextChoice);
    if (nextChoice === "custom") setCustomColor(color);
  }, [color, revision]);

  // Keep only the latest queued choice and save it against the preceding response's revision.
  const saveColor = async (next: RGB, nextChoice: string) => {
    if (!canEdit || !isRGB(next)) return;
    setChoice(nextChoice);
    queued.current = { color: next, choice: nextChoice };
    if (saving.current) return;
    saving.current = true;
    failed.current = null;
    mutation.setError(null);
    let changed = false;
    try {
      while (queued.current) {
        const request = queued.current;
        queued.current = null;
        if (sameRGB(request.color, saved.current.color)) {
          saved.current.choice = request.choice;
          continue;
        }
        const result = await mutation.run<{ setting: SystemSetting }>("/api/v1/system/settings/accent_rgb", {
          method: "PATCH",
          idempotencyKey: crypto.randomUUID(),
          body: { value: request.color, expected_revision: saved.current.revision },
        });
        if (!result || !isRGB(result.setting.value)) {
          if (result) mutation.setError(t("强调色配置无效"));
          failed.current = queued.current ?? request;
          queued.current = null;
          setChoice(saved.current.choice);
          break;
        }
        saved.current = { color: result.setting.value, revision: result.setting.revision, choice: request.choice };
        applyAccentRGB(result.setting.value);
        onSaved(result.setting);
        changed = true;
      }
    } finally {
      saving.current = false;
      if (changed) reloadAppearance();
      if (failed.current) onReload();
    }
  };

  return <PageCard>
    <SectionHeader title="强调色" />
    <div className="grid gap-4 p-4 sm:p-5">
      <RadioButtonGroup
        aria-label={t("强调色")}
        aria-busy={mutation.pending}
        name="accent-color"
        layout="grid"
        className="accent-choices"
        value={choice}
        isDisabled={!canEdit}
        onChange={next => {
          const preset = presets.find(preset => colorHex(preset.color) === next);
          void saveColor(preset?.color ?? customColor, next);
        }}
      >
        {presets.map((preset, index) => <RadioButtonGroup.Item
          key={preset.name}
          value={colorHex(preset.color)}
          aria-label={t(preset.name)}
          className="accent-choice"
        >
          {index === 0 ? <span className="accent-choice__default">{t("默认")}</span> : null}
          <RadioButtonGroup.ItemContent className="flex-row items-center gap-2">
            <ColorSwatch color={colorHex(preset.color)} shape="square" size="sm" aria-hidden="true" />
            <div className="min-w-0">
              <Label>{t(preset.name)}</Label>
              <span className="block font-mono text-xs text-muted">{colorHex(preset.color)}</span>
            </div>
          </RadioButtonGroup.ItemContent>
        </RadioButtonGroup.Item>)}
        <RadioButtonGroup.Item value="custom" aria-label={t("自定义")} className="accent-choice">
          <RadioButtonGroup.ItemContent className="flex-row items-center gap-2">
            <SlidersHorizontal className="size-6 shrink-0 p-0.5 text-muted" aria-hidden="true" />
            <div><Label>{t("自定义")}</Label><span className="block text-xs text-muted">RGB</span></div>
          </RadioButtonGroup.ItemContent>
        </RadioButtonGroup.Item>
      </RadioButtonGroup>
      <div className="grid max-w-3xl grid-cols-3 gap-3 sm:grid-cols-4">
        {(["R", "G", "B"] as const).map((channel, index) => <NumberField
          key={channel}
          name={channel}
          value={customColor[index]}
          minValue={0}
          maxValue={255}
          step={1}
          isInvalid={choice === "custom" && !Number.isInteger(customColor[index])}
          isDisabled={!canEdit || choice !== "custom"}
          onChange={value => {
            const next: RGB = [...customColor];
            next[index] = value;
            setCustomColor(next);
            if (choice === "custom") void saveColor(next, "custom");
          }}
        >
          <Label>{channel}</Label>
          <NumberField.Group><NumberField.Input className="min-w-0 w-full" /></NumberField.Group>
        </NumberField>)}
        <div className="col-span-3 grid content-start gap-1 sm:col-span-1">
          <span className="text-sm">{t("十六进制")}</span>
          <output aria-label={t("颜色值")} className="flex h-9 items-center font-mono text-sm">{isRGB(customColor) ? colorHex(customColor) : "-"}</output>
        </div>
      </div>
      <StatePanel loading={false} error={mutation.error} onRetry={() => {
        if (failed.current) void saveColor(failed.current.color, failed.current.choice);
      }} />
    </div>
  </PageCard>;
}

function colorHex(color: RGB) {
  return "#" + color.map(channel => channel.toString(16).padStart(2, "0")).join("").toUpperCase();
}

function sameRGB(left: RGB, right: RGB) {
  return left.every((channel, index) => channel === right[index]);
}

function colorChoice(color: RGB) {
  return presets.some(preset => sameRGB(preset.color, color)) ? colorHex(color) : "custom";
}
