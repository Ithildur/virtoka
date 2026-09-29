import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Chip } from "@heroui/react/chip";
import { SearchField } from "@heroui/react/search-field";
import { Table } from "@heroui/react/table";
import type { Selection } from "@heroui/react";
import { toast } from "@heroui/react/toast";
import { ActionBar } from "@heroui-pro/react/action-bar";
import { RefreshCw, Rss, Trash2, Upload, X } from "lucide-react";
import { useDeferredValue, useState, type FormEvent } from "react";

import type {
  CatalogImage,
  CatalogImageCreated,
  CatalogImageCreateRequest,
  ImageCopyTarget,
  ImageContract,
  ImageImportAccepted,
  ImageImportRequest,
  ImageRevision,
  ImageSubscription,
  ImageSubscriptionImport,
  Principal,
  StorageRef,
} from "../api/types";
import { ApiError, apiMessage } from "../api/client";
import { ActionDialog } from "../components/action-dialog";
import { Area, Field } from "../components/fields";
import { SelectField, SelectOption } from "../components/select-field";
import {
  DataTable,
  Detail,
  DetailGrid,
  HelpTip,
  IconButton,
  PageCard,
  PageContinuation,
  SectionHeader,
  StatePanel,
  Status,
  formatBytes,
  formatDate,
} from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI, type QueryState } from "../hooks/use-api";
import { listSearchParams, useI18n } from "../i18n";
import { imageSource } from "../lib/image-source";
import { parseLocalDateTime } from "../lib/timezone";
import { adminPath, navigate } from "../routes";

const subscriptionPath = "/api/v1/image-subscriptions";

type CatalogImageBatchResult = {
  image_id: string;
  error_code?: string;
};

type ImageCopyMutationResult = {
  storage: StorageRef;
  error_code?: string;
};

type ImageCopyDeleteResult = {
  copy_id: string;
  error_code?: string;
};

type BatchFailure = { name: string; code: string };

function BatchFailures({ failures }: { failures: BatchFailure[] }) {
  if (!failures.length) return null;
  return <div role="alert" className="mx-3 mb-3 rounded-lg border border-danger/30 bg-danger/5 p-3 text-sm text-danger">
    <ul className="grid gap-1">{failures.map((failure, index) => <li key={index} className="break-words"><span className="font-medium">{failure.name}</span>：{apiMessage(new ApiError(0, failure.code, ""))}</li>)}</ul>
  </div>;
}

