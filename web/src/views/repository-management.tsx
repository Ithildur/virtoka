import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Pencil, Plus } from "lucide-react";
import { useMemo, useState, type FormEvent } from "react";

import { GiB, MiB, formatScaledInteger, scaleDecimal } from "../api/quantity";
import type {
  BackupRepository,
  BackupRepositorySpec,
  Bytes,
  HostSummary,
  ObjectEndpoint,
  ObjectEndpointSpec,
  ObjectTransferPolicy,
  Principal,
  StorageLocation,
  StoragePool,
  StorageRef,
} from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Area, Field } from "../components/fields";
import { SelectField, SelectOption } from "../components/select-field";
import { DataTable, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatBytes } from "../components/ui";
import { useMutation, usePageAPI } from "../hooks/use-api";
import { useI18n } from "../i18n";

type EndpointDriver = ObjectEndpointSpec["driver"];
type RepositoryDriver = BackupRepositorySpec["driver"];

export function RepositoryManagement({ principal, hosts, pools, locations }: { principal: Principal; hosts: HostSummary[]; pools: StoragePool[]; locations: StorageLocation[] }) {
  const { t } = useI18n();
  const endpoints = usePageAPI<ObjectEndpoint>("/api/v1/object-endpoints?limit=200", 30_000);
  const repositories = usePageAPI<BackupRepository>("/api/v1/backup-repositories?limit=200", 30_000);
  const [endpointOpen, setEndpointOpen] = useState(false);
  const [endpointTarget, setEndpointTarget] = useState<ObjectEndpoint | null>(null);
  const [repositoryOpen, setRepositoryOpen] = useState(false);
  const [repositoryTarget, setRepositoryTarget] = useState<BackupRepository | null>(null);
  const canWrite = principal.role === "administrator";
  const openEndpoint = (target: ObjectEndpoint | null) => { setEndpointTarget(target); setEndpointOpen(true); };
  const openRepository = (target: BackupRepository | null) => { setRepositoryTarget(target); setRepositoryOpen(true); };

  return <>
    <PageCard>
      <SectionHeader title="备份空间" action={canWrite ? <Button size="sm" variant="secondary" onPress={() => openRepository(null)}><Plus className="size-4" />{t("创建空间")}</Button> : undefined} />
      <StatePanel loading={repositories.loading} error={repositories.error} empty={!repositories.loading && !repositories.data?.items.length ? "暂无备份空间" : undefined} onRetry={repositories.reload} />
      {repositories.data?.items.length ? <DataTable label="备份空间清单" minWidth="min-w-[1060px]"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("目标")}</Table.Column><Table.Column>{t("版本")}</Table.Column><Table.Column>{t("加密")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{repositories.data.items.map((item) => <Table.Row key={item.id}><Table.Cell><div className="font-medium">{item.name}</div></Table.Cell><Table.Cell>{t(repositoryDriverLabel(item.latest_revision.spec.driver))}</Table.Cell><Table.Cell>{repositoryTargetLabel(item, hosts, pools, locations)}</Table.Cell><Table.Cell>r{item.latest_revision.number}</Table.Cell><Table.Cell><Status value={item.latest_revision.spec.encryption_required ? "encrypted" : "provider_managed"} /></Table.Cell><Table.Cell><Status value={item.lifecycle} /></Table.Cell><Table.Cell>{canWrite ? <Button size="sm" variant="ghost" onPress={() => openRepository(item)}><Pencil className="size-4" />{t("发布新版本")}</Button> : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
      <PageContinuation hasMore={Boolean(repositories.data?.next_cursor)} loading={repositories.loadingMore} onLoad={repositories.loadMore} />
    </PageCard>
    <PageCard>
      <SectionHeader title="对象端点" action={canWrite ? <Button size="sm" variant="secondary" onPress={() => openEndpoint(null)}><Plus className="size-4" />{t("创建端点")}</Button> : undefined} />
      <StatePanel loading={endpoints.loading} error={endpoints.error} empty={!endpoints.loading && !endpoints.data?.items.length ? "暂无对象端点" : undefined} onRetry={endpoints.reload} />
      {endpoints.data?.items.length ? <DataTable label="对象端点清单" minWidth="min-w-[900px]"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("协议")}</Table.Column><Table.Column>{t("目标")}</Table.Column><Table.Column>{t("版本")}</Table.Column><Table.Column>{t("凭据")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{endpoints.data.items.map((item) => <Table.Row key={item.id}><Table.Cell><div className="font-medium">{item.name}</div></Table.Cell><Table.Cell>{t(endpointDriverLabel(item.latest_revision.spec.driver))}</Table.Cell><Table.Cell>{endpointTargetLabel(item.latest_revision.spec, hosts, locations)}</Table.Cell><Table.Cell>r{item.latest_revision.number}</Table.Cell><Table.Cell><Status value={item.latest_revision.credential_present ? item.latest_revision.credential_kind : "none"} /></Table.Cell><Table.Cell><Status value={item.lifecycle} /></Table.Cell><Table.Cell>{canWrite ? <Button size="sm" variant="ghost" onPress={() => openEndpoint(item)}><Pencil className="size-4" />{t("发布新版本")}</Button> : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
      <PageContinuation hasMore={Boolean(endpoints.data?.next_cursor)} loading={endpoints.loadingMore} onLoad={endpoints.loadMore} />
    </PageCard>
    {endpointOpen ? <ObjectEndpointDialog target={endpointTarget} hosts={hosts} locations={locations} onClose={() => setEndpointOpen(false)} onSaved={() => { setEndpointOpen(false); endpoints.reload(); }} /> : null}
    {repositoryOpen ? <BackupRepositoryDialog target={repositoryTarget} hosts={hosts} pools={pools} locations={locations} endpoints={endpoints.data?.items ?? []} onClose={() => setRepositoryOpen(false)} onSaved={() => { setRepositoryOpen(false); repositories.reload(); }} /> : null}
  </>;
}

interface EndpointForm {
  name: string;
  driver: EndpointDriver;
  locationID: string;
  host: string;
  port: string;
  root: string;
  trust: string;
  tlsMode: "explicit" | "implicit";
  region: string;
  bucket: string;
  prefix: string;
  pathStyle: boolean;
  username: string;
  password: string;
  privateKey: string;
  accessKeyID: string;
  secretAccessKey: string;
  sessionToken: string;
  connectTimeout: string;
  ioTimeout: string;
  maxConcurrent: string;
  bandwidthMiB: string;
  maxObjectGiB: string;
}

function ObjectEndpointDialog({ target, hosts, locations, onClose, onSaved }: { target: ObjectEndpoint | null; hosts: HostSummary[]; locations: StorageLocation[]; onClose: () => void; onSaved: () => void }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [form, setForm] = useState<EndpointForm>(() => endpointForm(target));
  const set = <K extends keyof EndpointForm>(key: K, value: EndpointForm[K]) => setForm((current) => ({ ...current, [key]: value }));
  const spec = buildEndpointSpec(form, locations);
  const credential = endpointCredential(form);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!spec) return;
    const path = target ? `/api/v1/object-endpoints/${encodeURIComponent(target.id)}/revisions` : "/api/v1/object-endpoints";
    const body = target ? { spec, credential } : { name: form.name.trim(), spec, credential };
    const result = await mutation.run(path, { method: "POST", body });
    if (result) onSaved();
  };
  const changeDriver = (driver: string) => setForm((current) => ({ ...current, driver: driver as EndpointDriver, port: defaultEndpointPort(driver as EndpointDriver) }));
  const networkDriver = form.driver !== "local_mount";
  const sshDriver = form.driver === "sftp" || form.driver === "rsync_ssh";
  const passwordDriver = form.driver === "https_webdav" || form.driver === "ftps";
  const s3Driver = form.driver === "s3_compatible";
  return <ActionDialog open title={target ? t("发布 {name} 新版本", { name: target.name }) : "创建对象端点"} description={target ? "发布版本必须重新提供凭据。" : undefined} error={mutation.error} pending={mutation.pending} confirmDisabled={!spec || !target && !form.name.trim() || !endpointCredentialReady(form)} confirmLabel={target ? "发布版本" : "创建端点"} dialogClassName="sm:max-w-4xl" onClose={onClose} onSubmit={submit}>
    {!target ? <Field label="显示名称" value={form.name} required onChange={(value) => set("name", value)} /> : null}
    <SelectField aria-label="端点协议" value={form.driver} onValueChange={changeDriver}><SelectOption value="local_mount">{t("挂载目录")}</SelectOption><SelectOption value="https_webdav">{t("HTTPS WebDAV")}</SelectOption><SelectOption value="sftp">{t("SFTP")}</SelectOption><SelectOption value="ftps">{t("FTPS")}</SelectOption><SelectOption value="s3_compatible">{t("S3 兼容")}</SelectOption><SelectOption value="rsync_ssh">{t("基于 SSH 的 rsync")}</SelectOption></SelectField>
    {form.driver === "local_mount" ? <SelectField aria-label="Native 存储位置" isRequired placeholder="选择存储位置" value={form.locationID} onValueChange={(value) => set("locationID", value)}>{locations.filter((item) => item.lifecycle === "active" && item.active).map((item) => <SelectOption key={item.id} value={item.id}>{hostName(hosts, item.host_id)} · {item.name}</SelectOption>)}</SelectField> : null}
    {networkDriver ? <div className="grid gap-3 sm:grid-cols-2"><Field label="主机（不含协议）" value={form.host} required onChange={(value) => set("host", value)} /><Field label="端口" type="number" value={form.port} required onChange={(value) => set("port", value)} /></div> : null}
    {networkDriver && !s3Driver ? <><Field label="固定根目录" value={form.root} required onChange={(value) => set("root", value)} /><Area label={sshDriver ? "SSH 主机公钥" : "CA 证书（PEM）"} value={form.trust} required onChange={(value) => set("trust", value)} /></> : null}
    {form.driver === "ftps" ? <SelectField aria-label="FTPS TLS 模式" value={form.tlsMode} onValueChange={(value) => set("tlsMode", value as EndpointForm["tlsMode"])}><SelectOption value="explicit">{t("Explicit TLS")}</SelectOption><SelectOption value="implicit">{t("Implicit TLS")}</SelectOption></SelectField> : null}
    {s3Driver ? <><div className="grid gap-3 sm:grid-cols-2"><Field label="区域（Region）" value={form.region} required onChange={(value) => set("region", value)} /><Field label="存储桶（Bucket）" value={form.bucket} required onChange={(value) => set("bucket", value)} /><Field label="路径前缀" value={form.prefix} onChange={(value) => set("prefix", value)} /></div><Area label="CA 证书（PEM）" value={form.trust} required onChange={(value) => set("trust", value)} /><Checkbox isSelected={form.pathStyle} onChange={(value) => set("pathStyle", value)}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("使用 Path-style 寻址")}</Checkbox.Content></Checkbox></> : null}
    {passwordDriver ? <div className="grid gap-3 sm:grid-cols-2"><Field label="用户名" value={form.username} required onChange={(value) => set("username", value)} /><Field label="密码" type="password" value={form.password} required onChange={(value) => set("password", value)} /></div> : null}
    {sshDriver ? <><Field label="SSH 用户名" value={form.username} required onChange={(value) => set("username", value)} /><Area label="Ed25519 私钥" value={form.privateKey} required onChange={(value) => set("privateKey", value)} /></> : null}
    {s3Driver ? <><div className="grid gap-3 sm:grid-cols-2"><Field label="Access Key ID" value={form.accessKeyID} required onChange={(value) => set("accessKeyID", value)} /><Field label="Secret Access Key" type="password" value={form.secretAccessKey} required onChange={(value) => set("secretAccessKey", value)} /></div><Field label="会话令牌" type="password" value={form.sessionToken} onChange={(value) => set("sessionToken", value)} /></> : null}
    <details className="rounded-xl border border-separator p-3"><summary className="cursor-pointer text-sm font-medium">{t("传输上限")}</summary><div className="mt-3 grid gap-3 sm:grid-cols-2 xl:grid-cols-3"><Field label="每宿主机最大并发" type="number" value={form.maxConcurrent} required onChange={(value) => set("maxConcurrent", value)} /><Field label="连接超时（秒）" type="number" value={form.connectTimeout} required onChange={(value) => set("connectTimeout", value)} /><Field label="I/O 超时（秒）" type="number" value={form.ioTimeout} required onChange={(value) => set("ioTimeout", value)} /><Field label="带宽上限 MiB/s（0 不限制）" type="number" value={form.bandwidthMiB} onChange={(value) => set("bandwidthMiB", value)} /><Field label="单对象上限 GiB" type="number" value={form.maxObjectGiB} required onChange={(value) => set("maxObjectGiB", value)} /></div></details>
  </ActionDialog>;
}

interface RepositoryForm {
  name: string;
  driver: RepositoryDriver;
  hostID: string;
  storageKey: string;
  endpointRevisionID: string;
  encrypted: boolean;
  pbsHost: string;
  pbsPort: string;
  pbsDatastore: string;
  pbsNamespace: string;
  pbsFingerprint: string;
  pbsTokenID: string;
  pbsTokenSecret: string;
}

function BackupRepositoryDialog({ target, hosts, pools, locations, endpoints, onClose, onSaved }: { target: BackupRepository | null; hosts: HostSummary[]; pools: StoragePool[]; locations: StorageLocation[]; endpoints: ObjectEndpoint[]; onClose: () => void; onSaved: () => void }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [form, setForm] = useState<RepositoryForm>(() => repositoryForm(target));
  const set = <K extends keyof RepositoryForm>(key: K, value: RepositoryForm[K]) => setForm((current) => ({ ...current, [key]: value }));
  const storageOptions = useMemo(() => repositoryStorageOptions(form.hostID, hosts, pools, locations), [form.hostID, hosts, pools, locations]);
  const selectedStorage = storageOptions.find((item) => item.key === form.storageKey);
  const endpointOptions = new Map(endpoints.filter((item) => item.lifecycle === "active")
    .map((item) => [item.latest_revision.id, `${item.name} · r${item.latest_revision.number}`]));
  const pinned = target?.object_endpoint;
  const currentSpec = target?.latest_revision.spec;
  if (pinned?.lifecycle === "active" && currentSpec?.driver === "object") {
    endpointOptions.set(currentSpec.object.endpoint_revision_id, `${pinned.name} · r${pinned.revision_number}`);
  }
  const spec = form.driver === "object" && !endpointOptions.has(form.endpointRevisionID) ? null : buildRepositorySpec(form, selectedStorage);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!spec) return;
    const path = target ? `/api/v1/backup-repositories/${encodeURIComponent(target.id)}/revisions` : "/api/v1/backup-repositories";
    const credential = form.driver === "pbs" ? { pbs_token_id: form.pbsTokenID, pbs_token_secret: form.pbsTokenSecret } : {};
    const body = target ? { spec, ...credential } : { name: form.name.trim(), spec, ...credential };
    const result = await mutation.run(path, { method: "POST", body });
    if (result) onSaved();
  };
  const changeDriver = (driver: string) => setForm((current) => ({ ...current, driver: driver as RepositoryDriver, encrypted: driver !== "provider_storage" }));
  return <ActionDialog open title={target ? t("发布 {name} 新版本", { name: target.name }) : "创建备份空间"} description={target ? "已创建的备份保持原存储配置。" : undefined} error={mutation.error} pending={mutation.pending} confirmDisabled={!spec || !target && !form.name.trim() || form.driver === "pbs" && (!form.pbsTokenID || !form.pbsTokenSecret)} confirmLabel={target ? "发布版本" : "创建空间"} dialogClassName="sm:max-w-3xl" onClose={onClose} onSubmit={submit}>
    {!target ? <Field label="显示名称" value={form.name} required onChange={(value) => set("name", value)} /> : null}
    <SelectField aria-label="存储类型" value={form.driver} onValueChange={changeDriver}><SelectOption value="provider_storage">{t("目录或挂载存储")}</SelectOption><SelectOption value="object">{t("对象端点")}</SelectOption><SelectOption value="pbs">{t("Proxmox Backup Server")}</SelectOption></SelectField>
    {form.driver === "provider_storage" ? <><SelectField aria-label="宿主机" isRequired placeholder="选择宿主机" value={form.hostID} onValueChange={(value) => setForm((current) => ({ ...current, hostID: value, storageKey: "" }))}>{hosts.filter((host) => host.lifecycle === "enrolled" && !host.maintenance).map((item) => <SelectOption key={item.id} value={String(item.id)}>{item.name}</SelectOption>)}</SelectField><SelectField aria-label="存储位置" isRequired placeholder="选择存储位置" value={form.storageKey} onValueChange={(value) => { const option = storageOptions.find((item) => item.key === value); setForm((current) => ({ ...current, storageKey: value, encrypted: Boolean(option?.native) })); }}>{storageOptions.map((item) => <SelectOption key={item.key} value={item.key}>{item.name} · {formatBytes(item.bytes)} {t(item.native ? "可用" : "总容量")}</SelectOption>)}</SelectField></> : null}
    {form.driver === "object" ? <SelectField aria-label="对象端点版本" isRequired placeholder="选择对象端点版本" value={endpointOptions.has(form.endpointRevisionID) ? form.endpointRevisionID : ""} onValueChange={(value) => set("endpointRevisionID", value)}>{Array.from(endpointOptions, ([id, label]) => <SelectOption key={id} value={id}>{label}</SelectOption>)}</SelectField> : null}
    {form.driver === "pbs" ? <><div className="grid gap-3 sm:grid-cols-2"><Field label="PBS 主机" value={form.pbsHost} required onChange={(value) => set("pbsHost", value)} /><Field label="PBS 端口" type="number" value={form.pbsPort} required onChange={(value) => set("pbsPort", value)} /><Field label="数据存储" value={form.pbsDatastore} required onChange={(value) => set("pbsDatastore", value)} /><Field label="命名空间" value={form.pbsNamespace} onChange={(value) => set("pbsNamespace", value)} /><Field label="TLS 指纹（SHA-256）" value={form.pbsFingerprint} required onChange={(value) => set("pbsFingerprint", value)} /><Field label="API 令牌 ID" value={form.pbsTokenID} required onChange={(value) => set("pbsTokenID", value)} /><Field label="API 令牌密钥" type="password" value={form.pbsTokenSecret} required onChange={(value) => set("pbsTokenSecret", value)} /></div></> : null}
    {form.driver !== "provider_storage" || selectedStorage?.native ? <Checkbox isSelected={form.encrypted} onChange={(value) => set("encrypted", value)}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("平台内容加密")}</Checkbox.Content></Checkbox> : null}
  </ActionDialog>;
}

function endpointForm(target: ObjectEndpoint | null): EndpointForm {
  const form: EndpointForm = { name: target?.name ?? "", driver: target?.latest_revision.spec.driver ?? "local_mount", locationID: "", host: "", port: defaultEndpointPort(target?.latest_revision.spec.driver ?? "local_mount"), root: "/", trust: "", tlsMode: "explicit", region: "", bucket: "", prefix: "", pathStyle: false, username: "", password: "", privateKey: "", accessKeyID: "", secretAccessKey: "", sessionToken: "", connectTimeout: "30", ioTimeout: "300", maxConcurrent: "4", bandwidthMiB: "0", maxObjectGiB: "1024" };
  if (!target) return form;
  const spec = target.latest_revision.spec;
  form.connectTimeout = String(spec.policy.connect_timeout_seconds);
  form.ioTimeout = String(spec.policy.io_timeout_seconds);
  form.maxConcurrent = String(spec.policy.max_concurrent);
  form.bandwidthMiB = formatScaledInteger(spec.policy.bandwidth_limit_bps, MiB);
  form.maxObjectGiB = formatScaledInteger(spec.policy.max_object_bytes, GiB);
  if (spec.driver === "local_mount") form.locationID = spec.local_mount.storage_location_id;
  if (spec.driver === "https_webdav") Object.assign(form, { host: spec.https_webdav.host, port: String(spec.https_webdav.port), root: spec.https_webdav.root, trust: spec.https_webdav.ca_pem });
  if (spec.driver === "sftp") Object.assign(form, { host: spec.sftp.host, port: String(spec.sftp.port), root: spec.sftp.root, trust: spec.sftp.host_key });
  if (spec.driver === "ftps") Object.assign(form, { host: spec.ftps.host, port: String(spec.ftps.port), root: spec.ftps.root, trust: spec.ftps.ca_pem, tlsMode: spec.ftps.tls_mode });
  if (spec.driver === "s3_compatible") Object.assign(form, { host: spec.s3_compatible.host, port: String(spec.s3_compatible.port), region: spec.s3_compatible.region, bucket: spec.s3_compatible.bucket, prefix: spec.s3_compatible.prefix, pathStyle: spec.s3_compatible.path_style, trust: spec.s3_compatible.ca_pem });
  if (spec.driver === "rsync_ssh") Object.assign(form, { host: spec.rsync_ssh.host, port: String(spec.rsync_ssh.port), root: spec.rsync_ssh.root, trust: spec.rsync_ssh.host_key });
  return form;
}

function buildEndpointSpec(form: EndpointForm, locations: StorageLocation[]): ObjectEndpointSpec | null {
  const bandwidth = scaleDecimal(form.bandwidthMiB, MiB) as Bytes | null;
  const maxObject = scaleDecimal(form.maxObjectGiB, GiB) as Bytes | null;
  if (bandwidth === null || maxObject === null || !Number(form.connectTimeout) || !Number(form.ioTimeout) || !Number(form.maxConcurrent)) return null;
  const policy: ObjectTransferPolicy = { connect_timeout_seconds: Number(form.connectTimeout), io_timeout_seconds: Number(form.ioTimeout), max_concurrent: Number(form.maxConcurrent), bandwidth_limit_bps: bandwidth, max_object_bytes: maxObject };
  switch (form.driver) {
    case "local_mount": {
      const location = locations.find((item) => item.id === form.locationID);
      return location ? { driver: form.driver, policy, local_mount: { host_id: location.host_id, storage_location_id: location.id } } : null;
    }
    case "https_webdav": return form.host && form.port && form.root && form.trust ? { driver: form.driver, policy, https_webdav: { host: form.host, port: Number(form.port), root: form.root, ca_pem: form.trust } } : null;
    case "sftp": return form.host && form.port && form.root && form.trust ? { driver: form.driver, policy, sftp: { host: form.host, port: Number(form.port), root: form.root, host_key: form.trust } } : null;
    case "ftps": return form.host && form.port && form.root && form.trust ? { driver: form.driver, policy, ftps: { host: form.host, port: Number(form.port), root: form.root, tls_mode: form.tlsMode, ca_pem: form.trust } } : null;
    case "s3_compatible": return form.host && form.port && form.region && form.bucket && form.trust ? { driver: form.driver, policy, s3_compatible: { host: form.host, port: Number(form.port), region: form.region, bucket: form.bucket, prefix: form.prefix, path_style: form.pathStyle, ca_pem: form.trust } } : null;
    case "rsync_ssh": return form.host && form.port && form.root && form.trust ? { driver: form.driver, policy, rsync_ssh: { host: form.host, port: Number(form.port), root: form.root, host_key: form.trust } } : null;
  }
}

function endpointCredential(form: EndpointForm) {
  if (form.driver === "https_webdav" || form.driver === "ftps") return { username: form.username, password: form.password };
  if (form.driver === "sftp" || form.driver === "rsync_ssh") return { username: form.username, private_key: form.privateKey };
  if (form.driver === "s3_compatible") return { access_key_id: form.accessKeyID, secret_access_key: form.secretAccessKey, session_token: form.sessionToken };
  return {};
}

function endpointCredentialReady(form: EndpointForm) {
  if (form.driver === "local_mount") return true;
  if (form.driver === "https_webdav" || form.driver === "ftps") return Boolean(form.username && form.password);
  if (form.driver === "sftp" || form.driver === "rsync_ssh") return Boolean(form.username && form.privateKey);
  return Boolean(form.accessKeyID && form.secretAccessKey);
}

function defaultEndpointPort(driver: EndpointDriver) {
  if (driver === "https_webdav" || driver === "s3_compatible") return "443";
  if (driver === "sftp" || driver === "rsync_ssh") return "22";
  if (driver === "ftps") return "21";
  return "";
}

function repositoryForm(target: BackupRepository | null): RepositoryForm {
  const form: RepositoryForm = { name: target?.name ?? "", driver: target?.latest_revision.spec.driver ?? "provider_storage", hostID: "", storageKey: "", endpointRevisionID: "", encrypted: false, pbsHost: "", pbsPort: "8007", pbsDatastore: "", pbsNamespace: "", pbsFingerprint: "", pbsTokenID: "", pbsTokenSecret: "" };
  if (!target) return form;
  const spec = target.latest_revision.spec;
  form.encrypted = spec.encryption_required;
  if (spec.driver === "provider_storage") Object.assign(form, { hostID: String(spec.provider_storage.host_id), storageKey: storageRefKey(spec.provider_storage.storage) });
  if (spec.driver === "object") form.endpointRevisionID = spec.object.endpoint_revision_id;
  if (spec.driver === "pbs") Object.assign(form, { pbsHost: spec.pbs.host, pbsPort: String(spec.pbs.port), pbsDatastore: spec.pbs.datastore, pbsNamespace: spec.pbs.namespace ?? "", pbsFingerprint: spec.pbs.fingerprint });
  return form;
}

interface RepositoryStorageOption { key: string; name: string; bytes: Bytes; native: boolean; storage: StorageRef }

function repositoryStorageOptions(hostID: string, hosts: HostSummary[], pools: StoragePool[], locations: StorageLocation[]): RepositoryStorageOption[] {
  const host = hosts.find((item) => item.id === Number(hostID));
  if (!host) return [];
  if (host.profile === "pve") return pools.filter((pool) => pool.lifecycle === "active" && pool.capabilities.includes("backup") && pool.provider_id === host.provider_id && (pool.shared || pool.host_id === host.id)).map((pool) => ({ key: `pool:${pool.id}`, name: pool.name, bytes: pool.capacity_bytes, native: false, storage: { storage_pool_id: pool.id } }));
  return locations.filter((location) => location.host_id === host.id && location.lifecycle === "active" && location.active).map((location) => ({ key: `location:${location.id}`, name: location.name, bytes: location.available_bytes, native: true, storage: { storage_location_id: location.id } }));
}

function buildRepositorySpec(form: RepositoryForm, selectedStorage?: RepositoryStorageOption): BackupRepositorySpec | null {
  if (form.driver === "provider_storage") return selectedStorage && form.hostID ? { driver: form.driver, encryption_required: selectedStorage.native && form.encrypted, provider_storage: { host_id: Number(form.hostID), storage: selectedStorage.storage } } : null;
  if (form.driver === "object") return form.endpointRevisionID ? { driver: form.driver, encryption_required: form.encrypted, object: { endpoint_revision_id: form.endpointRevisionID } } : null;
  return form.pbsHost && form.pbsPort && form.pbsDatastore && form.pbsFingerprint ? { driver: form.driver, encryption_required: form.encrypted, pbs: { host: form.pbsHost, port: Number(form.pbsPort), datastore: form.pbsDatastore, ...(form.pbsNamespace ? { namespace: form.pbsNamespace } : {}), fingerprint: form.pbsFingerprint } } : null;
}

function endpointDriverLabel(driver: EndpointDriver) { return ({ local_mount: "挂载目录", https_webdav: "HTTPS WebDAV", sftp: "SFTP", ftps: "FTPS", s3_compatible: "S3 兼容", rsync_ssh: "基于 SSH 的 rsync" })[driver]; }
function repositoryDriverLabel(driver: RepositoryDriver) { return ({ provider_storage: "目录或挂载存储", object: "对象端点", pbs: "PBS" })[driver]; }

function endpointTargetLabel(spec: ObjectEndpointSpec, hosts: HostSummary[], locations: StorageLocation[]) {
  if (spec.driver === "local_mount") return `${hostName(hosts, spec.local_mount.host_id)} · ${locations.find((item) => item.id === spec.local_mount.storage_location_id)?.name ?? spec.local_mount.storage_location_id}`;
  if (spec.driver === "https_webdav") return `${spec.https_webdav.host}:${spec.https_webdav.port}${spec.https_webdav.root}`;
  if (spec.driver === "sftp") return `${spec.sftp.host}:${spec.sftp.port}${spec.sftp.root}`;
  if (spec.driver === "ftps") return `${spec.ftps.host}:${spec.ftps.port}${spec.ftps.root}`;
  if (spec.driver === "s3_compatible") return `${spec.s3_compatible.host}:${spec.s3_compatible.port}/${spec.s3_compatible.bucket}${spec.s3_compatible.prefix ? `/${spec.s3_compatible.prefix}` : ""}`;
  return `${spec.rsync_ssh.host}:${spec.rsync_ssh.port}${spec.rsync_ssh.root}`;
}

function repositoryTargetLabel(repository: BackupRepository, hosts: HostSummary[], pools: StoragePool[], locations: StorageLocation[]) {
  const spec = repository.latest_revision.spec;
  if (spec.driver === "provider_storage") return `${hostName(hosts, spec.provider_storage.host_id)} · ${storageName(spec.provider_storage.storage, pools, locations)}`;
  if (spec.driver === "object") {
    const endpoint = repository.object_endpoint;
    return endpoint ? `${endpoint.name} · r${endpoint.revision_number}` : "—";
  }
  return `${spec.pbs.host}:${spec.pbs.port}/${spec.pbs.datastore}${spec.pbs.namespace ? `/${spec.pbs.namespace}` : ""}`;
}

function hostName(hosts: HostSummary[], id: number) { return hosts.find((item) => item.id === id)?.name ?? String(id); }
function storageRefKey(storage: StorageRef) { return storage.storage_pool_id ? `pool:${storage.storage_pool_id}` : storage.storage_location_id ? `location:${storage.storage_location_id}` : ""; }
function storageName(storage: StorageRef, pools: StoragePool[], locations: StorageLocation[]) { if (storage.storage_pool_id) return pools.find((item) => item.id === storage.storage_pool_id)?.name ?? storage.storage_pool_id; if (storage.storage_location_id) return locations.find((item) => item.id === storage.storage_location_id)?.name ?? storage.storage_location_id; return "-"; }
