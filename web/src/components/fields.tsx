import { Description } from "@heroui/react/description";
import { FieldError } from "@heroui/react/field-error";
import { Input } from "@heroui/react/input";
import { Label } from "@heroui/react/label";
import { TextArea } from "@heroui/react/textarea";
import { TextField } from "@heroui/react/textfield";
import { useI18n } from "../i18n";
import { HelpTip } from "./ui";

export function Field({ label, value, onChange, type = "text", required = false, disabled = false, description, help, name, step, placeholder, autoComplete, error }: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  type?: string;
  required?: boolean;
  disabled?: boolean;
  description?: string;
  help?: string;
  name?: string;
  step?: number | "any";
  placeholder?: string;
  autoComplete?: string;
  error?: string;
}) {
  const { t } = useI18n();
  return (
    <TextField fullWidth isDisabled={disabled} isRequired={required} isInvalid={error ? true : undefined} name={name} type={type} value={value} onChange={onChange}>
      {help ? <div className="flex w-fit max-w-full items-center gap-1.5"><Label>{t(label)}</Label><HelpTip description={help} label={label} /></div> : <Label>{t(label)}</Label>}
      <Input autoComplete={autoComplete} placeholder={placeholder ? t(placeholder) : undefined} step={step} />{description ? <Description>{t(description)}</Description> : null}<FieldError>{error ? t(error) : undefined}</FieldError>
    </TextField>
  );
}

export function Area({ label, value, onChange, required = false, description }: { label: string; value: string; onChange: (value: string) => void; required?: boolean; description?: string }) {
  const { t } = useI18n();
  return (
    <TextField fullWidth isRequired={required} value={value} onChange={onChange}>
      <Label>{t(label)}</Label><TextArea rows={4} />{description ? <Description>{t(description)}</Description> : null}<FieldError />
    </TextField>
  );
}