export function MediaView({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const term = useDeferredValue(search.trim());
  const mutation = useMutation();
  const deleteMutation = useMutation();
  const [importOpen, setImportOpen] = useState(false);
  const requestedTab = new URLSearchParams(window.location.search).get("tab");
  const tab = requestedTab === "install-media" || requestedTab === "subscriptions" ? requestedTab : "images";
  const sources = useAPI<{ items: ImageSubscription[] }>(tab === "subscriptions" ? subscriptionPath : null, 30_000);
  const kind = tab === "images" ? "bootable" : "install_media";
  const active = usePageAPI<CatalogImage>(tab === "subscriptions" ? null : `/api/v1/catalog-images?kind=${kind}&lifecycle=active&limit=200&` + listSearchParams(term, t), 30_000);
  const [createOpen, setCreateOpen] = useState(false);
  const selectionScope = JSON.stringify([tab, term]);
  const [selection, setSelection] = useState({ scope: selectionScope, ids: new Set<string>() });
  const selected = selection.scope === selectionScope ? selection.ids : new Set<string>();
  if (selection.scope !== selectionScope) setSelection({ scope: selectionScope, ids: selected });
  const setSelected = (ids: Set<string>) => setSelection({ scope: selectionScope, ids });
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [failures, setFailures] = useState<BatchFailure[]>([]);
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  const currentImages = active.data?.items ?? [];
  const searchLabel = t(tab === "images" ? "搜索系统镜像" : "搜索 CD/DVD");

  const importSubscription = canWrite && (
    <Button variant={tab === "subscriptions" ? "primary" : "secondary"} onPress={() => setImportOpen(true)}>
      <Rss className="size-4" />{t("导入镜像订阅")}
    </Button>
  );

  const changeSelection = (keys: Selection) => {
    const selectable = new Set(currentImages.map((image) => image.id));
    const next = keys === "all"
      ? [...selectable]
      : [...keys].map(String).filter((id) => selectable.has(id));
    setSelected(new Set(next));
  };
  const hasSubscribedSelection = currentImages.some((image) => image.subscription_id && selected.has(image.id));
  const openDelete = () => {
    if (hasSubscribedSelection) return;
    deleteMutation.setError(null);
    setDeleteOpen(true);
  };
  const submitDelete = async (event: FormEvent) => {
    event.preventDefault();
    if (selected.size === 0 || hasSubscribedSelection) return;
    const result = await deleteMutation.run<{ items: CatalogImageBatchResult[] }>("/api/v1/catalog-image-batches/delete", {
      method: "POST",
      body: { image_ids: [...selected] },
    });
    if (!result) return;
    const failed = result.items.filter((item) => item.error_code);
    setFailures(failed.map((item) => ({ name: currentImages.find((image) => image.id === item.image_id)?.name ?? item.image_id, code: item.error_code! })));
    const deleted = result.items.length - failed.length;
    setSelected(new Set(failed.map((item) => item.image_id)));
    setDeleteOpen(false);
    deleteMutation.setError(null);
    active.reload();
    if (failed.length === 0) {
      toast.success(t("已删除 {count} 个镜像", { count: deleted }), { timeout: 3000 });
    } else if (deleted === 0) {
      toast.danger(t("{count} 个镜像删除失败", { count: failed.length }), { timeout: 3000 });
    } else {
      toast.warning(t("已删除 {deleted} 个镜像，{failed} 个失败", { deleted, failed: failed.length }), { timeout: 3000 });
    }
  };
  const closeDelete = () => {
    if (deleteMutation.pending) return;
    setDeleteOpen(false);
    deleteMutation.setError(null);
  };

  const createImage = async (name: string, revision: ImageImportRequest) => {
    const body: CatalogImageCreateRequest = {
      name,
      kind: tab === "install-media" ? "install_media" : "bootable",
      revision,
    };
    const result = await mutation.run<CatalogImageCreated>("/api/v1/catalog-images", {
      method: "POST",
      body,
    });
    if (!result) return false;
    navigate(adminPath("/media/images/" + encodeURIComponent(result.image.id) + "?revision=" + encodeURIComponent(result.revision.id)));
    return true;
  };

  return <>
    <WorkspaceTabs
      ariaLabel={t("媒体目录")}
      items={[
        { id: "images", label: t("系统镜像") },
        { id: "install-media", label: "CD/DVD" },
        { id: "subscriptions", label: t("镜像订阅") },
      ]}
      selectedKey={tab}
      panelClassName="mt-3 grid min-w-0 gap-3 p-0"
      onSelectionChange={(key) => {
        setSelected(new Set());
        setFailures([]);
        setDeleteOpen(false);
        navigate(adminPath("/media" + (key === "images" ? "" : "?tab=" + encodeURIComponent(String(key)))));
      }}
    >
      {tab === "subscriptions" ? (
        <SubscriptionList canWrite={canWrite} sources={sources}>{importSubscription}</SubscriptionList>
      ) : <PageCard className="media-list">
        <div className="media-list-toolbar">
          <SearchField aria-label={searchLabel} className="media-list-search" name="search" value={search} onChange={(value) => { setSearch(value); setSelected(new Set()); setFailures([]); }}>
            <SearchField.Group><SearchField.SearchIcon /><SearchField.Input autoComplete="off" placeholder={searchLabel + "…"} /><SearchField.ClearButton /></SearchField.Group>
          </SearchField>
          <IconButton label={t("刷新")} isPending={active.loading} variant="secondary" onPress={active.reload}><RefreshCw className="size-4" /></IconButton>
          {canWrite ? <div className="media-import-actions">
            {importSubscription}
            <Button onPress={() => setCreateOpen(true)}><Upload className="size-4" />{t(tab === "install-media" ? "添加 CD/DVD" : "导入镜像")}</Button>
          </div> : null}
        </div>
        <StatePanel
          loading={active.loading && !active.data}
          error={active.error}
          empty={!active.loading && !currentImages.length ? (tab === "images" ? "暂无系统镜像" : "暂无 CD/DVD 镜像") : undefined}
          onRetry={active.reload}
        />
        <BatchFailures failures={failures} />
        {currentImages.length > 0 && <ImageTable items={currentImages} label={tab === "images" ? "系统镜像" : "CD/DVD 镜像"} selected={canWrite ? selected : undefined} onSelectionChange={canWrite ? changeSelection : undefined} />}
        <PageContinuation hasMore={Boolean(active.data?.next_cursor)} loading={active.loadingMore} onLoad={active.loadMore} />
      </PageCard>}
    </WorkspaceTabs>
    {importOpen ? <SubscriptionDialog onClose={() => setImportOpen(false)} onImported={() => { setImportOpen(false); if (tab === "subscriptions") sources.reload(); else active.reload(); }} /> : null}
    <ActionBar aria-label={t("镜像批量操作")} isOpen={canWrite && selected.size > 0}>
      <ActionBar.Prefix><span className="hidden text-sm font-medium sm:inline">{t("已选择 {count} 个镜像", { count: selected.size })}</span></ActionBar.Prefix>
      <ActionBar.Content>
        <Button aria-label={t("删除镜像")} size="sm" variant="danger-soft" isDisabled={hasSubscribedSelection} onPress={openDelete}><Trash2 className="size-4" /><span className="hidden sm:inline">{t("删除")}</span></Button>
        {hasSubscribedSelection ? <span className="text-sm text-muted">{t("订阅镜像不可单独删除")}</span> : null}
      </ActionBar.Content>
      <ActionBar.Suffix><IconButton label={t("清除选择")} size="sm" variant="ghost" onPress={() => setSelected(new Set())}><X className="size-4" /></IconButton></ActionBar.Suffix>
    </ActionBar>
    <ActionDialog
      open={deleteOpen && selected.size > 0}
      title="删除镜像"
      description="删除后无法用于创建、重装或挂载。"
      error={deleteMutation.error}
      pending={deleteMutation.pending}
      confirmLabel="删除"
      destructive
      onClose={closeDelete}
      onSubmit={submitDelete}
    >
      <p className="text-sm text-muted">{t("已选择 {count} 个镜像", { count: selected.size })}</p>
    </ActionDialog>
    <ImageRevisionDialog
      open={createOpen}
      kind={tab === "install-media" ? "install_media" : "bootable"}
      title={tab === "install-media" ? "添加 CD/DVD" : "导入镜像"}
      error={mutation.error}
      pending={mutation.pending}
      nameLabel={tab === "install-media" ? "CD/DVD 名称" : "镜像名称"}
      confirmLabel={tab === "install-media" ? "添加" : "导入"}
      onClose={() => { setCreateOpen(false); mutation.setError(null); }}
      onSubmit={createImage}
    />
  </>;
}

function SubscriptionDialog({ onClose, onImported }: { onClose: () => void; onImported: () => void }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const [name, setName] = useState("");
  const [url, setURL] = useState("");
  const [key, setKey] = useState("");

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const body: ImageSubscriptionImport = { name: name.trim(), base_url: url.trim(), catalog_public_key_pem: key.trim() };
    if (await mutation.runVoid(subscriptionPath, { method: "POST", body })) {
      toast.success(t("镜像订阅已导入"));
      onImported();
    }
  };

  return <ActionDialog open title="导入镜像订阅" confirmLabel="导入" error={mutation.error} pending={mutation.pending} onClose={onClose} onSubmit={submit}>
    <Field required label="订阅名称" name="name" value={name} onChange={setName} />
    <Field required label="订阅地址" type="url" name="base_url" placeholder="https://images.example.com" value={url} onChange={setURL} />
    <Area required label="Ed25519 公钥（PEM）" value={key} onChange={setKey} />
  </ActionDialog>;
}

