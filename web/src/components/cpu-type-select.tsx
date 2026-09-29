import { Autocomplete } from "@heroui/react/autocomplete";
import { Header } from "@heroui/react/header";
import { ListBox } from "@heroui/react/list-box";
import { useFilter } from "@heroui/react/rac";
import { SearchField } from "@heroui/react/search-field";
import { useMemo } from "react";

import { useI18n } from "../i18n";
import { cpuModelGroups } from "../lib/cpu-models";

export function CPUTypeSelect({
  types,
  value,
  isDisabled = false,
  isInvalid,
  onChange,
}: {
  types: readonly string[];
  value: string;
  isDisabled?: boolean;
  isInvalid?: boolean;
  onChange: (value: string) => void;
}) {
  const { t } = useI18n();
  const { contains } = useFilter({ sensitivity: "base" });
  const groups = useMemo(() => cpuModelGroups(types), [types]);

  return (
    <Autocomplete
      aria-label={t("CPU 模型")}
      fullWidth
      isDisabled={isDisabled}
      isInvalid={isInvalid}
      isRequired
      selectionMode="single"
      value={value || null}
      onChange={(key) => onChange(key == null ? "" : String(key))}
    >
      <Autocomplete.Trigger>
        <Autocomplete.Value />
        <Autocomplete.Indicator />
      </Autocomplete.Trigger>
      <Autocomplete.Popover placement="bottom start">
        <Autocomplete.Filter filter={contains}>
          <SearchField autoFocus aria-label={t("搜索 CPU 模型")}>
            <SearchField.Group>
              <SearchField.SearchIcon />
              <SearchField.Input placeholder={t("搜索 CPU 模型")} />
              <SearchField.ClearButton />
            </SearchField.Group>
          </SearchField>
          <ListBox renderEmptyState={() => <div className="px-3 py-6 text-center text-sm text-muted">{t("暂无匹配的 CPU 模型")}</div>}>
            {groups.map(({ vendor, models }) => (
              <ListBox.Section key={vendor}>
                <Header>{vendor === "Other" ? t("其他") : vendor}</Header>
                {models.map(({ value: cpuType }) => (
                  <ListBox.Item key={cpuType} id={cpuType} textValue={cpuType}>
                    <span className="min-w-0 truncate">{cpuType}</span>
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox.Section>
            ))}
          </ListBox>
        </Autocomplete.Filter>
      </Autocomplete.Popover>
    </Autocomplete>
  );
}
