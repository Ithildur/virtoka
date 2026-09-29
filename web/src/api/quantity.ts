import type { Bytes, DecimalInteger } from "./types";
import { localeTag } from "../locale";

const integerPattern = /^-?\d+$/;
const unsignedDecimalPattern = /^\d+$/;

export const MiB = 1_048_576n;
export const GiB = 1_073_741_824n;
export const GB = 1_000_000_000n;

const byteUnits = [
  { label: "EiB", factor: 1_152_921_504_606_846_976n },
  { label: "PiB", factor: 1_125_899_906_842_624n },
  { label: "TiB", factor: 1_099_511_627_776n },
  { label: "GiB", factor: GiB },
  { label: "MiB", factor: MiB },
  { label: "KiB", factor: 1_024n },
  { label: "B", factor: 1n },
];

const trafficUnits = [
  { label: "TB", factor: 1_000_000_000_000n },
  { label: "GB", factor: GB },
  { label: "MB", factor: 1_000_000n },
  { label: "kB", factor: 1_000n },
  { label: "B", factor: 1n },
];

export function unsignedInteger(value: string): Bytes | null {
  const trimmed = value.trim();
  if (!unsignedDecimalPattern.test(trimmed)) return null;
  return BigInt(trimmed).toString() as Bytes;
}

export function scaleDecimal(value: string, factor: bigint): DecimalInteger | null {
  const trimmed = value.trim();
  const match = /^(\d+)(?:\.(\d+))?$/.exec(trimmed);
  if (!match) return null;
  const fraction = match[2] ?? "";
  const denominator = 10n ** BigInt(fraction.length);
  const magnitude = BigInt(match[1]) * denominator + BigInt(fraction || "0");
  const scaled = magnitude * factor;
  if (scaled % denominator !== 0n) return null;
  return (scaled / denominator).toString() as DecimalInteger;
}

export function formatScaledInteger(value: unknown, factor: bigint, maximumFractionDigits = 6) {
  const amount = integerValue(value);
  if (amount === null || factor <= 0n) return "";
  const negative = amount < 0n;
  const magnitude = negative ? -amount : amount;
  const whole = magnitude / factor;
  let remainder = magnitude % factor;
  let fraction = "";
  while (remainder !== 0n && fraction.length < maximumFractionDigits) {
    remainder *= 10n;
    fraction += (remainder / factor).toString();
    remainder %= factor;
  }
  fraction = fraction.replace(/0+$/, "");
  return (negative ? "-" : "") + whole.toString() + (fraction ? "." + fraction : "");
}

export function formatByteQuantity(value: unknown) {
  return formatQuantity(value, byteUnits);
}

export function formatTrafficBytes(value: unknown) {
  return formatQuantity(value, trafficUnits);
}

const decimals = new Map<string, Intl.NumberFormat>();

export function decimalFormatter(maximumFractionDigits: 1 | 2) {
  const locale = localeTag();
  const key = locale + maximumFractionDigits;
  let formatter = decimals.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, { maximumFractionDigits });
    decimals.set(key, formatter);
  }
  return formatter;
}

function formatHundredths(amount: bigint) {
  return decimalFormatter(2).format(Number(amount) / 100);
}

function formatQuantity(value: unknown, units: typeof byteUnits) {
  const amount = integerValue(value);
  if (amount === null || amount < 0n) return "-";
  const unit = units.find((candidate) => amount >= candidate.factor) ?? units[units.length - 1];
  const scaledHundredths = (amount * 100n + unit.factor / 2n) / unit.factor;
  return formatHundredths(scaledHundredths) + " " + unit.label;
}

export function formatBitsPerSecond(value: unknown) {
  const amount = integerValue(value);
  if (amount === null || amount < 0n) return "-";
  const scaledHundredths = (amount * 100n + 500_000n) / 1_000_000n;
  return formatHundredths(scaledHundredths) + " Mbps";
}

export function percentage(numerator: Bytes, denominator: Bytes) {
  const top = integerValue(numerator);
  const bottom = integerValue(denominator);
  if (top === null || bottom === null || bottom <= 0n) return 0;
  return Number((top * 1_000n + bottom / 2n) / bottom) / 10;
}

export function addIntegers(...values: unknown[]) {
  let total = 0n;
  for (const value of values) {
    const parsed = integerValue(value);
    if (parsed === null) return null;
    total += parsed;
  }
  return total.toString() as DecimalInteger;
}

function integerValue(value: unknown): bigint | null {
  if (typeof value === "bigint") return value;
  if (typeof value === "string" && integerPattern.test(value)) return BigInt(value);
  if (typeof value === "number" && Number.isSafeInteger(value)) return BigInt(value);
  return null;
}