function SubscriptionList({ canWrite, children, sources }: { canWrite: boolean; children: React.ReactNode; sources: QueryState<{ items: ImageSubscription[] }> }) {
  const { t } = useI18n();
  return <PageCard>
    <div className="flex items-center justify-between gap-2 p-4">
      <IconButton label={t("刷新")} isPending={sources.loading} variant="secondary" onPress={sources.reload}><RefreshCw className="size-4" /></IconButton>
      {children}
    </div>
    <StatePanel loading={sources.loading && !sources.data} error={sources.error} empty={sources.data?.items.length === 0 ? "暂无镜像订阅" : undefined} onRetry={sources.reload} />
    {sources.data?.items.map((source) => <SubscriptionRow key={source.id} source={source} canWrite={canWrite} onChange={sources.reload} />)}
  </PageCard>;
}

function SubscriptionRow({ source, canWrite, onChange }: { source: ImageSubscription; canWrite: boolean; onChange: () => void }) {
  const { t } = useI18n();
  const mutation = useMutation();
  const path = subscriptionPath + "/" + encodeURIComponent(source.id);
  const sync = async () => {
    if (await mutation.runVoid(path + "/sync", { method: "POST" })) toast.success(t("镜像目录已同步"));
    onChange();
  };
  const toggle = async () => {
    if (await mutation.runVoid(path + "/enabled", { method: "PATCH", body: { enabled: !source.enabled } })) onChange();
  };
  const status = !source.enabled ? "已暂停" : source.sync_failed ? "同步失败" : source.synced_at ? "已同步" : "待同步";
  return <div className="border-t border-separator">
    <div className="grid min-w-0 items-center gap-x-6 gap-y-3 p-4 md:grid-cols-[minmax(0,1fr)_11rem_14rem]">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-semibold wrap-anywhere">{source.id === "official" ? t("Virtoka 系统订阅") : source.name}</span>
          <Chip size="sm" color={source.sync_failed && source.enabled ? "danger" : "default"} variant="soft"><Chip.Label>{t(status)}</Chip.Label></Chip>
        </div>
        <p className="mt-1 text-sm wrap-anywhere text-muted">{source.base_url}</p>
      </div>
      <div className="text-sm">
        <p className="text-muted">{t("上次同步成功")}</p>
        <p className="mt-1 tabular-nums">{formatDate(source.synced_at)}</p>
      </div>
      {canWrite ? <div className="flex items-center justify-end gap-2">
        {source.id !== "official" ? <Button size="sm" variant="ghost" isDisabled={mutation.pending} onPress={toggle}>{t(source.enabled ? "暂停同步" : "恢复同步")}</Button> : null}
        <Button size="sm" variant="secondary" isDisabled={mutation.pending || !source.enabled} onPress={sync}><RefreshCw className="size-4" />{t("立即同步")}</Button>
      </div> : null}
    </div>
    <StatePanel loading={false} error={mutation.error} />
  </div>;
}

function ImageSource({ image }: { image: CatalogImage }) {
  const { t } = useI18n();
  return <>
    <Chip className="max-w-full" color={image.subscription_id ? "accent" : "default"} size="sm" variant="soft"><Chip.Label className="truncate">{imageSource(image, t)}</Chip.Label></Chip>
    {image.name_conflict ? <Chip color="warning" size="sm" variant="soft"><Chip.Label>{t("同名冲突")}</Chip.Label></Chip> : null}
  </>;
}

