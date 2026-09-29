import { useState, type FormEvent } from "react";

import type { Group } from "../api/types";
import { useMutation } from "../hooks/use-api";
import { ActionDialog } from "./action-dialog";
import { Field } from "./fields";

export function GroupCreateDialog({ open, onClose, onCreated }: {
  open: boolean;
  onClose: () => void;
  onCreated: () => void;
}) {
  const [name, setName] = useState("");
  const { error, pending, run, setError } = useMutation();
  const close = () => {
    setName("");
    setError(null);
    onClose();
  };
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const result = await run<{ group: Group }>("/api/v1/groups", { method: "POST", body: { name: name.trim() } });
    if (result) {
      close();
      onCreated();
    }
  };
  return (
    <ActionDialog open={open} title="创建用户组" error={error} pending={pending} confirmDisabled={!name.trim()} confirmLabel="创建用户组" onClose={close} onSubmit={create}>
      <Field label="名称" value={name} required onChange={setName} />
    </ActionDialog>
  );
}
