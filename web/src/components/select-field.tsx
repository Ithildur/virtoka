import { ListBox } from "@heroui/react/list-box";
import { Label } from "@heroui/react/label";
import { Select } from "@heroui/react/select";
import type { ReactNode } from "react";
import { useI18n } from "../i18n";

type SelectFieldProps = {
  "aria-label"?: string;
  children: ReactNode;
  className?: string;
  fullWidth?: boolean;
  isDisabled?: boolean;
  isRequired?: boolean;
  label?: string;
  name?: string;
  placeholder?: string;
  triggerClassName?: string;
  value: string;
  variant?: "primary" | "secondary";
  onValueChange: (value: string) => void;
};

export function SelectField({
  children,
  className,
  fullWidth = true,
  isDisabled,
  isRequired,
  label,
  name,
  placeholder,
  triggerClassName,
  value,
  variant = "primary",
  onValueChange,
  ...props
}: SelectFieldProps) {
  const { t } = useI18n();
  const ariaLabel = props["aria-label"] ? t(props["aria-label"]) : undefined;
  return (
    <Select
      {...props}
      aria-label={ariaLabel}
      className={className}
      fullWidth={fullWidth}
      isDisabled={isDisabled}
      isRequired={isRequired}
      name={name}
      placeholder={placeholder ? t(placeholder) : undefined}
      selectionMode="single"
      value={value}
      variant={variant}
      onChange={(key) => onValueChange(key === null ? "" : String(key))}
    >
      {label ? <Label>{t(label)}</Label> : null}
      <Select.Trigger className={triggerClassName}>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover placement="bottom start">
        <ListBox>{children}</ListBox>
      </Select.Popover>
    </Select>
  );
}

export function SelectOption({
  children,
  isDisabled,
  textValue,
  value,
}: {
  children: ReactNode;
  isDisabled?: boolean;
  textValue?: string;
  value: string;
}) {
  return (
    <ListBox.Item
      key={value}
      id={value}
      isDisabled={isDisabled}
      textValue={textValue || plainText(children, value)}
    >
      <span className="min-w-0 truncate">{children}</span>
      <ListBox.ItemIndicator />
    </ListBox.Item>
  );
}

function plainText(children: ReactNode, fallback: string) {
  if (typeof children === "string" || typeof children === "number") {
    return String(children);
  }
  return fallback || "option";
}