function ImageTable({ items, label, selected, onSelectionChange }: {
  items: CatalogImage[];
  label: string;
  selected?: Selection;
  onSelectionChange?: (keys: Selection) => void;
}) {
  const { t } = useI18n();
  return (
    <DataTable label={label} minWidth="media-list-table min-w-[960px]" selectedKeys={selected} onSelectionChange={onSelectionChange}>
      <Table.Header>
        {onSelectionChange ? <Table.Column className="media-selection-column"><Checkbox aria-label={t("选择当前列表")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}
        <Table.Column className="w-[32%]" isRowHeader>{t("名称")}</Table.Column>
        <Table.Column className="w-[14%]">{t("状态")}</Table.Column>
        <Table.Column>{t("创建时间")}</Table.Column>
        <Table.Column>{t("更新时间")}</Table.Column>
      </Table.Header>
      <Table.Body>
        {items.map((image) => (
          <Table.Row id={image.id} key={image.id} href={adminPath("/media/images/" + encodeURIComponent(image.id))}>
            {onSelectionChange ? <Table.Cell className="media-selection-column"><Checkbox aria-label={t("选择 {name}", { name: image.name })} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
            <Table.Cell>
              <div className="flex min-w-0 flex-wrap items-center gap-2.5">
                <span className="font-semibold text-accent [overflow-wrap:anywhere]">{image.name}</span>
                <ImageSource image={image} />
              </div>
            </Table.Cell>
            <Table.Cell>{image.enabled ? <Status value={image.lifecycle} /> : <Chip color="warning" size="sm" variant="soft"><Chip.Label>{t("停用")}</Chip.Label></Chip>}</Table.Cell>
            <Table.Cell><span className="whitespace-nowrap">{formatDate(image.created_at)}</span></Table.Cell>
            <Table.Cell><span className="whitespace-nowrap">{formatDate(image.updated_at)}</span></Table.Cell>
          </Table.Row>
        ))}
      </Table.Body>
    </DataTable>
  );
}

export function ImageView({ id, principal }: { id: string; principal: Principal }) {
  const { t } = useI18n();
  const path = "/api/v1/catalog-images/" + encodeURIComponent(id);
  const image = useAPI<CatalogImage>(path);
  const revisions = usePageAPI<ImageRevision>(path + "/revisions?limit=200", 15_000);
  const requestedRevision = new URLSearchParams(window.location.search).get("revision") ?? "";
  const listedRevision = revisions.data?.items.find((item) => item.id === requestedRevision);
  const selectedRevision = useAPI<ImageRevision>(image.data && !image.data.subscription_id && requestedRevision && revisions.data && !listedRevision
    ? path + "/revisions/" + encodeURIComponent(requestedRevision)
    : null, 15_000);
  const revision = image.data?.subscription_id || !requestedRevision ? revisions.data?.items[0] : listedRevision ?? selectedRevision.data;
  const mutation = useMutation();
  const enabledMutation = useMutation();
  const [importOpen, setImportOpen] = useState(false);
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  const imageKind = image.data?.kind ?? "bootable";

  const closeImport = () => {
    setImportOpen(false);
    mutation.setError(null);
  };
  const openImport = () => {
    mutation.setError(null);
    setImportOpen(true);
  };
  const submitImport = async (_name: string, body: ImageImportRequest) => {
    const result = await mutation.run<ImageImportAccepted>(path + "/imports", {
      method: "POST",
      body,
    });
    if (!result) return false;
    revisions.reload();
    navigate(adminPath("/media/images/" + encodeURIComponent(id) + "?revision=" + encodeURIComponent(result.revision.id)), true);
    return true;
  };
  const changeEnabled = async () => {
    if (!image.data) return;
    const enabled = !image.data.enabled;
    const result = await enabledMutation.run<{ image: CatalogImage }>(path + "/enabled", {
      method: "PATCH",
      body: { enabled },
    });
    if (!result) return;
    toast.success(t(enabled ? "镜像已启用" : "镜像已停用"), { timeout: 3000 });
    image.reload();
  };

  return (
    <div className="grid min-w-0 gap-4">
      <PageCard>
        <SectionHeader
          title={image.data?.name ?? "镜像详情"}
          action={image.data ? <div className="flex flex-wrap items-center gap-2">
            <ImageSource image={image.data} />
            {canWrite ? <Button isPending={enabledMutation.pending} size="sm" variant="secondary" onPress={changeEnabled}>{t(image.data.enabled ? "停用" : "启用")}</Button> : null}
            {canWrite && !image.data.subscription_id ? <Button size="sm" onPress={openImport}><Upload className="size-4" />{t(imageKind === "install_media" ? "导入 ISO" : "导入版本")}</Button> : null}
          </div> : undefined}
        />
        <StatePanel loading={image.loading || revisions.loading || selectedRevision.loading} error={image.error || revisions.error || selectedRevision.error || enabledMutation.error} onRetry={() => { image.reload(); revisions.reload(); selectedRevision.reload(); enabledMutation.setError(null); }} />
        {image.data ? <DetailGrid><Detail label="类型">{t(imageKind === "install_media" ? "CD/DVD" : "系统与救援")}</Detail>{!image.data.subscription_id ? <Detail label="已加载版本">{revisions.data?.items.length ?? 0}</Detail> : null}<Detail label="状态"><Status value={image.data.enabled ? image.data.lifecycle : "disabled"} /></Detail><Detail label="更新时间">{formatDate(image.data.updated_at)}</Detail></DetailGrid> : null}
      </PageCard>
      <PageCard>
        <SectionHeader title={image.data?.subscription_id ? "镜像内容" : "镜像版本"} />
        <StatePanel loading={revisions.loading} error={revisions.error} empty={!revisions.loading && !revisions.data?.items.length ? "尚未导入内容" : undefined} onRetry={revisions.reload} />
        {revisions.data?.items.length ? (
          image.data?.subscription_id && revision ? <DetailGrid>
            <Detail label="格式">{revision.format}</Detail>
            <Detail label="大小">{formatBytes(revision.size_bytes)}</Detail>
            <Detail label="SHA-256"><code className="break-all text-xs">{revision.digest}</code></Detail>
          </DetailGrid> : <DataTable label="镜像版本" minWidth="min-w-[1040px]">
            <Table.Header><Table.Column isRowHeader>{t("版本")}</Table.Column><Table.Column>{t("用途与系统")}</Table.Column><Table.Column>{t("格式")}</Table.Column><Table.Column>{t("大小")}</Table.Column><Table.Column>SHA-256</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column></Table.Header>
            <Table.Body>{revisions.data.items.map((item) => (
              <Table.Row key={item.id} href={adminPath("/media/images/" + encodeURIComponent(id) + "?revision=" + encodeURIComponent(item.id))}>
                <Table.Cell><div className="font-medium">r{item.number}</div></Table.Cell>
                <Table.Cell>{imageContractSummary(item.contract, t)}</Table.Cell>
                <Table.Cell>{item.format}</Table.Cell>
                <Table.Cell>{item.digest ? formatBytes(item.size_bytes) : t("待首次下载")}</Table.Cell>
                <Table.Cell>{item.digest ? <code className="block max-w-72 truncate text-xs">{item.digest}</code> : t("待首次下载")}</Table.Cell>
                <Table.Cell><Status value={item.retired_at ? "retired" : "active"} /></Table.Cell>
                <Table.Cell>{formatDate(item.created_at)}</Table.Cell>
              </Table.Row>
            ))}</Table.Body>
          </DataTable>
        ) : null}
        <PageContinuation hasMore={Boolean(revisions.data?.next_cursor)} loading={revisions.loadingMore} onLoad={revisions.loadMore} />
      </PageCard>
      {revision ? <ImageTargets key={revision.id} revision={revision} subscribed={Boolean(image.data?.subscription_id)} canWrite={canWrite} /> : null}
      {!image.data?.subscription_id ? <ImageRevisionDialog
        open={importOpen}
        kind={imageKind}
        title={imageKind === "install_media" ? "导入 ISO" : "导入镜像版本"}
        error={mutation.error}
        pending={mutation.pending}
        confirmLabel="提交导入"
        onClose={closeImport}
        onSubmit={submitImport}
      /> : null}
    </div>
  );
}

function ImageRevisionDialog({
  open,
  kind,
  title,
  nameLabel,
  error,
  pending,
  confirmLabel,
  onClose,
  onSubmit,
}: {
  open: boolean;
  kind: CatalogImage["kind"];
  title: string;
  nameLabel?: string;
  error?: string | null;
  pending: boolean;
  confirmLabel: string;
  onClose: () => void;
  onSubmit: (name: string, revision: ImageImportRequest) => Promise<boolean>;
}) {
  const { t } = useI18n();
  const [name, setName] = useState("");
  const [sourceURL, setSourceURL] = useState("");
  const [verifySHA256, setVerifySHA256] = useState(false);
  const [sha256, setSHA256] = useState("");
  const [purpose, setPurpose] = useState<"provisioning" | "rescue">("provisioning");
  const [family, setFamily] = useState<"linux" | "windows">("linux");
  const [customCredentialUser, setCustomCredentialUser] = useState(false);
  const [credentialUser, setCredentialUser] = useState("root");
  const [architecture, setArchitecture] = useState<"x86_64" | "aarch64">("x86_64");
  const [firmware, setFirmware] = useState<"bios" | "uefi">("bios");
  const [secureBoot, setSecureBoot] = useState(false);
  const [tpm, setTPM] = useState(false);
  const [generalized, setGeneralized] = useState(false);
  const [guestAgent, setGuestAgent] = useState(false);
  const [signedVirtIODrivers, setSignedVirtIODrivers] = useState(false);
  const [rescueExpiresAt, setRescueExpiresAt] = useState("");
  const [formError, setFormError] = useState<string | null>(null);
  const bootable = kind === "bootable";
  const sourceReady = isHTTPSourceURL(sourceURL);
  const sha256Ready = !verifySHA256 || /^[a-fA-F0-9]{64}$/.test(sha256.trim());
  const rescueExpiry = rescueExpiresAt ? parseLocalDateTime(rescueExpiresAt) : null;
  const resolvedCredentialUser = purpose === "rescue" || !customCredentialUser
    ? defaultCredentialUser(family)
    : credentialUser.trim();
  const credentialUserReady = purpose === "rescue" || !customCredentialUser
    ? true
    : family === "windows"
      ? resolvedCredentialUser.length <= 128 && !/[\u0000-\u0020\u007f]/u.test(resolvedCredentialUser)
      : /^[a-z_][a-z0-9_-]{0,31}$/.test(resolvedCredentialUser);
  const contractReady = !bootable || (
    generalized && guestAgent && credentialUserReady &&
    (family !== "windows" || signedVirtIODrivers) &&
    (architecture !== "aarch64" || firmware === "uefi") &&
    (purpose !== "rescue" || rescueExpiry !== null && !Number.isNaN(rescueExpiry.getTime()) && rescueExpiry > new Date())
  );

  const reset = () => {
    setName("");
    setSourceURL("");
    setVerifySHA256(false);
    setSHA256("");
    setPurpose("provisioning");
    setFamily("linux");
    setCustomCredentialUser(false);
    setCredentialUser("root");
    setArchitecture("x86_64");
    setFirmware("bios");
    setSecureBoot(false);
    setTPM(false);
    setGeneralized(false);
    setGuestAgent(false);
    setSignedVirtIODrivers(false);
    setRescueExpiresAt("");
    setFormError(null);
  };
  const close = () => {
    reset();
    onClose();
  };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!contractReady) {
      setFormError(t("镜像使用契约尚未完整确认"));
      return;
    }
    if (!sourceReady) {
      setFormError(t("请输入有效的 HTTP(S) 来源 URL"));
      return;
    }
    const expectedSHA256 = verifySHA256 ? sha256.trim().toLowerCase() : "";
    if (verifySHA256 && !/^[a-f0-9]{64}$/.test(expectedSHA256)) {
      setFormError(t("SHA-256 必须填写 64 位十六进制摘要"));
      return;
    }
    const revision: ImageImportRequest = {
      source_url: sourceURL,
      ...(expectedSHA256 ? { sha256: expectedSHA256 } : {}),
      contract: imageImportContract({
        installMedia: !bootable,
        purpose,
        family,
        credentialUser: resolvedCredentialUser,
        architecture,
        firmware,
        secureBoot,
        tpm,
        guestAgent,
        signedVirtIODrivers,
        rescueExpiresAt,
      }),
    };
    setFormError(null);
    if (await onSubmit(name.trim(), revision)) close();
  };

  return <ActionDialog
    open={open}
    title={title}
    error={formError ?? error}
    pending={pending}
    confirmDisabled={Boolean(nameLabel && !name.trim()) || !sourceReady || !sha256Ready || !contractReady}
    confirmLabel={confirmLabel}
    onClose={close}
    onSubmit={submit}
  >
    {nameLabel ? <Field label={nameLabel} value={name} required onChange={setName} /> : null}
    <Field label="HTTP(S) 来源 URL" type="url" value={sourceURL} required onChange={setSourceURL} />
    {bootable ? <>
      <div className="grid gap-3 sm:grid-cols-2">
        <SelectField aria-label="用途" value={purpose} onValueChange={(value) => {
          const next = value as "provisioning" | "rescue";
          setPurpose(next);
          if (next === "rescue") {
            setCustomCredentialUser(false);
            setCredentialUser(defaultCredentialUser(family));
          }
        }}>
          <SelectOption value="provisioning">{t("系统镜像")}</SelectOption>
          <SelectOption value="rescue">{t("救援镜像")}</SelectOption>
        </SelectField>
        <SelectField aria-label="操作系统" value={family} onValueChange={(value) => {
          const next = value as "linux" | "windows";
          setFamily(next);
          if (next === "windows") {
            setArchitecture("x86_64");
            setFirmware("bios");
            setSecureBoot(false);
            setTPM(false);
            setGuestAgent(true);
            setCredentialUser("Administrator");
          } else {
            setSignedVirtIODrivers(false);
            setGuestAgent(false);
            setCredentialUser("root");
          }
        }}>
          <SelectOption value="linux">{t("Linux")}</SelectOption>
          <SelectOption value="windows">{t("Microsoft Windows")}</SelectOption>
        </SelectField>
        <SelectField aria-label="架构" value={architecture} isDisabled={family === "windows"} onValueChange={(value) => {
          const next = value as "x86_64" | "aarch64";
          setArchitecture(next);
          setFirmware(next === "aarch64" ? "uefi" : "bios");
          setSecureBoot(false);
          setTPM(false);
        }}>
          <SelectOption value="x86_64">{t("x86_64")}</SelectOption>
          <SelectOption value="aarch64">{t("AArch64")}</SelectOption>
        </SelectField>
        <SelectField aria-label="固件" value={firmware} isDisabled={architecture === "aarch64"} onValueChange={(value) => {
          const next = value as "bios" | "uefi";
          setFirmware(next);
          if (next === "bios") {
            setSecureBoot(false);
            setTPM(false);
          }
        }}>
          <SelectOption value="uefi">{t("UEFI")}</SelectOption>
          <SelectOption value="bios">{t("BIOS")}</SelectOption>
        </SelectField>
      </div>
      {purpose === "rescue" ? <Field label="救援镜像到期时间" type="datetime-local" value={rescueExpiresAt} required onChange={setRescueExpiresAt} /> : null}
    </> : null}
    <div className={`grid items-start gap-x-3 gap-y-2 ${bootable ? "sm:grid-cols-2" : ""}`}>
      <div className="grid min-w-0 gap-2">
        <ImageContractCheck label="校验 SHA-256" description="下载时校验文件摘要。" checked={verifySHA256} onChange={setVerifySHA256} />
        {verifySHA256 ? <Field label="SHA-256" value={sha256} required onChange={setSHA256} /> : null}
      </div>
      {bootable && purpose === "provisioning" ? <div className="grid min-w-0 gap-2">
        <ImageContractCheck
          label="自定义登录账户"
          description={family === "windows"
            ? "默认使用 Administrator；勾选后可指定镜像内已有账户。"
            : "默认使用 root；勾选后可指定镜像内已有账户。"}
          checked={customCredentialUser}
          onChange={setCustomCredentialUser}
        />
        {customCredentialUser ? <Field label="登录账户" value={credentialUser} required onChange={setCredentialUser} /> : null}
      </div> : null}
      {bootable ? <>
        <ImageContractCheck label="镜像已通用化" description="清除机器标识、SSH 主机密钥和初始化状态。Windows 需运行 Sysprep。" checked={generalized} onChange={setGeneralized} />
        <ImageContractCheck label="Guest Agent 可用" description="已安装并验证 QEMU Guest Agent。" checked={guestAgent} disabled={family === "windows"} onChange={setGuestAgent} />
        {firmware === "uefi" ? <>
          <ImageContractCheck label="使用 Secure Boot" description="镜像须支持使用预置密钥的 UEFI Secure Boot。" checked={secureBoot} onChange={setSecureBoot} />
          <ImageContractCheck label="需要 TPM 2.0" description="TPM 2.0 仅适用于 UEFI 镜像。" checked={tpm} onChange={setTPM} />
        </> : null}
        {family === "windows" ? <ImageContractCheck label="签名 VirtIO 驱动可用" description="系统盘和网卡须安装签名 VirtIO 驱动。" checked={signedVirtIODrivers} onChange={setSignedVirtIODrivers} /> : null}
      </> : null}
    </div>
  </ActionDialog>;
}

