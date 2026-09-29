import type { QEMUMachineFamily } from "../api/types";

// Follow PVE's vendor grouping; ARM models form their own group.
const cpuVendors = [
  ["AMD", /^(athlon|phenom|opteron|epyc)/],
  ["Intel", /^(486|pentium|core|n270|conroe|penryn|nehalem|westmere|sandybridge|ivybridge|haswell|broadwell|skylake|cascadelake|icelake|cooperlake|sapphirerapids|graniterapids|sierraforest|clearwaterforest|snowridge|denverton|knightsmill)/],
  ["ARM", /^(cortex-|neoverse-|a64fx$)/],
  ["QEMU", /^(qemu|kvm|x86-64-|portable-|max$)/],
  ["Host", /^host$/],
] as const;

export function cpuModelGroups(types: readonly string[]) {
  const models = [...new Set(types)].map((value) => {
    const vendor = cpuVendors.find(([, pattern]) => pattern.test(value.toLowerCase()))?.[0] ?? "Other";
    return { value, vendor };
  }).sort((a, b) => a.value.localeCompare(b.value, "en", { numeric: true }));

  return [...cpuVendors.map(([vendor]) => vendor), "Other"]
    .map((vendor) => ({ vendor, models: models.filter((model) => model.vendor === vendor) }))
    .filter((group) => group.models.length > 0);
}

const classicX86Models = [
  "host",
  "max",
  "portable-v2-aes",
  "x86-64-v2",
  "x86-64-v3",
  "x86-64-v4",
  "kvm64",
  "qemu64",
  "Penryn",
  "Nehalem",
  "Westmere",
  "SandyBridge",
  "IvyBridge",
  "Haswell",
  "Haswell-noTSX",
  "Broadwell",
  "Broadwell-noTSX",
  "Skylake-Client",
  "Skylake-Server",
  "Cascadelake-Server",
  "Cascadelake-Server-noTSX",
  "Icelake-Client",
  "Icelake-Client-noTSX",
  "Icelake-Server",
  "Icelake-Server-noTSX",
  "Cooperlake",
  "SapphireRapids",
  "EPYC",
  "EPYC-Rome",
  "EPYC-Milan",
  "EPYC-Genoa",
] as const;

const classicARMModels = [
  "host",
  "max",
  "cortex-a35",
  "cortex-a53",
  "cortex-a55",
  "cortex-a57",
  "cortex-a710",
  "cortex-a72",
  "cortex-a76",
  "a64fx",
  "neoverse-n1",
  "neoverse-n2",
  "neoverse-v1",
] as const;

// Global defaults use a stable vocabulary; host editors use capabilities probed from that host.
export const classicCPUModels: Record<QEMUMachineFamily, readonly string[]> = {
  q35: classicX86Models,
  i440fx: classicX86Models,
  virt: classicARMModels,
};
