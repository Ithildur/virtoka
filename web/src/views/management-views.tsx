import { Alert } from "@heroui/react/alert";
import { Avatar } from "@heroui/react/avatar";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import type { Selection } from "@heroui/react";
import { ActionBar } from "@heroui-pro/react/action-bar";
import { Archive, Check, KeyRound, LogIn, Pencil, UserPlus, Trash2 } from "lucide-react";
import { useDeferredValue, useMemo, useState, type FormEvent } from "react";

import type { ServerSummary } from "../api/portal";
import { GB, GiB, MiB, formatBitsPerSecond, formatScaledInteger, formatTrafficBytes, scaleDecimal } from "../api/quantity";
import type {
  BlockIOPolicy,
  AvailabilityZone,
  CatalogImage,
  Group,
  MFAStatus,
  NICRatePolicy,
  Plan,
  PlanDraft,
  PlanRevision,
  PlanSpec,
  Principal,
  ServerOption,
  User,
} from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { MailPreferenceCard } from "../components/mail-preference-card";
import { SelectField, SelectOption } from "../components/select-field";
import {
  DataTable,
  Detail,
  DetailGrid,
  PageCard,
  PageContinuation,
  PageToolbar,
  SectionHeader,
  StatePanel,
  Status,
  formatBytes,
  formatDate,
} from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { listSearchParams, useI18n, type Translate } from "../i18n";
import { imageSource } from "../lib/image-source";
import { openCustomerTab } from "../lib/session";
import { sortedZones, zoneLabel } from "../lib/availability-zones";
import { adminPath, groupMembersPath, serverPath } from "../routes";

const userTabs = ["general", "security", "notifications", "groups", "servers"] as const;
const planTabs = ["configuration", "revisions"] as const;
const userBatchLabels = { active: "批量启用用户", suspended: "批量停用用户", closed: "批量删除用户" } as const;

export function UsersView({ principal, selectedID }: { principal: Principal; selectedID?: string }) {
  const canWrite = principal.role === "administrator";
  return selectedID ? <UserDetail userID={selectedID} canWrite={canWrite} principal={principal} /> : <UsersList canWrite={canWrite} currentUserID={principal.id} />;
}

function UsersList({ canWrite, currentUserID }: { canWrite: boolean; currentUserID: string }) {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const query = usePageAPI<User>("/api/v1/users?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 20_000);
  const mutation = useMutation();
  const [createOpen, setCreateOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [lastName, setLastName] = useState("");
  const [firstName, setFirstName] = useState("");
  const [role, setRole] = useState<User["role"]>("user");
  const [password, setPassword] = useState("");
  const items = query.data?.items ?? [];
  const [selectedIDs, setSelectedIDs] = useState<Set<string>>(new Set());
  const [batch, setBatch] = useState<{ lifecycle: User["lifecycle"]; users: User[] } | null>(null);
  const selected = new Set(items.filter(user => selectedIDs.has(user.id)).map(user => user.id));
  const selectedUsers = items.filter((user) => selected.has(user.id));
  const blockingUser = batch?.users.find((user) => (batch.lifecycle !== "active" && user.id === currentUserID) || (batch.lifecycle !== "closed" && user.lifecycle === "closed"));
  const changeSelection = (keys: Selection) => setSelectedIDs(keys === "all" ? new Set(items.map(user => user.id)) : new Set(Array.from(keys, String)));
  const changeSearch = (value: string) => {
    setSearch(value);
    setSelectedIDs(new Set());
  };
  const openBatch = (lifecycle: User["lifecycle"]) => {
    mutation.setError(null);
    setBatch({ lifecycle, users: selectedUsers });
  };
  const submitBatch = async (event: FormEvent) => {
    event.preventDefault();
    if (!batch || blockingUser) return;
    const result = await mutation.run<{ users: User[] }>("/api/v1/users/batch/lifecycle", {
      method: "POST", body: { user_ids: batch.users.map(user => user.id), lifecycle: batch.lifecycle },
    });
    if (!result) return;
    setBatch(null);
    setSelectedIDs(new Set());
    query.reload();
  };

  const closeCreate = () => {
    setCreateOpen(false);
    setEmail("");
    setLastName("");
    setFirstName("");
    setRole("user");
    setPassword("");
    mutation.setError(null);
  };
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/users", {
      method: "POST",
      body: { email, last_name: lastName, first_name: firstName, role, password },
    });
    setPassword("");
    if (!result) return;
    closeCreate();
    query.reload();
  };

  return (
    <PageCard className="user-list">
      <PageToolbar className="user-list-toolbar" search={search} searchLabel="搜索用户" onSearch={changeSearch} onRefresh={query.reload} refreshPending={query.loading} onAction={canWrite ? () => setCreateOpen(true) : undefined} actionLabel={canWrite ? "创建用户" : undefined} />
      {canWrite ? <ActionBar className="user-list-actions" aria-label={t("选择用户")} isOpen={selected.size > 0}>
        <ActionBar.Prefix><span className="whitespace-nowrap text-sm tabular-nums" role="status">{t("已选择 {count} 项", { count: selected.size })}</span></ActionBar.Prefix>
        <ActionBar.Content>
          <Button isDisabled={selected.size > 50 || mutation.pending} size="sm" variant="ghost" onPress={() => openBatch("active")}>{t("启用")}</Button>
          <Button isDisabled={selected.size > 50 || mutation.pending} size="sm" variant="ghost" onPress={() => openBatch("suspended")}>{t("停用")}</Button>
          <Button isDisabled={selected.size > 50 || mutation.pending} size="sm" variant="danger-soft" onPress={() => openBatch("closed")}><Trash2 className="size-4" />{t("删除")}</Button>
          <Button size="sm" variant="ghost" onPress={() => setSelectedIDs(new Set())}>{t("清除选择")}</Button>
        </ActionBar.Content>
        {selected.size > 50 ? <ActionBar.Suffix><span className="text-xs">{t("每批最多选择 50 个用户")}</span></ActionBar.Suffix> : null}
      </ActionBar> : null}
      <StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无用户" : undefined} onRetry={query.reload} />
      {items.length ? (
        <DataTable label="用户" minWidth="user-list-table min-w-[1008px]" selectedKeys={canWrite ? selected : undefined} onSelectionChange={canWrite ? changeSelection : undefined}>
          <Table.Header>{canWrite ? <Table.Column className="w-12"><Checkbox aria-label={t("选择当前列表")} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Column> : null}<Table.Column className="w-[88px]">ID</Table.Column><Table.Column isRowHeader>{t("用户")}</Table.Column><Table.Column>{t("邮箱")}</Table.Column><Table.Column className="w-[140px]">{t("角色")}</Table.Column><Table.Column className="w-[120px]">{t("状态")}</Table.Column><Table.Column className="w-[216px]">{t("更新时间")}</Table.Column></Table.Header>
          <Table.Body>{items.map((user) => (
            <Table.Row key={user.id} id={user.id} href={adminPath("/users/" + encodeURIComponent(user.id))}>
              {canWrite ? <Table.Cell><Checkbox aria-label={t("选择用户") + " " + user.last_name + " " + user.first_name} slot="selection"><Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content></Checkbox></Table.Cell> : null}
              <Table.Cell>{user.number}</Table.Cell>
              <Table.Cell><div className="flex min-w-0 items-center gap-3">
                <Avatar aria-hidden="true" className="shrink-0" color="accent" size="sm" variant="soft"><Avatar.Fallback>{Array.from(user.last_name)[0]?.toLocaleUpperCase()}</Avatar.Fallback></Avatar>
                <span className="min-w-0 wrap-anywhere font-medium text-accent">{user.last_name} {user.first_name}</span>
              </div></Table.Cell>
              <Table.Cell><span className="wrap-anywhere">{user.email}</span></Table.Cell>
              <Table.Cell>{t(user.role)}</Table.Cell>
              <Table.Cell><Status value={user.lifecycle} /></Table.Cell>
              <Table.Cell>{formatDate(user.updated_at)}</Table.Cell>
            </Table.Row>
          ))}</Table.Body>
        </DataTable>
      ) : null}
      <PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} />
      <ActionDialog open={batch !== null} title={batch ? userBatchLabels[batch.lifecycle] : "选择用户"} error={mutation.error} pending={mutation.pending}
        confirmLabel={batch ? userBatchLabels[batch.lifecycle] : undefined} destructive={batch?.lifecycle === "closed"} confirmDisabled={Boolean(blockingUser)}
        onClose={() => { setBatch(null); mutation.setError(null); }} onSubmit={submitBatch}>
        {batch?.lifecycle === "closed" ? <p className="text-sm">{t("删除后账号无法恢复。")}</p> : null}
        {batch?.lifecycle === "suspended" ? <p className="text-sm">{t("停用会撤销所选账号的登录会话和 API 令牌。")}</p> : null}
        <ul className="max-h-60 overflow-y-auto text-sm">{batch?.users.map(user => <li className="flex gap-3 py-1" key={user.id}><span className="w-12 shrink-0 tabular-nums text-muted">{user.number}</span><span className="min-w-0 wrap-anywhere">{user.last_name} {user.first_name} · {user.email}</span></li>)}</ul>
        {blockingUser ? <p role="alert" className="text-sm font-medium text-foreground">{t(blockingUser.id === currentUserID ? "所选账号包含当前登录用户。" : "所选账号包含已关闭的用户。")}</p> : null}
      </ActionDialog>
      <ActionDialog open={createOpen} title="创建用户" error={mutation.error} pending={mutation.pending} confirmDisabled={!email.trim() || !lastName.trim() || !firstName.trim() || !password} confirmLabel="创建用户" onClose={closeCreate} onSubmit={create}>
        <Field label="邮箱" value={email} type="email" required onChange={setEmail} />
        <div className="grid gap-3 sm:grid-cols-2"><Field label="姓" value={lastName} required onChange={setLastName} /><Field label="名" value={firstName} required onChange={setFirstName} /></div>
        <SelectField aria-label="角色" value={role} onValueChange={(value) => setRole(value as User["role"])}><SelectOption value="user">{t("user")}</SelectOption><SelectOption value="viewer">{t("viewer")}</SelectOption><SelectOption value="support">{t("support")}</SelectOption><SelectOption value="operator">{t("operator")}</SelectOption><SelectOption value="administrator">{t("administrator")}</SelectOption></SelectField>
        <Field label="初始密码" value={password} type="password" required onChange={setPassword} />
      </ActionDialog>
    </PageCard>
  );
}