const windowsHyperVFeatures = ["frequencies", "ipi", "relaxed", "runtime", "stimer", "synic", "tlbflush", "vapic", "vpindex"];

function defaultCredentialUser(family: "linux" | "windows") {
  return family === "windows" ? "Administrator" : "root";
}

function imageImportContract(input: {
  installMedia: boolean;
  purpose: "provisioning" | "rescue";
  family: "linux" | "windows";
  credentialUser: string;
  architecture: "x86_64" | "aarch64";
  firmware: "bios" | "uefi";
  secureBoot: boolean;
  tpm: boolean;
  guestAgent: boolean;
  signedVirtIODrivers: boolean;
  rescueExpiresAt: string;
}): ImageContract {
  if (input.installMedia) return { purpose: "install_media" };
  const guest: Extract<ImageContract, { purpose: "provisioning" }>["guest"] = {
      family: input.family,
      architecture: input.family === "windows" ? "x86_64" : input.architecture,
      credential_user: input.credentialUser.trim() || defaultCredentialUser(input.family),
      initialization: input.family === "windows"
        ? { kind: "windows_config_drive", data_source: "config_drive_v2" }
        : { kind: "linux_cloud_init", data_source: "nocloud" },
      generalized: true,
      guest_agent: input.family === "windows" || input.guestAgent,
      firmware: {
        type: input.firmware,
        secure_boot: input.firmware === "uefi" && input.secureBoot,
        ...(input.firmware === "uefi" && input.tpm ? { tpm_model: "tpm-crb" as const, tpm_version: "2.0" as const } : {}),
      },
      ...(input.family === "windows" ? { hyper_v_features: windowsHyperVFeatures } : {}),
      signed_virtio_drivers: input.family === "windows" && input.signedVirtIODrivers,
  };
  return input.purpose === "rescue"
    ? { purpose: "rescue", expires_at: parseLocalDateTime(input.rescueExpiresAt).toISOString(), guest }
    : { purpose: "provisioning", guest };
}

