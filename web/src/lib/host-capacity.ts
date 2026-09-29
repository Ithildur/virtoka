import { GiB, MiB, formatScaledInteger, scaleDecimal } from "../api/quantity";
import type { Bytes, HostCapacityLimits } from "../api/types";
import { useVersionedDraft } from "./versioned-draft";

const maximumDatabaseBytes = 0x7fff_ffff_ffff_ffffn;

export type HostCapacityFormValue = {
  vcpus: string;
  memoryMB: string;
  storageGB: string;
};

function hostCapacityForm(limits: HostCapacityLimits) {
  return {
    vcpus: String(limits.vcpus),
    memoryMB: floorMemoryMB(limits.memory_bytes),
    storageGB: formatScaledInteger(limits.storage_bytes, GiB),
  };
}

export function useHostCapacityForm(
  sourceKey: string,
  limits: HostCapacityLimits | null,
  revision: number | null,
) {
  const form = useVersionedDraft(sourceKey, limits ? hostCapacityForm(limits) : null, revision, sameForm);
  return {
    ...form,
    commit: (saved: HostCapacityLimits, savedRevision: number) => form.commit(hostCapacityForm(saved), savedRevision),
  };
}

export function parseHostCapacityLimits(vcpusRaw: string, memoryMBRaw: string,
  storageGBRaw: string): HostCapacityLimits | null {
  if (![vcpusRaw, memoryMBRaw, storageGBRaw].every((value) => /^\d+$/.test(value.trim()))) return null;
  const vcpus = Number(vcpusRaw);
  const memory = scaleDecimal(memoryMBRaw, MiB) as Bytes | null;
  const storage = scaleDecimal(storageGBRaw, GiB) as Bytes | null;
  if (vcpus > 0xffff_ffff || memory === null || storage === null ||
    BigInt(memory) > maximumDatabaseBytes || BigInt(storage) > maximumDatabaseBytes) return null;
  return { vcpus, memory_bytes: memory, storage_bytes: storage };
}

export function formatHostGB(value: Bytes) {
  const amount = formatScaledInteger(value, GiB, 2);
  return amount ? `${amount} GB` : "-";
}

export function formatHostMB(value: Bytes) {
  const amount = floorMemoryMB(value);
  return amount ? `${amount} MB` : "-";
}

function floorMemoryMB(value: Bytes) {
  return /^(0|[1-9]\d*)$/.test(value) ? (BigInt(value) / MiB).toString() : "";
}

function sameForm(left: HostCapacityFormValue, right: HostCapacityFormValue) {
  return left.vcpus === right.vcpus && left.memoryMB === right.memoryMB && left.storageGB === right.storageGB;
}