function UserDetail({ userID: reference, canWrite, principal }: { userID: string; canWrite: boolean; principal: Principal }) {
  const { t } = useI18n();
  const [tab, selectTab] = useWorkspaceTab("virtoka.user.tab", userTabs, "general");
  const user = useAPI<User>("/api/v1/users/" + encodeURIComponent(reference));
  const userID = user.data?.id ?? reference;
  const currentLifecycle = user.data?.lifecycle;
  const whmcsLogin = new URLSearchParams(window.location.search).get("impersonate") === "whmcs";
  const mfa = useAPI<MFAStatus>(tab === "security" ? "/api/v1/users/" + encodeURIComponent(userID) + "/mfa" : null, 30_000);
  const groups = usePageAPI<Group>(tab === "groups" ? "/api/v1/users/" + encodeURIComponent(userID) + "/groups?limit=200" : null, 30_000);
  const assignedServers = usePageAPI<ServerSummary["admin"]>(tab === "servers" ? "/api/v1/servers?" + new URLSearchParams({ owner_id: userID, limit: "200" }) : null, 20_000);
  const mutation = useMutation();
  const [profileOpen, setProfileOpen] = useState(false);
  const [roleOpen, setRoleOpen] = useState(false);
  const [lifecycleOpen, setLifecycleOpen] = useState(false);
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [recoveryOpen, setRecoveryOpen] = useState(false);
  const [assignmentOpen, setAssignmentOpen] = useState(false);
  const [impersonationOpen, setImpersonationOpen] = useState(whmcsLogin);
  const [email, setEmail] = useState("");
  const [lastName, setLastName] = useState("");
  const [firstName, setFirstName] = useState("");
  const [role, setRole] = useState<User["role"]>("user");
  const [lifecycle, setLifecycle] = useState("active");
  const [password, setPassword] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([]);
  const [serverID, setServerID] = useState("");
  const [serverSearch, setServerSearch] = useState("");
  const [reason, setReason] = useState("");
  const [assignmentChanged, setAssignmentChanged] = useState(false);

  const serverOptions = useAPI<{ items: ServerOption[] }>(assignmentOpen ? "/api/v1/options/servers?" + new URLSearchParams({ q: serverSearch, exclude_owner_id: userID }) : null);
  const assignmentOptions = serverOptions.data?.items ?? [];
  const assignmentServerID = assignmentOptions.find((option) => option.id === serverID)?.id ?? "";
  const canTransfer = Boolean(assignmentServerID && reason.trim());

  const openProfile = () => {
    if (!user.data) return;
    setEmail(user.data.email);
    setLastName(user.data.last_name);
    setFirstName(user.data.first_name);
    setProfileOpen(true);
  };
  const submitProfile = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/users/" + encodeURIComponent(userID), { method: "PATCH", body: { email, last_name: lastName, first_name: firstName } });
    if (result) { setProfileOpen(false); user.reload(); }
  };
  const submitRole = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/users/" + encodeURIComponent(userID) + "/role", { method: "POST", body: { role } });
    if (result) { setRoleOpen(false); user.reload(); }
  };
  const submitLifecycle = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/users/" + encodeURIComponent(userID) + "/lifecycle", { method: "POST", body: { lifecycle } });
    if (result) { user.replaceData(result.user); setLifecycleOpen(false); }
  };
  const resetPassword = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/users/" + encodeURIComponent(userID) + "/password-reset", { method: "POST", body: { password } });
    setPassword("");
    if (result) setPasswordOpen(false);
  };
  const replaceRecovery = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ mfa: MFAStatus; recovery_codes: string[]; reused: boolean }>("/api/v1/users/" + encodeURIComponent(userID) + "/mfa/recovery-codes", { method: "POST", body: {} });
    if (!result) return;
    if (result.reused && result.recovery_codes.length === 0) {
      mutation.setError(t("恢复代码已更新，明文不可查看。"));
      return;
    }
    setRecoveryCodes(result.recovery_codes);
    setRecoveryOpen(false);
    mfa.reload();
  };
  const submitAssignment = async (event: FormEvent) => {
    event.preventDefault();
    if (!canTransfer) return;
    const result = await mutation.run<{ assignment: { effective_from: string } }>("/api/v1/servers/" + encodeURIComponent(assignmentServerID) + "/assignment-changes", { method: "POST", body: { owner_id: userID, reason } });
    if (!result) return;
    setAssignmentChanged(true);
    setAssignmentOpen(false);
    setServerID("");
    setServerSearch("");
    setReason("");
    assignedServers.reload();
  };
  const startImpersonation = () => {
    const opened = openCustomerTab(userID);
    setImpersonationOpen(!opened);
    mutation.setError(opened ? null : t("请允许此网站打开新标签页"));
  };
  const canImpersonateUser = Boolean(principal.role === "administrator" && principal.id !== userID && user.data?.role === "user" && user.data.lifecycle === "active");

  return (
    <div className="grid min-w-0 gap-3">
      <PageCard>
        <SectionHeader title={user.data?.last_name ?? "用户详情"} action={user.data ? <div className="flex items-center gap-2">{canImpersonateUser ? <Button size="sm" variant="secondary" onPress={startImpersonation}><LogIn className="size-4" />{t("模拟登录")}</Button> : null}<Status value={user.data.lifecycle} /></div> : undefined} />
        <StatePanel loading={user.loading} error={user.error} onRetry={user.reload} />
        {user.data ? <div className="px-4 pb-4 text-sm text-muted">{user.data.email}</div> : null}
      </PageCard>

      <WorkspaceTabs ariaLabel={t("用户管理")} items={[{ id: "general", label: t("资料") }, { id: "security", label: t("安全") }, { id: "notifications", label: t("邮件") }, { id: "groups", label: t("用户组") }, { id: "servers", label: t("实例") }]} selectedKey={tab} onSelectionChange={selectTab}>
        {tab === "general" ? (
          <PageCard>
            <SectionHeader title="账户资料" action={canWrite ? <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" onPress={openProfile}><Pencil className="size-4" />{t("编辑资料")}</Button>
              <Button size="sm" variant="secondary" onPress={() => { if (user.data) setRole(user.data.role); setRoleOpen(true); }}>{t("角色")}</Button>
              {currentLifecycle && currentLifecycle !== "closed" ? <Button size="sm" variant="secondary" onPress={() => { setLifecycle(currentLifecycle); setLifecycleOpen(true); }}>{t("状态")}</Button> : null}
            </div> : undefined} />
            {user.data ? <DetailGrid><Detail label="邮箱">{user.data.email}</Detail><Detail label="姓">{user.data.last_name}</Detail><Detail label="名">{user.data.first_name}</Detail><Detail label="角色">{t(user.data.role)}</Detail><Detail label="状态"><Status value={user.data.lifecycle} /></Detail><Detail label="创建时间">{formatDate(user.data.created_at)}</Detail><Detail label="更新时间">{formatDate(user.data.updated_at)}</Detail></DetailGrid> : null}
          </PageCard>
        ) : null}
        {tab === "security" ? (
          <PageCard>
            <SectionHeader title="登录安全" action={canWrite ? <div className="flex flex-wrap gap-2"><Button size="sm" variant="secondary" onPress={() => setPasswordOpen(true)}><KeyRound className="size-4" />{t("重置密码")}</Button><Button isDisabled={!mfa.data?.enabled} size="sm" variant="secondary" onPress={() => setRecoveryOpen(true)}>{t("重置恢复代码")}</Button></div> : undefined} />
            <StatePanel loading={mfa.loading} error={mfa.error} onRetry={mfa.reload} />
            {mfa.data ? <DetailGrid><Detail label="MFA"><Status value={mfa.data.enabled ? "enabled" : "disabled"} /></Detail><Detail label="可用恢复代码">{mfa.data.remaining_recovery_codes}</Detail></DetailGrid> : null}
            {recoveryCodes.length ? <div className="px-4 pb-4"><Alert status="warning"><Alert.Content><Alert.Title>{t("恢复代码仅显示一次")}</Alert.Title><Alert.Description><div className="mt-2 grid gap-1 font-mono text-xs">{recoveryCodes.map((code) => <span key={code}>{code}</span>)}</div></Alert.Description></Alert.Content><Button size="sm" variant="ghost" onPress={() => setRecoveryCodes([])}>{t("已保存")}</Button></Alert></div> : null}
          </PageCard>
        ) : null}
        {tab === "notifications" ? <MailPreferenceCard canWrite={canWrite} path={"/api/v1/users/" + encodeURIComponent(userID) + "/notifications"} /> : null}
        {tab === "groups" ? (
          <PageCard>
            <SectionHeader title="用户组" />
            <StatePanel loading={groups.loading} error={groups.error} empty={!groups.loading && !groups.data?.items.length ? "未加入用户组" : undefined} onRetry={groups.reload} />
            {groups.data?.items.length ? <DataTable label="用户组"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("更新时间")}</Table.Column></Table.Header><Table.Body>{groups.data.items.map((group) => <Table.Row key={group.id} href={adminPath(groupMembersPath(group.id))}><Table.Cell>{group.name}</Table.Cell><Table.Cell><Status value={group.lifecycle} /></Table.Cell><Table.Cell>{formatDate(group.updated_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
            <PageContinuation hasMore={Boolean(groups.data?.next_cursor)} loading={groups.loadingMore} onLoad={groups.loadMore} />
          </PageCard>
        ) : null}
        {tab === "servers" ? (
          <PageCard>
            <SectionHeader title="实例" action={canWrite ? <Button size="sm" variant="secondary" onPress={() => setAssignmentOpen(true)}><UserPlus className="size-4" />{t("变更归属")}</Button> : undefined} />
            {assignmentChanged ? <div className="px-4 pb-4"><Alert status="success"><Alert.Content><Alert.Description>{t("实例归属已变更。")}</Alert.Description></Alert.Content><Button size="sm" variant="ghost" onPress={() => setAssignmentChanged(false)}>{t("关闭")}</Button></Alert></div> : null}
            <StatePanel loading={assignedServers.loading} error={assignedServers.error} empty={!assignedServers.loading && !assignedServers.data?.items.length ? "暂无实例" : undefined} onRetry={assignedServers.reload} />
            {assignedServers.data?.items.length ? <DataTable label="用户实例"><Table.Header><Table.Column isRowHeader>{t("实例")}</Table.Column><Table.Column>{t("类型")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("宿主机")}</Table.Column></Table.Header><Table.Body>{assignedServers.data.items.map((item) => <Table.Row key={item.server.id} href={adminPath(serverPath(item.server.id))}><Table.Cell>{item.server.name}</Table.Cell><Table.Cell>{t(item.server.kind ?? "-")}</Table.Cell><Table.Cell><Status value={item.power_state} /></Table.Cell><Table.Cell>{item.host_name || "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
            <PageContinuation hasMore={Boolean(assignedServers.data?.next_cursor)} loading={assignedServers.loadingMore} onLoad={assignedServers.loadMore} />
          </PageCard>
        ) : null}
      </WorkspaceTabs>

      <ActionDialog open={profileOpen} title="编辑资料" error={mutation.error} pending={mutation.pending} confirmDisabled={!email.trim() || !lastName.trim() || !firstName.trim()} confirmLabel="保存资料" onClose={() => { setProfileOpen(false); mutation.setError(null); }} onSubmit={submitProfile}><Field label="邮箱" value={email} type="email" required onChange={setEmail} /><div className="grid gap-3 sm:grid-cols-2"><Field label="姓" value={lastName} required onChange={setLastName} /><Field label="名" value={firstName} required onChange={setFirstName} /></div></ActionDialog>
      <ActionDialog open={roleOpen} title="账户角色" description="保存后，现有会话和 API 令牌立即失效。" error={mutation.error} pending={mutation.pending} confirmLabel="更新角色" onClose={() => { setRoleOpen(false); mutation.setError(null); }} onSubmit={submitRole}><SelectField aria-label="角色" value={role} onValueChange={(value) => setRole(value as User["role"])}><SelectOption value="user">{t("user")}</SelectOption><SelectOption value="viewer">{t("viewer")}</SelectOption><SelectOption value="support">{t("support")}</SelectOption><SelectOption value="operator">{t("operator")}</SelectOption><SelectOption value="administrator">{t("administrator")}</SelectOption></SelectField></ActionDialog>
      <ActionDialog open={lifecycleOpen} title="账户状态" description="暂停账户会禁止登录。关闭前须转移实例并结算用量。" error={mutation.error} pending={mutation.pending} destructive={lifecycle === "closed"} confirmLabel="更新状态" onClose={() => { setLifecycleOpen(false); mutation.setError(null); }} onSubmit={submitLifecycle}><SelectField aria-label="账户状态" value={lifecycle} onValueChange={setLifecycle}><SelectOption value="active">{t("active")}</SelectOption><SelectOption value="suspended">{t("suspended")}</SelectOption><SelectOption value="closed">{t("closed")}</SelectOption></SelectField></ActionDialog>
      <ActionDialog open={passwordOpen} title="重置密码" description="保存后，现有会话和 API 令牌立即失效。" error={mutation.error} pending={mutation.pending} destructive confirmDisabled={!password} confirmLabel="重置密码" onClose={() => { setPasswordOpen(false); setPassword(""); mutation.setError(null); }} onSubmit={resetPassword}><Field label="新密码" value={password} type="password" required onChange={setPassword} /></ActionDialog>
      <ActionDialog open={recoveryOpen} title="重置恢复代码" description="旧代码立即失效，新代码仅显示一次。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="生成恢复代码" onClose={() => { setRecoveryOpen(false); mutation.setError(null); }} onSubmit={replaceRecovery} />
      <ActionDialog open={assignmentOpen} title="变更实例归属" error={mutation.error || serverOptions.error} pending={mutation.pending} confirmDisabled={!canTransfer} confirmLabel="立即转移" onClose={() => { setAssignmentOpen(false); setServerID(""); setServerSearch(""); setReason(""); mutation.setError(null); }} onSubmit={submitAssignment}>
        <Field label="搜索实例" value={serverSearch} onChange={setServerSearch} />
        <SelectField aria-label="实例" placeholder="选择实例" value={assignmentServerID} onValueChange={setServerID}>{assignmentOptions.map((item) => <SelectOption key={item.id} value={item.id}>{item.name} · {item.owner_name}</SelectOption>)}</SelectField>
        <Field label="原因" value={reason} required onChange={setReason} />
      </ActionDialog>
      <ActionDialog open={impersonationOpen && canImpersonateUser} title="模拟登录" description={user.data?.email} error={mutation.error} pending={false} confirmLabel="在新标签页打开" onClose={() => { setImpersonationOpen(false); mutation.setError(null); }} onSubmit={(event) => { event.preventDefault(); startImpersonation(); }} />
    </div>
  );
}

export function PlansView({ principal, selectedID }: { principal: Principal; selectedID?: string }) {
  const canWrite = principal.role === "administrator" || principal.role === "operator";
  return selectedID ? <PlanDetail planID={selectedID} canWrite={canWrite} /> : <PlansList canWrite={canWrite} />;
}

function PlansList({ canWrite }: { canWrite: boolean }) {
  const { t } = useI18n();
  const [search, setSearch] = useState("");
  const query = usePageAPI<Plan>("/api/v1/plans?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t), 30_000);
  const mutation = useMutation();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const items = query.data?.items ?? [];
  const create = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ plan: Plan }>("/api/v1/plans", { method: "POST", body: { name } });
    if (result) { setOpen(false); setName(""); query.reload(); }
  };
  return <PageCard><PageToolbar search={search} searchLabel="搜索套餐" onSearch={setSearch} onRefresh={query.reload} onAction={canWrite ? () => setOpen(true) : undefined} actionLabel={canWrite ? "创建套餐" : undefined} /><StatePanel loading={query.loading} error={query.error} empty={!query.loading && items.length === 0 ? "暂无套餐" : undefined} onRetry={query.reload} />{items.length ? <DataTable label="套餐"><Table.Header><Table.Column isRowHeader>{t("套餐")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("更新时间")}</Table.Column></Table.Header><Table.Body>{items.map((plan) => <Table.Row key={plan.id} href={adminPath("/plans/" + encodeURIComponent(plan.id))}><Table.Cell><span className="font-medium">{plan.name}</span></Table.Cell><Table.Cell><Status value={plan.lifecycle} /></Table.Cell><Table.Cell>{formatDate(plan.updated_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(query.data?.next_cursor)} loading={query.loadingMore} onLoad={query.loadMore} /><ActionDialog open={open} title="创建套餐" error={mutation.error} pending={mutation.pending} confirmDisabled={!name.trim()} confirmLabel="创建套餐" onClose={() => { setOpen(false); setName(""); mutation.setError(null); }} onSubmit={create}><Field label="名称" value={name} required onChange={setName} /></ActionDialog></PageCard>;
}

function PlanDetail({ planID, canWrite }: { planID: string; canWrite: boolean }) {
  const { t } = useI18n();
  const [tab, selectTab] = useWorkspaceTab("virtoka.plan.tab", planTabs, "configuration");
  const planPath = "/api/v1/plans/" + encodeURIComponent(planID);
  const plan = useAPI<Plan>(planPath);

  return (
    <div className="grid min-w-0 gap-3">
      <PageCard>
        <SectionHeader title={plan.data?.name ?? "套餐详情"} action={plan.data ? <Status value={plan.data.lifecycle} /> : undefined} />
        <StatePanel loading={plan.loading} error={plan.error} onRetry={plan.reload} />
        {plan.data ? <div className="px-4 pb-4 text-xs text-muted">{t("更新于 {date}", { date: formatDate(plan.data.updated_at) })}</div> : null}
      </PageCard>
      <WorkspaceTabs ariaLabel={t("套餐管理")} items={[{ id: "configuration", label: t("配置") }, { id: "revisions", label: t("已发布版本") }]} selectedKey={tab} onSelectionChange={selectTab}>
        {tab === "configuration"
          ? <PlanConfiguration key={planID} planPath={planPath} canWrite={canWrite} />
          : <PlanRevisions key={planID} planPath={planPath} canWrite={canWrite} />}
      </WorkspaceTabs>
    </div>
  );
}

function PlanConfiguration({ planPath, canWrite }: { planPath: string; canWrite: boolean }) {
  const { t } = useI18n();
  const draft = useAPI<PlanDraft>(planPath + "/draft");
  const [mediaSearch, setMediaSearch] = useState("");
  const installMedia = usePageAPI<CatalogImage>("/api/v1/catalog-images?kind=install_media&limit=200&" + listSearchParams(useDeferredValue(mediaSearch.trim()), t), 30_000);
  const systemImages = usePageAPI<CatalogImage>("/api/v1/catalog-images?kind=bootable&purpose=provisioning&limit=200", 30_000);
  const zones = usePageAPI<AvailabilityZone>("/api/v1/availability-zones?limit=200", 30_000);
  const mutation = useMutation();
  const [spec, setSpec] = useState<PlanSpec | null>(null);
  const [publishing, setPublishing] = useState(false);
  const specError = spec && planSpecError(spec);
  const draftSpec = draft.data?.spec;
  const media = installMedia.data?.items ?? [];
  const systemImageItems = systemImages.data?.items ?? [];
  const zoneItems = zones.data?.items ?? [];
  const optionsLoading = installMedia.loading || systemImages.loading || zones.loading;
  const optionsError = installMedia.error || systemImages.error || zones.error;

  const update = async (event: FormEvent) => {
    event.preventDefault();
    if (!draft.data || !spec || specError) return;
    const result = await mutation.run<{ draft: PlanDraft }>(planPath + "/draft", {
      method: "PATCH", body: { expected_revision: draft.data.revision, spec },
    });
    if (result) {
      draft.replaceData(result.draft);
      setSpec(null);
    }
  };

  const publish = async (event: FormEvent) => {
    event.preventDefault();
    if (!draft.data) return;
    if (await mutation.run<{ revision: PlanRevision }>(planPath + "/publish", {
      method: "POST", body: { expected_revision: draft.data.revision },
    })) {
      setPublishing(false);
    }
  };

  const retry = () => {
    draft.reload();
    installMedia.reload();
    systemImages.reload();
    zones.reload();
  };

  return (
    <>
      <PageCard>
        <SectionHeader title="套餐配置" action={canWrite && draftSpec ? <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" onPress={() => setSpec(structuredClone(draftSpec))}><Pencil className="size-4" />{t("编辑")}</Button>
          <Button size="sm" onPress={() => setPublishing(true)}><Check className="size-4" />{t("发布")}</Button>
        </div> : undefined} />
        <StatePanel loading={draft.loading || optionsLoading} error={draft.error || optionsError} onRetry={retry} />
        {draftSpec ? <PlanSpecSummary spec={draftSpec} images={media} systemImages={systemImageItems} zones={zoneItems} /> : null}
        <PageContinuation hasMore={Boolean(installMedia.data?.next_cursor)} loading={installMedia.loadingMore} label="加载更多 CD/DVD 镜像" onLoad={installMedia.loadMore} />
      </PageCard>
      <ActionDialog open={spec !== null} title="编辑套餐" error={mutation.error || optionsError} pending={mutation.pending} confirmDisabled={optionsLoading || Boolean(specError)} confirmLabel="保存草稿" dialogClassName="sm:max-w-2xl" onClose={() => { setSpec(null); mutation.setError(null); }} onSubmit={update}>
        {spec ? <PlanSpecEditor value={spec} images={media} systemImages={systemImageItems} zones={zoneItems} mediaSearch={mediaSearch} onMediaSearch={setMediaSearch} error={specError} onChange={setSpec} /> : null}
        <PageContinuation hasMore={Boolean(systemImages.data?.next_cursor)} loading={systemImages.loadingMore} label="加载更多系统镜像" onLoad={systemImages.loadMore} />
        <PageContinuation hasMore={Boolean(zones.data?.next_cursor)} loading={zones.loadingMore} label="加载更多可用区" onLoad={zones.loadMore} />
        <PageContinuation hasMore={Boolean(installMedia.data?.next_cursor)} loading={installMedia.loadingMore} label="加载更多 CD/DVD 镜像" onLoad={installMedia.loadMore} />
      </ActionDialog>
      <ActionDialog open={publishing} title="发布套餐" description="发布后该版本不可修改。" error={mutation.error} pending={mutation.pending} confirmLabel="发布版本" onClose={() => { setPublishing(false); mutation.setError(null); }} onSubmit={publish} />
    </>
  );
}

function PlanRevisions({ planPath, canWrite }: { planPath: string; canWrite: boolean }) {
  const { t } = useI18n();
  const revisions = usePageAPI<PlanRevision>(planPath + "/revisions?limit=200");
  const mutation = useMutation();
  const [retiring, setRetiring] = useState<PlanRevision | null>(null);
  const [reason, setReason] = useState("");
  const close = () => { setRetiring(null); setReason(""); mutation.setError(null); };

  const retire = async (event: FormEvent) => {
    event.preventDefault();
    if (!retiring) return;
    if (await mutation.run("/api/v1/plan-revisions/" + encodeURIComponent(retiring.id) + "/retire", { method: "POST", body: { reason } })) {
      close();
      revisions.reload();
    }
  };

  return (
    <PageCard>
      <SectionHeader title="已发布版本" />
      <StatePanel loading={revisions.loading} error={revisions.error} empty={!revisions.loading && !revisions.data?.items.length ? "暂无已发布版本" : undefined} onRetry={revisions.reload} />
      {revisions.data?.items.length ? <DataTable label="套餐版本">
        <Table.Header>
          <Table.Column isRowHeader>{t("版本")}</Table.Column><Table.Column>{t("资源")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("操作")}</Table.Column>
        </Table.Header>
        <Table.Body>{revisions.data.items.map((revision) => <Table.Row key={revision.id}>
          <Table.Cell>{t("版本 {number}", { number: revision.number })}</Table.Cell>
          <Table.Cell>{revision.spec.resources.vcpus} vCPU · {formatBytes(revision.spec.resources.memory_bytes)} · {formatBytes(revision.spec.resources.storage_bytes)} · {revision.spec.resources.nics} {t("网卡")}</Table.Cell>
          <Table.Cell><Status value={revision.retired_at ? "retired" : "active"} /></Table.Cell>
          <Table.Cell>{canWrite && !revision.retired_at ? <Button size="sm" variant="ghost" onPress={() => setRetiring(revision)}><Archive className="size-4" />{t("停用")}</Button> : "-"}</Table.Cell>
        </Table.Row>)}</Table.Body>
      </DataTable> : null}
      <PageContinuation hasMore={Boolean(revisions.data?.next_cursor)} loading={revisions.loadingMore} onLoad={revisions.loadMore} />
      <ActionDialog open={retiring !== null} title="停用套餐版本" description="现有实例继续使用该版本。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="停用版本" onClose={close} onSubmit={retire}>
        <Field label="原因" value={reason} required onChange={setReason} />
      </ActionDialog>
    </PageCard>
  );
}

function imageLabel(image: CatalogImage, t: Translate) {
  return image.subscription_id || image.name_conflict ? `${image.name} · ${imageSource(image, t)}` : image.name;
}

function PlanSpecSummary({ spec, images, systemImages, zones }: { spec: PlanSpec; images: CatalogImage[]; systemImages: CatalogImage[]; zones: AvailabilityZone[] }) {
  const { t } = useI18n();
  const enabled = Object.entries(spec.self_service).filter(([, value]) => value).map(([key]) => t(key === "firewall" ? "防火墙规则" : key));
  const mediaLabels = new Map(images.map((image) => [image.id, imageLabel(image, t)]));
  const systemLabels = new Map(systemImages.map((image) => [image.id, imageLabel(image, t)]));
  const media = spec.media.allowed_image_ids.map((id) => mediaLabels.get(id) ?? id);
  const systems = spec.system_images.allowed_image_ids.map((id) => systemLabels.get(id) ?? id);
  const zoneNames = spec.availability_zone_ids?.map((id) => { const zone = zones.find((item) => item.id === id); return zone ? zoneLabel(zone, t) : id; }) ?? [];
  const ingress = spec.qos.nic.ingress.average_bps ?? "0";
  const egress = spec.qos.nic.egress.average_bps ?? "0";
  const networks = spec.networks.map((network, index) => t("网卡 {number}：{ipv4}{ipv6}", {
    number: index + 1,
    ipv4: network.ipv4_24_units ? `${network.ipv4_24_units} × /24` : `${network.ipv4_addresses} ${t("个 IPv4")}`,
    ipv6: network.ipv6_prefix_length ? ` · IPv6 /${network.ipv6_prefix_length}${network.ipv6_optional ? t("（资源不足时跳过）") : ""}` : "",
  }));
  return <div className="grid gap-5 px-4 pb-4"><section><h3 className="mb-2 text-sm font-semibold">{t("资源")}</h3><DetailGrid><Detail label="vCPU">{spec.resources.vcpus}</Detail><Detail label="内存">{formatBytes(spec.resources.memory_bytes)}</Detail><Detail label="存储">{formatBytes(spec.resources.storage_bytes)}</Detail><Detail label="网卡">{spec.resources.nics}</Detail></DetailGrid></section><section><h3 className="mb-2 text-sm font-semibold">{t("IP 配额")}</h3><p className="text-sm leading-6 text-muted">{networks.join(" · ")}</p></section><section><h3 className="mb-2 text-sm font-semibold">{t("网络")}</h3><DetailGrid><Detail label="流量周期">{spec.traffic.cycle_months === 1 ? t("每月") : t("每 {count} 个月", { count: spec.traffic.cycle_months })}</Detail><Detail label="流量额度">{spec.traffic.included_bytes === "0" ? t("不限流量") : formatTrafficBytes(spec.traffic.included_bytes)}</Detail><Detail label="入站带宽">{ingress === "0" ? t("不限速") : formatBitsPerSecond(ingress)}</Detail><Detail label="出站带宽">{egress === "0" ? t("不限速") : formatBitsPerSecond(egress)}</Detail></DetailGrid></section><section><h3 className="mb-2 text-sm font-semibold">{t("允许安装的系统镜像")}</h3><p className="text-sm leading-6 text-muted">{systems.length ? systems.join(" · ") : t("无")}</p></section><section><h3 className="mb-2 text-sm font-semibold">{t("适用可用区")}</h3><p className="text-sm leading-6 text-muted">{zoneNames.length ? zoneNames.join(" · ") : t("全部可用区")}</p></section><section><h3 className="mb-2 text-sm font-semibold">CD/DVD</h3><p className="text-sm leading-6 text-muted">{media.length ? media.join(" · ") : t("无")}</p></section><section><h3 className="mb-2 text-sm font-semibold">{t("自助权限")}</h3><p className="text-sm leading-6 text-muted">{enabled.length ? enabled.join(" · ") : t("无")}</p></section></div>;
}

function PlanSpecEditor({ value, images, systemImages, zones, mediaSearch, onMediaSearch, error, onChange }: { value: PlanSpec; images: CatalogImage[]; systemImages: CatalogImage[]; zones: AvailabilityZone[]; mediaSearch: string; onMediaSearch: (value: string) => void; error: string | null; onChange: (value: PlanSpec) => void }) {
  const { t } = useI18n();
  const resources = value.resources;
  const setResources = <K extends keyof PlanSpec["resources"]>(key: K, next: PlanSpec["resources"][K]) => onChange({ ...value, resources: { ...resources, [key]: next } });
  const setNICs = (nics: number) => onChange({ ...value, resources: { ...resources, nics }, networks: resizeNICEntitlements(value.networks, nics) });
  const setPolicy = (key: keyof PlanSpec["self_service"], next: boolean) => {
    if (key === "media" && next && value.media.allowed_image_ids.length === 0) return;
    onChange({ ...value, self_service: { ...value.self_service, [key]: next } });
  };
  const selfService = Object.entries({ ...value.self_service, firewall: value.self_service.firewall ?? false }) as Array<[keyof PlanSpec["self_service"], boolean]>;
  return <div className="grid gap-5">{error ? <p className="rounded-lg bg-danger-soft px-3 py-2 text-sm text-danger-soft-foreground" role="alert">{t(error)}</p> : null}<section className="grid gap-3"><h3 className="text-sm font-semibold">{t("资源")}</h3><div className="grid gap-3 sm:grid-cols-3"><Field label="vCPU" type="number" value={String(resources.vcpus)} required onChange={(next) => setResources("vcpus", Number(next))} /><Field label="内存 GiB" type="number" value={formatScaledInteger(resources.memory_bytes, GiB)} required onChange={(next) => { const bytes = scaleDecimal(next, GiB); if (bytes !== null) setResources("memory_bytes", bytes); }} /><Field label="存储 GiB" type="number" value={formatScaledInteger(resources.storage_bytes, GiB)} required onChange={(next) => { const bytes = scaleDecimal(next, GiB); if (bytes !== null) setResources("storage_bytes", bytes); }} /></div></section><PlanNetworkPolicyEditor nics={resources.nics} networks={value.networks} traffic={value.traffic} value={value.qos.nic} onNICsChange={setNICs} onNetworksChange={(networks) => onChange({ ...value, networks })} onTrafficChange={(traffic) => onChange({ ...value, traffic })} onChange={(nic) => onChange({ ...value, qos: { ...value.qos, nic } })} /><PlanStoragePolicyEditor value={value.qos.block_io} onChange={(blockIO) => onChange({ ...value, qos: { ...value.qos, block_io: blockIO } })} /><PlanInstallationEditor value={value} images={systemImages} zones={zones} onChange={onChange} /><PlanMediaEditor value={value} images={images} search={mediaSearch} onSearch={onMediaSearch} onChange={onChange} /><section><h3 className="mb-2 text-sm font-semibold">{t("自助权限")}</h3><div className="grid gap-2 sm:grid-cols-2">{selfService.map(([key, enabled]) => <CheckField key={key} label={t(key === "firewall" ? "防火墙规则" : key)} checked={enabled} disabled={key === "media" && value.media.allowed_image_ids.length === 0} onChange={(next) => setPolicy(key, next)} />)}</div></section></div>;
}

function PlanInstallationEditor({ value, images, zones, onChange }: { value: PlanSpec; images: CatalogImage[]; zones: AvailabilityZone[]; onChange: (value: PlanSpec) => void }) {
  const { t } = useI18n();
  const [imageSearch, setImageSearch] = useState("");
  const [zoneSearch, setZoneSearch] = useState("");
  const allowed = value.system_images.allowed_image_ids;
  const zoneIDs = value.availability_zone_ids ?? [];
  const imageNames = new Set(images.map((image) => image.id));
  const zoneNames = new Set(zones.map((zone) => zone.id));
  const availableImages = images.filter((image) => (image.enabled && image.lifecycle === "active" || allowed.includes(image.id)) && imageLabel(image, t).toLocaleLowerCase().includes(imageSearch.trim().toLocaleLowerCase()));
  const availableZones = sortedZones(zones).filter((zone) => zoneLabel(zone, t).toLocaleLowerCase().includes(zoneSearch.trim().toLocaleLowerCase()));
  const toggleImage = (id: string, selected: boolean) => onChange({ ...value, system_images: { allowed_image_ids: (selected ? [...new Set([...allowed, id])] : allowed.filter((item) => item !== id)).sort() } });
  const toggleZone = (id: string, selected: boolean) => onChange({ ...value, availability_zone_ids: (selected ? [...new Set([...zoneIDs, id])] : zoneIDs.filter((item) => item !== id)).sort() });
  return <>
    <section className="grid gap-3">
      <h3 className="text-sm font-semibold">{t("允许安装的系统镜像")}</h3>
      <Field label="搜索系统镜像" value={imageSearch} onChange={setImageSearch} />
      <div className="max-h-56 overflow-y-auto rounded-xl border border-separator">
        {availableImages.map((image) => <div className="border-b border-separator p-3 last:border-b-0" key={image.id}><Checkbox isDisabled={!image.enabled && !allowed.includes(image.id)} isSelected={allowed.includes(image.id)} onChange={(selected) => toggleImage(image.id, selected)}><Checkbox.Content className="grid w-full grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span className="truncate">{imageLabel(image, t)}</span><Status value={image.enabled ? image.lifecycle : "disabled"} /></Checkbox.Content></Checkbox></div>)}
        {allowed.filter((id) => !imageNames.has(id) && id.toLocaleLowerCase().includes(imageSearch.trim().toLocaleLowerCase())).map((id) => <div className="border-b border-separator p-3 last:border-b-0" key={id}><CheckField label={id} checked onChange={(selected) => toggleImage(id, selected)} /></div>)}
        {!availableImages.length && !allowed.some((id) => !imageNames.has(id) && id.toLocaleLowerCase().includes(imageSearch.trim().toLocaleLowerCase())) ? <p className="p-4 text-sm text-muted">{t(imageSearch ? "没有匹配的系统镜像" : "暂无系统镜像")}</p> : null}
      </div>
    </section>
    <section className="grid gap-3">
      <h3 className="text-sm font-semibold">{t("适用可用区")}</h3>
      <p className="text-xs text-muted">{t("未选择时适用全部可用区。")}</p>
      <Field label="搜索可用区" value={zoneSearch} onChange={setZoneSearch} />
      <div className="max-h-48 overflow-y-auto rounded-xl border border-separator">
        {availableZones.map((zone) => <div className="border-b border-separator p-3 last:border-b-0" key={zone.id}><CheckField label={zoneLabel(zone, t)} checked={zoneIDs.includes(zone.id)} onChange={(selected) => toggleZone(zone.id, selected)} /></div>)}
        {zoneIDs.filter((id) => !zoneNames.has(id) && id.toLocaleLowerCase().includes(zoneSearch.trim().toLocaleLowerCase())).map((id) => <div className="border-b border-separator p-3 last:border-b-0" key={id}><CheckField label={id} checked onChange={(selected) => toggleZone(id, selected)} /></div>)}
        {!availableZones.length && !zoneIDs.some((id) => !zoneNames.has(id) && id.toLocaleLowerCase().includes(zoneSearch.trim().toLocaleLowerCase())) ? <p className="p-4 text-sm text-muted">{t(zoneSearch ? "没有匹配的可用区" : "暂无可用区")}</p> : null}
      </div>
    </section>
  </>;
}

function PlanMediaEditor({ value, images, search, onSearch, onChange }: { value: PlanSpec; images: CatalogImage[]; search: string; onSearch: (value: string) => void; onChange: (value: PlanSpec) => void }) {
  const { t } = useI18n();
  const allowed = value.media.allowed_image_ids;
  const items = useMemo(() => {
    return images
      .filter((image) => (image.lifecycle === "active" && image.enabled) || allowed.includes(image.id))
      .sort((left, right) => Number(allowed.includes(right.id)) - Number(allowed.includes(left.id)) || left.name.localeCompare(right.name));
  }, [allowed, images]);
  const toggle = (id: string, selected: boolean) => {
    const allowedImageIDs = selected
      ? allowed.includes(id) ? [...allowed] : [...allowed, id]
      : allowed.filter((imageID) => imageID !== id);
    allowedImageIDs.sort();
    onChange({
      ...value,
      media: { allowed_image_ids: allowedImageIDs },
      self_service: allowedImageIDs.length ? value.self_service : { ...value.self_service, media: false },
    });
  };
  return <section className="grid gap-3"><h3 className="text-sm font-semibold">CD/DVD</h3><Field label="搜索 CD/DVD" value={search} onChange={onSearch} /><div className="max-h-56 overflow-y-auto rounded-xl border border-separator">{items.length ? items.map((image) => <div className="border-b border-separator p-3 last:border-b-0" key={image.id}><Checkbox isDisabled={!image.enabled && !allowed.includes(image.id)} isSelected={allowed.includes(image.id)} onChange={(selected) => toggle(image.id, selected)}><Checkbox.Content className="grid w-full grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span className="truncate">{imageLabel(image, t)}</span><Status value={image.enabled ? image.lifecycle : "disabled"} /></Checkbox.Content></Checkbox></div>) : <p className="p-4 text-sm text-muted">{t("暂无 CD/DVD 镜像")}</p>}</div></section>;
}

function PlanStoragePolicyEditor({ value, onChange }: { value: BlockIOPolicy; onChange: (value: BlockIOPolicy) => void }) {
  const { t } = useI18n();
  const setBlockRate = (key: "read_bps" | "write_bps", raw: string) => { const bytes = scaleDecimal(raw, MiB); if (bytes !== null) onChange({ ...value, [key]: bytes }); };
  const setBlockIOPS = (key: "read_iops" | "write_iops", raw: string) => onChange({ ...value, [key]: Number(raw) });
  return <section className="grid gap-3"><h3 className="text-sm font-semibold">{t("存储性能")}</h3><div className="grid gap-3 sm:grid-cols-2"><Field label="读取 MiB/s" type="number" value={formatScaledInteger(value.read_bps ?? "0", MiB)} onChange={(raw) => setBlockRate("read_bps", raw)} /><Field label="写入 MiB/s" type="number" value={formatScaledInteger(value.write_bps ?? "0", MiB)} onChange={(raw) => setBlockRate("write_bps", raw)} /><Field label="读取 IOPS" type="number" value={String(value.read_iops ?? 0)} onChange={(raw) => setBlockIOPS("read_iops", raw)} /><Field label="写入 IOPS" type="number" value={String(value.write_iops ?? 0)} onChange={(raw) => setBlockIOPS("write_iops", raw)} /></div></section>;
}

function PlanNetworkPolicyEditor({ nics, networks, traffic, value, onNICsChange, onNetworksChange, onTrafficChange, onChange }: { nics: number; networks: PlanSpec["networks"]; traffic: PlanSpec["traffic"]; value: NICRatePolicy; onNICsChange: (value: number) => void; onNetworksChange: (value: PlanSpec["networks"]) => void; onTrafficChange: (value: PlanSpec["traffic"]) => void; onChange: (value: NICRatePolicy) => void }) {
  const { t } = useI18n();
  const setNICRate = (side: "ingress" | "egress", key: "average_bps" | "peak_bps" | "burst_bytes", raw: string, unit: bigint) => { const amount = scaleDecimal(raw, unit); if (amount === null) return; const updated = structuredClone(value); updated[side][key] = amount; onChange(updated); };
  const setNetwork = (index: number, patch: Partial<PlanSpec["networks"][number]>) => onNetworksChange(networks.map((network, current) => current === index ? { ...network, ...patch } : network));
  return <section className="grid gap-4"><h3 className="text-sm font-semibold">{t("网络")}</h3><div className="grid gap-3 sm:grid-cols-2"><Field label="网卡" type="number" value={String(nics)} required onChange={(raw) => onNICsChange(Number(raw))} /><Field label="队列数" type="number" value={String(value.queues ?? 0)} onChange={(raw) => onChange({ ...value, queues: Number(raw) })} /><Field label="流量周期（月）" type="number" value={String(traffic.cycle_months)} required onChange={(raw) => onTrafficChange({ ...traffic, cycle_months: Number(raw) })} /><Field label="流量额度 GB" type="number" step="any" value={formatScaledInteger(traffic.included_bytes, GB, 9)} required onChange={(raw) => { const included = scaleDecimal(raw, GB); if (included !== null) onTrafficChange({ ...traffic, included_bytes: included }); }} /></div><div className="grid gap-3"><h4 className="text-xs font-medium text-muted">{t("IP 配额")}</h4>{networks.map((network, index) => <div className="grid gap-3 rounded-xl border border-separator p-3 sm:grid-cols-2" key={index}><div className="sm:col-span-2 text-sm font-medium">{t("网卡 {number}", { number: index + 1 })}</div><Field label="IPv4 地址数" type="number" value={String(network.ipv4_addresses)} required onChange={(raw) => setNetwork(index, { ipv4_addresses: Number(raw), ipv4_24_units: undefined })} /><Field label="IPv4 /24 数量" type="number" value={String(network.ipv4_24_units ?? 0)} required onChange={(raw) => { const units = Number(raw); setNetwork(index, { ipv4_addresses: 0, ipv4_24_units: units || undefined }); }} /><Field label="IPv6 前缀长度（0 为不分配）" type="number" value={String(network.ipv6_prefix_length ?? 0)} required onChange={(raw) => { const length = Number(raw); setNetwork(index, { ipv6_prefix_length: length || undefined, ipv6_optional: length ? network.ipv6_optional : undefined }); }} /><div className="sm:col-span-2"><CheckField label={t("IPv6 资源不足时跳过分配")} checked={Boolean(network.ipv6_optional)} disabled={!network.ipv6_prefix_length} onChange={(ipv6Optional) => setNetwork(index, { ipv6_optional: ipv6Optional || undefined })} /></div></div>)}</div><div className="grid gap-4 sm:grid-cols-2"><RateLimitFields side="ingress" value={value} onChange={setNICRate} /><RateLimitFields side="egress" value={value} onChange={setNICRate} /></div></section>;
}

function RateLimitFields({ side, value, onChange }: { side: "ingress" | "egress"; value: NICRatePolicy; onChange: (side: "ingress" | "egress", key: "average_bps" | "peak_bps" | "burst_bytes", raw: string, unit: bigint) => void }) {
  const { t } = useI18n();
  const direction = side === "ingress" ? "入站" : "出站";
  return <div className="grid gap-3"><h5 className="text-xs font-medium text-muted">{t("{direction}带宽", { direction: t(direction) })}</h5><Field label="平均 Mbps" type="number" value={formatScaledInteger(value[side].average_bps ?? "0", 1_000_000n)} onChange={(raw) => onChange(side, "average_bps", raw, 1_000_000n)} /><Field label="峰值 Mbps" type="number" value={formatScaledInteger(value[side].peak_bps ?? "0", 1_000_000n)} onChange={(raw) => onChange(side, "peak_bps", raw, 1_000_000n)} /><Field label="突发 MiB" type="number" value={formatScaledInteger(value[side].burst_bytes ?? "0", MiB)} onChange={(raw) => onChange(side, "burst_bytes", raw, MiB)} /></div>;
}

function CheckField({ label, checked, disabled = false, onChange }: { label: string; checked: boolean; disabled?: boolean; onChange: (value: boolean) => void }) {
  return <Checkbox isDisabled={disabled} isSelected={checked} onChange={onChange}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{label}</Checkbox.Content></Checkbox>;
}

function planSpecError(spec: PlanSpec) {
  if (!Number.isInteger(spec.resources.nics) || spec.resources.nics < 1 || spec.resources.nics > 8) return "网卡数量必须为 1 至 8";
  if (spec.networks.length !== spec.resources.nics) return "IP 配额必须覆盖每张网卡";
  for (const network of spec.networks) {
    if (!Number.isInteger(network.ipv4_addresses) || network.ipv4_addresses < 0 || network.ipv4_addresses > 64) return "每张网卡最多分配 64 个 IPv4 地址";
    const units = network.ipv4_24_units ?? 0;
    if (!Number.isInteger(units) || units < 0 || units > 4) return "每张网卡最多分配 4 个 /24";
    if (network.ipv4_addresses && units) return "IPv4 地址数与 /24 数量不能同时设置";
    const ipv6 = network.ipv6_prefix_length ?? 0;
    if (!Number.isInteger(ipv6) || ipv6 < 0 || ipv6 > 128) return "IPv6 前缀长度必须为 1 至 128，0 表示不分配";
    if (network.ipv6_optional && !ipv6) return "请先设置 IPv6 前缀长度";
  }
  if (!Number.isInteger(spec.traffic.cycle_months) || spec.traffic.cycle_months < 1 || spec.traffic.cycle_months > 12) return "流量周期必须为 1 至 12 个月";
  if (!/^(0|[1-9]\d*)$/.test(spec.traffic.included_bytes)) return "流量额度无效";
  return null;
}

function resizeNICEntitlements(current: PlanSpec["networks"], count: number): PlanSpec["networks"] {
  if (!Number.isInteger(count) || count < 0 || count > 8) return structuredClone(current);
  return Array.from({ length: count }, (_, index) => current[index] ? { ...current[index] } : { ipv4_addresses: 1 });
}