function ImageContractCheck({ label, description, checked, disabled = false, onChange }: {
  label: string;
  description: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (value: boolean) => void;
}) {
  const { t } = useI18n();
  return <div className="flex min-w-0 items-center gap-1">
    <Checkbox isDisabled={disabled} isSelected={checked} onChange={onChange}>
      <Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(label)}</Checkbox.Content>
    </Checkbox>
    <HelpTip description={description} label={label} />
  </div>;
}

function imageContractSummary(contract: ImageContract, t: (key: string) => string) {
  if (contract.purpose === "install_media") return t("安装介质");
  const guest = contract.guest;
  return `${t(contract.purpose === "rescue" ? "救援" : "系统镜像")} · ${guest.family === "windows" ? "Microsoft Windows" : "Linux"} · ${guest.architecture} · ${guest.firmware.type.toUpperCase()} · ${guest.credential_user}`;
}

function ImageTargets({ revision, subscribed, canWrite }: {
  revision: ImageRevision;
  subscribed: boolean;
  canWrite: boolean;
}) {
  const { t } = useI18n();
  const query = useAPI<{ items: ImageCopyTarget[] }>(
    "/api/v1/image-revisions/" + encodeURIComponent(revision.id) + "/copy-targets",
    imageCopyTargetRefresh,
  );
  const syncMutation = useMutation();
  const deleteMutation = useMutation();
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [failures, setFailures] = useState<BatchFailure[]>([]);
  const targets = query.data?.items ?? [];
  const actionableKeys = new Set(targets.filter(imageTargetActionable).map((target) => storageKey(target.storage)));
  const selectedTargets = targets.filter((target) => selected.has(storageKey(target.storage)));
  const syncTargets = selectedTargets.filter(imageTargetSyncable);
  const deleteTargets = selectedTargets.filter(imageTargetDeletable);
  const disabledKeys = targets
    .filter((target) => !imageTargetActionable(target))
    .map((target) => storageKey(target.storage));

  const changeSelection = (keys: Selection) => {
    const next = keys === "all"
      ? [...actionableKeys]
      : [...keys].map(String).filter((key) => actionableKeys.has(key));
    setSelected(new Set(next));
  };
  const submitSync = async () => {
    if (syncTargets.length === 0) return;
    const result = await syncMutation.run<{ items: ImageCopyMutationResult[] }>(
      "/api/v1/image-revisions/" + encodeURIComponent(revision.id) + "/copies",
      {
        method: "POST",
        body: { targets: syncTargets.map((target) => target.storage) },
      },
    );
    if (!result) {
      toast.danger(t("副本同步请求失败"), { timeout: 3000 });
      return;
    }
    const failed = result.items.filter((item) => item.error_code);
    setFailures(failed.map((item) => ({ name: targets.find((target) => storageKey(target.storage) === storageKey(item.storage))?.storage_name ?? storageKey(item.storage), code: item.error_code! })));
    const succeeded = result.items.length - failed.length;
    setSelected(new Set(failed.map((item) => storageKey(item.storage))));
    query.reload();
    if (failed.length === 0) {
      toast.success(t("已处理 {count} 个副本同步目标", { count: succeeded }), { timeout: 3000 });
    } else if (succeeded === 0) {
      toast.danger(t("{count} 个副本同步失败", { count: failed.length }), { timeout: 3000 });
    } else {
      toast.warning(t("已处理 {succeeded} 个副本同步目标，{failed} 个失败", { succeeded, failed: failed.length }), { timeout: 3000 });
    }
  };
  const openDelete = () => {
    deleteMutation.setError(null);
    setDeleteOpen(true);
  };
  const submitDelete = async (event: FormEvent) => {
    event.preventDefault();
    if (deleteTargets.length === 0) return;
    const result = await deleteMutation.run<{ items: ImageCopyDeleteResult[] }>(
      "/api/v1/image-copy-batches/delete",
      {
        method: "POST",
        body: { copy_ids: deleteTargets.map((target) => target.copy_id) },
      },
    );
    if (!result) {
      toast.danger(t("副本删除请求失败"), { timeout: 3000 });
      return;
    }
    const failed = result.items.filter((item) => item.error_code);
    setFailures(failed.map((item) => ({ name: targets.find((target) => target.copy_id === item.copy_id)?.storage_name ?? item.copy_id, code: item.error_code! })));
    const failedIDs = new Set(failed.map((item) => item.copy_id));
    const succeeded = result.items.length - failed.length;
    setSelected(new Set(deleteTargets
      .filter((target) => target.copy_id && failedIDs.has(target.copy_id))
      .map((target) => storageKey(target.storage))));
    setDeleteOpen(false);
    deleteMutation.setError(null);
    query.reload();
    if (failed.length === 0) {
      toast.success(t("已提交 {count} 个副本删除任务", { count: succeeded }), { timeout: 3000 });
    } else if (succeeded === 0) {
      toast.danger(t("{count} 个副本删除失败", { count: failed.length }), { timeout: 3000 });
    } else {
      toast.warning(t("已提交 {succeeded} 个副本删除任务，{failed} 个失败", { succeeded, failed: failed.length }), { timeout: 3000 });
    }
  };
  return (
    <>
      <PageCard>
        <SectionHeader title={subscribed ? "宿主机缓存" : t("版本 {number} 的副本目标", { number: revision.number })} />
        <StatePanel loading={query.loading} error={query.error} empty={!query.loading && targets.length === 0 ? "没有适用的存储目标" : undefined} onRetry={query.reload} />
        <BatchFailures failures={failures} />
        {targets.length ? (
          <DataTable
            label="镜像副本目标"
            minWidth="min-w-[920px]"
            selectedKeys={canWrite ? selected : undefined}
            disabledKeys={disabledKeys}
            onSelectionChange={canWrite ? changeSelection : undefined}
          >
            <Table.Header>
              {canWrite ? <Table.Column className="pe-0"><Checkbox aria-label={t("选择当前列表")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}
              <Table.Column isRowHeader>{t("存储")}</Table.Column>
              <Table.Column>Provider</Table.Column>
              <Table.Column>{t("所属范围")}</Table.Column>
              <Table.Column>{t("同步状态")}</Table.Column>
              <Table.Column>{t("核验时间")}</Table.Column>
              <Table.Column>{t("任务状态")}</Table.Column>
            </Table.Header>
            <Table.Body>{targets.map((target) => {
              const key = storageKey(target.storage);
              return (
                <Table.Row id={key} key={key}>
                  {canWrite ? <Table.Cell className="pe-0"><Checkbox aria-label={t("选择 {name}", { name: target.storage_name })} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
                  <Table.Cell><div className="font-medium">{target.storage_name}</div></Table.Cell>
                  <Table.Cell>{t(target.provider_kind)}</Table.Cell>
                  <Table.Cell>{target.shared
                    ? <Status value="shared" />
                    : target.host_id
                      ? <a className="text-accent" href={adminPath("/hosts/" + target.host_id)}>{target.host_name || t("宿主机")}</a>
                      : target.host_name || "-"}</Table.Cell>
                  <Table.Cell><div className="flex items-center gap-2">
                    <Status value={target.state} />
                    {target.update_available ? <span className="text-xs text-muted">{t("有更新")}</span> : null}
                    {!target.sync_available && (target.state === "missing" || target.state === "failed") ? <span className="text-xs text-muted">{t("不可同步")}</span> : null}
                  </div></Table.Cell>
                  <Table.Cell>{formatDate(target.verified_at)}</Table.Cell>
                  <Table.Cell>{target.operation_id ? <a className="inline-flex items-center text-accent" href={adminPath("/tasks/" + encodeURIComponent(target.operation_id))}><Status value={target.operation_state || "unknown"} /><span className="sr-only">{t("查看任务")}</span></a> : "-"}</Table.Cell>
                </Table.Row>
              );
            })}</Table.Body>
          </DataTable>
        ) : null}
      </PageCard>
      <ActionBar aria-label={t("副本目标批量操作")} isOpen={canWrite && selected.size > 0}>
        <ActionBar.Prefix><span className="hidden text-sm font-medium sm:inline">{t("已选择 {count} 个目标", { count: selected.size })}</span></ActionBar.Prefix>
        <ActionBar.Content>
          <Button aria-label={t("同步副本")} isDisabled={syncTargets.length === 0 || deleteMutation.pending} isPending={syncMutation.pending} size="sm" variant="secondary" onPress={() => void submitSync()}><RefreshCw className="size-4" /><span className="hidden sm:inline">{t("同步")} ({syncTargets.length})</span></Button>
          <Button aria-label={t("删除副本")} isDisabled={deleteTargets.length === 0 || syncMutation.pending} size="sm" variant="danger-soft" onPress={openDelete}><Trash2 className="size-4" /><span className="hidden sm:inline">{t("删除")} ({deleteTargets.length})</span></Button>
        </ActionBar.Content>
        <ActionBar.Suffix><IconButton label={t("清除选择")} size="sm" variant="ghost" onPress={() => setSelected(new Set())}><X className="size-4" /></IconButton></ActionBar.Suffix>
      </ActionBar>
      <ActionDialog
        open={deleteOpen}
        title="批量删除镜像副本"
        description="删除各存储中的副本。仍被引用的副本将保留。"
        error={deleteMutation.error}
        pending={deleteMutation.pending}
        confirmLabel="删除所选副本"
        destructive
        onClose={() => { if (!deleteMutation.pending) { setDeleteOpen(false); deleteMutation.setError(null); } }}
        onSubmit={submitDelete}
      >
        <p className="text-sm text-muted">{t("已选择 {count} 个可删除副本", { count: deleteTargets.length })}</p>
      </ActionDialog>
    </>
  );
}

function imageTargetSyncable(target: ImageCopyTarget) {
  return target.sync_available && (target.state === "missing" || target.state === "failed");
}

function imageCopyTargetRefresh(value: { items: ImageCopyTarget[] } | null) {
  return value?.items.some((target) => target.operation_state === "queued"
    || target.operation_state === "running"
    || target.operation_state === "cancel_requested")
    ? 5_000
    : 0;
}

function imageTargetDeletable(target: ImageCopyTarget) {
  return target.state === "ready" && Boolean(target.copy_id);
}

function imageTargetActionable(target: ImageCopyTarget) {
  return imageTargetSyncable(target) || imageTargetDeletable(target);
}

function storageKey(storage: StorageRef) {
  if (storage.storage_pool_id && !storage.storage_location_id) return "pool:" + storage.storage_pool_id;
  if (storage.storage_location_id && !storage.storage_pool_id) return "location:" + storage.storage_location_id;
  throw new Error("Image copy target storage invariant is broken");
}

function isHTTPSourceURL(value: string) {
  try {
    const source = new URL(value);
    return source.protocol === "http:" || source.protocol === "https:";
  } catch {
    return false;
  }
}
