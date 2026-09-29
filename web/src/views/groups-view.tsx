import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Label } from "@heroui/react/label";
import { SearchField } from "@heroui/react/search-field";
import { Surface } from "@heroui/react/surface";
import { Table } from "@heroui/react/table";
import { ChevronRight, Pencil, Plus, RefreshCw, ShieldCheck, Trash2, UserPlus, UsersRound } from "lucide-react";
import { useDeferredValue, useState, type FormEvent, type ReactNode } from "react";

import type { ServerSummary } from "../api/portal";
import type {
  Group,
  GroupDelegation,
  GroupInvitation,
  GroupMember,
  GroupMembership,
  GroupRole,
  Principal,
  Read,
  ServerDelegation,
} from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Field } from "../components/fields";
import { GroupCreateDialog } from "../components/group-create-dialog";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { SelectField, SelectOption } from "../components/select-field";
import {
  DataTable,
  Detail,
  DetailGrid,
  IconButton,
  PageCard,
  PageContinuation,
  PageToolbar,
  SectionHeader,
  StatePanel,
  Status,
  formatDate,
} from "../components/ui";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useGroupInvitations } from "../hooks/use-group-invitations";
import { useRouteQuery } from "../hooks/use-route-query";
import { listSearchParams, useI18n } from "../i18n";
import { groupMembersPath, serverPath, type RouteArea } from "../routes";

const delegatedActions = [
  "server.read",
  "server.addresses.read",
  "server.metrics.read",
  "server.usage.read",
  "server.console",
  "server.start",
  "server.shutdown",
  "server.power_off",
  "server.reboot",
  "server.reinstall",
  "server.media.mount",
  "server.media.eject",
  "backup.read",
  "backup.create",
  "backup.delete",
  "backup.schedule",
  "server.volume.create",
  "server.volume.grow",
  "server.volume.attach",
  "server.volume.delete",
  "server.nic.create",
  "server.nic.update",
  "server.nic.readdress",
  "server.nic.delete",
] as const;

type GroupDetailResponse = Read<"/api/v1/groups/{groupID}">;

export function GroupsView({ principal }: { principal: Principal }) {
  const { t } = useI18n();
  const area = useRouteArea();
  const path = useAreaPath();
  const [params, updateQuery] = useRouteQuery(path("/groups"));
  const search = params.get("q") ?? "";
  const groups = usePageAPI<Group>("/api/v1/groups?limit=200&" + listSearchParams(useDeferredValue(search.trim()), t));
  const userID = principalUserID(principal);
  const invitations = useGroupInvitations(area === "user" && Boolean(userID), groups.reload);
  const [createOpen, setCreateOpen] = useState(false);
  const visible = groups.data?.items ?? [];
  const createDialog = <GroupCreateDialog open={createOpen} onClose={() => setCreateOpen(false)} onCreated={groups.reload} />;
  const updateSearch = (value: string) => updateQuery({ q: value });

  if (area === "user") return <>
    <UserGroupsIndex
      groups={visible}
      groupsError={groups.error}
      groupsLoading={groups.loading}
      groupsLoadingMore={groups.loadingMore}
      groupsMore={Boolean(groups.data?.next_cursor)}
      invitations={invitations.data?.items ?? []}
      invitationsError={invitations.error}
      invitationsLoading={invitations.loading}
      invitationsLoadingMore={invitations.loadingMore}
      invitationsMore={Boolean(invitations.data?.next_cursor)}
      onLoadMoreInvitations={invitations.loadMore}
      pending={invitations.pending}
      search={search}
      onCreate={() => setCreateOpen(true)}
      onLoadMore={groups.loadMore}
      onRefresh={invitations.refresh}
      onRespond={invitations.respond}
      onSearch={updateSearch}
    />
    {createDialog}
  </>;

  return <>
    <PageCard>
      <PageToolbar search={search} searchLabel="搜索用户组" onSearch={updateSearch} onRefresh={groups.reload} onAction={principal.kind === "user" ? () => setCreateOpen(true) : undefined} actionLabel={principal.kind === "user" ? "创建用户组" : undefined} />
      <StatePanel loading={groups.loading} error={groups.error} empty={!groups.loading && visible.length === 0 ? "暂无用户组" : undefined} onRetry={groups.reload} />
      {visible.length ? <DataTable label="用户组清单" minWidth="min-w-[640px]">
        <Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column><Table.Column>{t("更新时间")}</Table.Column></Table.Header>
        <Table.Body>{visible.map((group) => <Table.Row key={group.id} href={path(groupMembersPath(group.id))}>
          <Table.Cell><div className="font-medium">{group.name}</div></Table.Cell>
          <Table.Cell><Status value={group.lifecycle} /></Table.Cell><Table.Cell>{formatDate(group.created_at)}</Table.Cell><Table.Cell>{formatDate(group.updated_at)}</Table.Cell>
        </Table.Row>)}</Table.Body>
      </DataTable> : null}
      <PageContinuation hasMore={Boolean(groups.data?.next_cursor)} loading={groups.loadingMore} onLoad={groups.loadMore} />
    </PageCard>
    {createDialog}
  </>;
}

function UserGroupsIndex({
  groups,
  groupsError,
  groupsLoading,
  groupsLoadingMore,
  groupsMore,
  invitations,
  invitationsError,
  invitationsLoading,
  invitationsLoadingMore,
  invitationsMore,
  onLoadMoreInvitations,
  pending,
  search,
  onCreate,
  onLoadMore,
  onRefresh,
  onRespond,
  onSearch,
}: {
  groups: Group[];
  groupsError: string | null;
  groupsLoading: boolean;
  groupsLoadingMore: boolean;
  groupsMore: boolean;
  invitations: GroupInvitation[];
  invitationsError: string | null;
  invitationsLoading: boolean;
  invitationsLoadingMore: boolean;
  invitationsMore: boolean;
  onLoadMoreInvitations: () => void;
  pending: boolean;
  search: string;
  onCreate: () => void;
  onLoadMore: () => void;
  onRefresh: () => void;
  onRespond: (invitation: GroupInvitation, accept: boolean) => Promise<void>;
  onSearch: (value: string) => void;
}) {
  const { t } = useI18n();
  const path = useAreaPath();
  return (
    <div className="grid min-w-0 gap-5">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-3">
        <SearchField className="w-full sm:w-80" name="group-search" value={search} onChange={onSearch}>
          <Label className="sr-only">{t("搜索用户组")}</Label>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input autoComplete="off" className="min-w-0" placeholder={t("搜索用户组") + "…"} spellCheck={false} />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        <div className="flex items-center gap-1">
          <Button size="sm" variant="ghost" onPress={onRefresh}><RefreshCw aria-hidden="true" className="size-4" />{t("刷新")}</Button>
          <Button size="sm" onPress={onCreate}><Plus aria-hidden="true" className="size-4" />{t("创建用户组")}</Button>
        </div>
      </div>

      {invitationsError ? <StatePanel loading={false} error={invitationsError} /> : null}
      {invitations.length ? (
        <section className="grid min-w-0 gap-2.5">
          <h2 className="px-1 text-sm font-semibold tracking-tight">{t("待处理邀请")}</h2>
          <Surface className="user-surface min-w-0 overflow-hidden rounded-2xl">
            <div className="divide-y divide-separator">
              {invitations.map((invitation) => (
                <div className="grid min-w-0 gap-3 px-5 py-4 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center" key={invitation.id}>
                  <div className="min-w-0"><p className="truncate text-sm font-semibold">{invitation.group_name}</p><p className="mt-1 text-xs text-muted">{t("到期时间")} · {formatDate(invitation.expires_at)}</p></div>
                  <div className="flex gap-2"><Button isDisabled={pending} size="sm" onPress={() => void onRespond(invitation, true)}>{t("接受")}</Button><Button isDisabled={pending} size="sm" variant="secondary" onPress={() => void onRespond(invitation, false)}>{t("拒绝")}</Button></div>
                </div>
              ))}
            </div>
          </Surface>
          <PageContinuation hasMore={invitationsMore} loading={invitationsLoadingMore} onLoad={onLoadMoreInvitations} />
        </section>
      ) : null}

      <StatePanel loading={groupsLoading || (invitationsLoading && groups.length === 0)} error={groupsError} empty={!groupsLoading && !groupsError && groups.length === 0 ? search.trim() ? "没有匹配的用户组" : "暂无用户组" : undefined} onRetry={onRefresh} />
      {groups.length ? (
        <Surface className="user-surface min-w-0 overflow-hidden rounded-2xl">
          <div className="divide-y divide-separator">
            {groups.map((group) => (
              <a aria-label={t("打开用户组 {name}", { name: group.name })} className="group grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-4 px-5 py-4 hover:bg-default focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-focus" href={path(groupMembersPath(group.id))} key={group.id}>
                <span className="min-w-0"><span className="flex min-w-0 flex-wrap items-center gap-2"><span className="truncate text-sm font-semibold">{group.name}</span><Status value={group.lifecycle} /></span><span className="mt-1 block text-xs text-muted">{t("更新于 {date}", { date: formatDate(group.updated_at) })}</span></span>
                <ChevronRight aria-hidden="true" className="size-4 text-muted group-hover:text-foreground" />
              </a>
            ))}
          </div>
        </Surface>
      ) : null}
      <PageContinuation hasMore={groupsMore} loading={groupsLoadingMore} onLoad={onLoadMore} />
    </div>
  );
}

export function GroupView({ id, tab, selectedServerID, principal }: {
  id: string;
  tab: "members" | "servers";
  selectedServerID?: string;
  principal: Principal;
}) {
  const { t } = useI18n();
  const area = useRouteArea();
  const detail = useAPI<GroupDetailResponse>("/api/v1/groups/" + encodeURIComponent(id));
  const members = usePageAPI<GroupMember>("/api/v1/groups/" + encodeURIComponent(id) + "/memberships?limit=200");
  const group = detail.data?.group ?? null;
  const current = detail.data?.membership;
  const canManage = group?.lifecycle === "active" && (current?.role === "owner" || current?.role === "admin");
  const canOwn = group?.lifecycle === "active" && current?.role === "owner";
  const canReadInvitations = principal.role === "administrator" || canManage;
  const invitations = usePageAPI<GroupInvitation>(tab === "members" && canReadInvitations ? "/api/v1/groups/" + encodeURIComponent(id) + "/invitations?limit=200" : null);
  const delegations = usePageAPI<GroupDelegation>(tab === "servers" ? "/api/v1/groups/" + encodeURIComponent(id) + "/delegations?" + (selectedServerID ? "server_id=" + encodeURIComponent(selectedServerID) + "&" : "") + "limit=200" : null, area === "user" ? 15_000 : 0);
  const mutation = useMutation();
  const reloadGroup = () => { detail.reload(); members.reload(); invitations.reload(); delegations.reload(); };

  return <div className="grid min-w-0 gap-4">
    <PageCard>
      <StatePanel loading={detail.loading || members.loading} error={detail.error || members.error} onRetry={() => { detail.reload(); members.reload(); }} />
      {group ? <>
        <SectionHeader headingLevel={area === "user" ? "h1" : "h2"} title={group.name} action={<Status value={group.lifecycle} />} />
        {area === "admin" ? <DetailGrid><Detail label="已加载成员">{members.data?.items.length ?? 0}</Detail><Detail label="创建时间">{formatDate(group.created_at)}</Detail><Detail label="更新时间">{formatDate(group.updated_at)}</Detail></DetailGrid> : null}
        {group.lifecycle === "owner_unavailable" ? <div className="px-4 pb-4"><Alert status="warning"><Alert.Content><Alert.Title>{t("所有者暂不可用")}</Alert.Title><Alert.Description>{t("已暂停邀请、角色调整和实例委派。现有授权有效。")}</Alert.Description></Alert.Content></Alert></div> : null}
        <GroupTabs id={id} current={tab} />
      </> : null}
    </PageCard>
    {tab === "members" ? <GroupMembersPanel
      group={group}
      members={members.data?.items ?? []}
      invitations={invitations.data?.items ?? []}
      current={current}
      principal={principal}
      canManage={canManage}
      canOwn={canOwn}
      loading={invitations.loading}
      error={invitations.error}
      pending={mutation.pending}
      mutation={mutation}
      membersContinuation={<PageContinuation hasMore={Boolean(members.data?.next_cursor)} loading={members.loadingMore} label="加载更多成员" onLoad={members.loadMore} />}
      invitationsContinuation={<PageContinuation hasMore={Boolean(invitations.data?.next_cursor)} loading={invitations.loadingMore} label="加载更多邀请" onLoad={invitations.loadMore} />}
      onChanged={reloadGroup}
    /> : null}
    {tab === "servers" ? <GroupServersPanel
      group={group}
      members={members.data?.items ?? []}
      delegations={delegations.data?.items ?? []}
      current={current}
      selectedServerID={selectedServerID}
      principal={principal}
      loading={delegations.loading}
      error={delegations.error}
      pending={mutation.pending}
      mutation={mutation}
      delegationsContinuation={<PageContinuation hasMore={Boolean(delegations.data?.next_cursor)} loading={delegations.loadingMore} label="加载更多委派" onLoad={delegations.loadMore} />}
      membersContinuation={<PageContinuation hasMore={Boolean(members.data?.next_cursor)} loading={members.loadingMore} label="加载更多成员" onLoad={members.loadMore} />}
      onChanged={reloadGroup}
    /> : null}
  </div>;
}

function GroupMembersPanel({ group, members, invitations, current, principal, canManage, canOwn, loading, error, pending, mutation, membersContinuation, invitationsContinuation, onChanged }: {
  group: Group | null;
  members: GroupMember[];
  invitations: GroupInvitation[];
  current?: GroupMembership;
  principal: Principal;
  canManage: boolean;
  canOwn: boolean;
  loading: boolean;
  error: string | null;
  pending: boolean;
  mutation: ReturnType<typeof useMutation>;
  membersContinuation: ReactNode;
  invitationsContinuation: ReactNode;
  onChanged: () => void;
}) {
  const { t } = useI18n();
  const area = useRouteArea();
  const [invitationDraft, setInvitationDraft] = useState<{
    email: string;
    expiresAt: string;
    submission?: { email: string; idempotencyKey: string };
  } | null>(null);
  const [roleTarget, setRoleTarget] = useState<GroupMember | null>(null);
  const [role, setRole] = useState<GroupRole>("member");
  const [removeTarget, setRemoveTarget] = useState<GroupMember | null>(null);
  const [reason, setReason] = useState("");
  const [renameOpen, setRenameOpen] = useState(false);
  const [name, setName] = useState("");
  const [closeOpen, setCloseOpen] = useState(false);
  const [restoreOpen, setRestoreOpen] = useState(false);
  const [restoreUserID, setRestoreUserID] = useState("");
  const invitationMutation = useMutation();

  const openInvitation = () => {
    setInvitationDraft({ email: "", expiresAt: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000).toISOString() });
    mutation.setError(null);
  };
  const closeInvitation = () => {
    setInvitationDraft(null);
    mutation.setError(null);
  };
  const invite = async (event: FormEvent) => {
    event.preventDefault();
    if (!group || !invitationDraft) return;
    const email = invitationDraft.email.trim();
    const previous = invitationDraft.submission;
    const submission = previous?.email === email ? previous : { email, idempotencyKey: crypto.randomUUID() };
    if (submission !== previous) setInvitationDraft({ ...invitationDraft, submission });
    const result = await mutation.run<{ invitation: GroupInvitation }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/invitations", {
      method: "POST",
      idempotencyKey: submission.idempotencyKey,
      body: { invitee_email: email, expires_at: invitationDraft.expiresAt },
    });
    if (result) { closeInvitation(); onChanged(); }
  };
  const changeRole = async (event: FormEvent) => {
    event.preventDefault();
    if (!group || !roleTarget) return;
    const result = await mutation.run<{ membership: GroupMembership }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/memberships/" + encodeURIComponent(roleTarget.membership.user_id) + "/role", {
      method: "POST", body: { expected_generation: roleTarget.membership.generation, role },
    });
    if (result) { setRoleTarget(null); onChanged(); }
  };
  const remove = async (event: FormEvent) => {
    event.preventDefault();
    if (!group || !removeTarget) return;
    const result = await mutation.run<{ membership: GroupMembership }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/memberships/" + encodeURIComponent(removeTarget.membership.user_id), {
      method: "DELETE", body: { expected_generation: removeTarget.membership.generation, reason: reason.trim() },
    });
    if (result) { setRemoveTarget(null); setReason(""); onChanged(); }
  };
  const rename = async (event: FormEvent) => {
    event.preventDefault();
    if (!group) return;
    const result = await mutation.run<{ group: Group }>("/api/v1/groups/" + encodeURIComponent(group.id), {
      method: "PATCH", body: { name: name.trim() },
    });
    if (result) { setRenameOpen(false); onChanged(); }
  };
  const close = async (event: FormEvent) => {
    event.preventDefault();
    if (!group) return;
    const result = await mutation.run<{ group: Group }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/close", {
      method: "POST", body: { reason: reason.trim() },
    });
    if (result) { setCloseOpen(false); setReason(""); onChanged(); }
  };
  const restore = async (event: FormEvent) => {
    event.preventDefault();
    if (!group) return;
    const result = await mutation.run<{ group: Group; membership: GroupMembership }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/owner-restore", {
      method: "POST", body: { user_id: restoreUserID },
    });
    if (result) { setRestoreOpen(false); setRestoreUserID(""); onChanged(); }
  };
  const revokeInvitation = async (invitation: GroupInvitation) => {
    if (!group) return;
    const result = await invitationMutation.run<{ invitation: GroupInvitation }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/invitations/" + encodeURIComponent(invitation.id), {
      method: "DELETE", body: { reason: "revoked_by_group" },
    });
    if (result) onChanged();
  };
  const canRemove = (member: GroupMember) => {
    if (!current || !group || group.lifecycle !== "active") return false;
    if (member.membership.user_id === current.user_id) return true;
    if (current.role === "owner") return true;
    return current.role === "admin" && member.membership.role === "member";
  };
  const memberActions = (member: GroupMember) => <div className="flex gap-2">
    {canOwn ? <IconButton label={t("修改组角色")} size="sm" variant="ghost" onPress={() => { setRole(member.membership.role); setRoleTarget(member); }}><Pencil className="size-4" /></IconButton> : null}
    {canRemove(member) ? <IconButton label={t(member.membership.user_id === current?.user_id ? "退出用户组" : "移除成员")} size="sm" variant="ghost" className="text-danger" onPress={() => { setReason(member.membership.user_id === current?.user_id ? "left_group" : "removed_by_group"); setRemoveTarget(member); }}><Trash2 className="size-4" /></IconButton> : null}
  </div>;

  return <PageCard>
    <SectionHeader title="成员" action={<div className="flex flex-wrap gap-2">
      {canManage ? <Button size="sm" onPress={openInvitation}><UserPlus className="size-4" />{t("邀请成员")}</Button> : null}
      {canOwn && group ? <Button size="sm" variant="secondary" onPress={() => { setName(group.name); setRenameOpen(true); }}><Pencil className="size-4" />{t("重命名")}</Button> : null}
      {principal.role === "administrator" && group?.lifecycle === "owner_unavailable" ? <Button size="sm" variant="secondary" onPress={() => setRestoreOpen(true)}><ShieldCheck className="size-4" />{t("恢复所有者")}</Button> : null}
    </div>} />
    <StatePanel loading={loading} error={error || invitationMutation.error} empty={!members.length ? "暂无成员" : undefined} />
    {members.length ? area === "user" ? <div className="divide-y divide-separator border-t border-separator">{members.map((member) => <article className="grid min-w-0 gap-3 px-4 py-3 sm:grid-cols-[minmax(0,1fr)_minmax(160px,.45fr)_auto] sm:items-center" key={member.membership.id}><div className="min-w-0"><h3 className="truncate text-sm font-medium">{member.last_name}</h3><p className="mt-1 text-xs text-muted">{t("加入于 {date}", { date: formatDate(member.membership.interval.effective_from) })}</p></div><div className="flex flex-wrap items-center gap-2 text-sm"><span>{t(member.membership.role)}</span><Status value={member.user_lifecycle} /></div>{memberActions(member)}</article>)}</div> : <DataTable label="用户组成员" minWidth="min-w-[720px]"><Table.Header><Table.Column isRowHeader>{t("用户")}</Table.Column><Table.Column>{t("组角色")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("加入时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{members.map((member) => <Table.Row key={member.membership.id}><Table.Cell><div className="font-medium">{member.last_name}</div></Table.Cell><Table.Cell>{t(member.membership.role)}</Table.Cell><Table.Cell><Status value={member.user_lifecycle} /></Table.Cell><Table.Cell>{formatDate(member.membership.interval.effective_from)}</Table.Cell><Table.Cell>{memberActions(member)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
    {membersContinuation}
    {invitations.length ? <><SectionHeader title="邀请记录" />{area === "user" ? <div className="divide-y divide-separator border-t border-separator">{invitations.map((invitation) => <div className="grid min-w-0 gap-3 px-4 py-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center" key={invitation.id}><div className="min-w-0"><p className="truncate text-sm font-medium">{invitation.invitee_email}</p><p className="mt-1 text-xs text-muted">{t("到期时间")} · {formatDate(invitation.expires_at)}</p></div><div className="flex items-center gap-2"><Status value={invitation.state} />{canManage && invitation.state === "pending" ? <Button isDisabled={invitationMutation.pending} size="sm" variant="danger-soft" onPress={() => void revokeInvitation(invitation)}>{t("撤销")}</Button> : null}</div></div>)}</div> : <DataTable label="用户组邀请记录" minWidth="min-w-[720px]"><Table.Header><Table.Column isRowHeader>{t("受邀邮箱")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("到期时间")}</Table.Column><Table.Column>{t("创建时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{invitations.map((invitation) => <Table.Row key={invitation.id}><Table.Cell>{invitation.invitee_email}</Table.Cell><Table.Cell><Status value={invitation.state} /></Table.Cell><Table.Cell>{formatDate(invitation.expires_at)}</Table.Cell><Table.Cell>{formatDate(invitation.created_at)}</Table.Cell><Table.Cell>{canManage && invitation.state === "pending" ? <Button isDisabled={invitationMutation.pending} size="sm" variant="danger-soft" onPress={() => void revokeInvitation(invitation)}>{t("撤销")}</Button> : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable>}</> : null}
    {invitationsContinuation}
    {canOwn ? <div className="border-t border-separator p-4"><Button size="sm" variant="danger-soft" onPress={() => { setReason(""); setCloseOpen(true); }}>{t("关闭用户组")}</Button></div> : null}
    <ActionDialog
      open={invitationDraft !== null}
      title="邀请成员"
      error={mutation.error}
      pending={pending}
      confirmDisabled={!invitationDraft?.email.trim()}
      confirmLabel="发送邀请"
      onClose={closeInvitation}
      onSubmit={invite}
    >
      {invitationDraft ? <Field label="已注册用户邮箱" type="email" value={invitationDraft.email} required onChange={(email) => setInvitationDraft({ ...invitationDraft, email })} /> : null}
    </ActionDialog>
    <ActionDialog open={roleTarget !== null} title="修改组角色" description="组角色仅适用于用户组。" error={mutation.error} pending={pending} confirmLabel="保存角色" onClose={() => { setRoleTarget(null); mutation.setError(null); }} onSubmit={changeRole}><SelectField aria-label="组角色" value={role} onValueChange={(value) => setRole(value as GroupRole)}><SelectOption value="owner">{t("所有者")}</SelectOption><SelectOption value="admin">{t("管理员")}</SelectOption><SelectOption value="member">{t("成员")}</SelectOption></SelectField></ActionDialog>
    <ActionDialog open={removeTarget !== null} title={removeTarget?.membership.user_id === current?.user_id ? "退出用户组" : "移除成员"} description="该成员的实例授权将立即失效。" error={mutation.error} pending={pending} destructive confirmDisabled={!reason.trim()} confirmLabel={removeTarget?.membership.user_id === current?.user_id ? "退出用户组" : "移除成员"} onClose={() => { setRemoveTarget(null); setReason(""); mutation.setError(null); }} onSubmit={remove}><Field label="原因" value={reason} required onChange={setReason} /></ActionDialog>
    <ActionDialog open={renameOpen} title="重命名用户组" error={mutation.error} pending={pending} confirmDisabled={!name.trim()} confirmLabel="保存名称" onClose={() => { setRenameOpen(false); mutation.setError(null); }} onSubmit={rename}><Field label="名称" value={name} required onChange={setName} /></ActionDialog>
    <ActionDialog open={closeOpen} title="关闭用户组" description="关闭后，所有成员资格和实例授权失效。" error={mutation.error} pending={pending} destructive confirmDisabled={!reason.trim()} confirmLabel="关闭用户组" onClose={() => { setCloseOpen(false); setReason(""); mutation.setError(null); }} onSubmit={close}><Field label="原因" value={reason} required onChange={setReason} /></ActionDialog>
    <ActionDialog open={restoreOpen} title="恢复用户组所有者" description="从有效成员中指定新所有者。" error={mutation.error} pending={pending} confirmDisabled={!restoreUserID} confirmLabel="恢复所有者" onClose={() => { setRestoreOpen(false); setRestoreUserID(""); mutation.setError(null); }} onSubmit={restore}><SelectField aria-label="新所有者" value={restoreUserID} onValueChange={setRestoreUserID}>{members.filter((member) => member.user_lifecycle === "active").map((member) => <SelectOption key={member.membership.id} value={member.membership.user_id}>{member.last_name}</SelectOption>)}</SelectField></ActionDialog>
  </PageCard>;
}

function GroupServersPanel({ group, members, delegations, current, selectedServerID, principal, loading, error, pending, mutation, delegationsContinuation, membersContinuation, onChanged }: {
  group: Group | null;
  members: GroupMember[];
  delegations: GroupDelegation[];
  current?: GroupMembership;
  selectedServerID?: string;
  principal: Principal;
  loading: boolean;
  error: string | null;
  pending: boolean;
  mutation: ReturnType<typeof useMutation>;
  delegationsContinuation: ReactNode;
  membersContinuation: ReactNode;
  onChanged: () => void;
}) {
  const { t } = useI18n();
  const area = useRouteArea();
  const path = useAreaPath();
  const userID = principalUserID(principal);
  const [editing, setEditing] = useState<GroupDelegation | null | undefined>(undefined);
  const [serverID, setServerID] = useState("");
  const [membershipID, setMembershipID] = useState("");
  const [actions, setActions] = useState<string[]>(["server.read"]);
  const [revoking, setRevoking] = useState<GroupDelegation | null>(null);
  const [reason, setReason] = useState("");
  const serverChoices = usePageAPI<{ server: Pick<ServerSummary[RouteArea]["server"], "id" | "name"> }>(editing === null && userID ? "/api/v1/servers?owner_id=" + encodeURIComponent(userID) + "&limit=200" : null, 15_000);
  const owned = serverChoices.data?.items ?? [];
  const eligibleMembers = members.filter((member) => member.membership.user_id !== userID && member.user_lifecycle === "active");
  const selectedMembership = editing ? editing.grantee_membership_id : eligibleMembers.find((member) => member.membership.id === membershipID)?.membership.id ?? "";
  const selected = selectedServerID ? delegations.filter((delegation) => delegation.server_id === selectedServerID) : [];
  const canDelegate = Boolean(group && group.lifecycle === "active" && current && userID);
  const openCreate = () => { setEditing(null); setServerID(""); setMembershipID(""); setActions(["server.read"]); mutation.setError(null); };
  const openEdit = (delegation: GroupDelegation) => { setEditing(delegation); setServerID(delegation.server_id); setActions(delegation.actions); mutation.setError(null); };
  const toggleAction = (action: string, selectedValue: boolean) => {
    if (action === "server.read") return;
    setActions((currentActions) => selectedValue ? [...new Set([...currentActions, action])].sort() : currentActions.filter((value) => value !== action));
  };
  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!group || !selectedMembership) return;
    const result = await mutation.run<{ delegation: ServerDelegation }>("/api/v1/groups/" + encodeURIComponent(group.id) + "/servers/" + encodeURIComponent(serverID) + "/delegations", {
      method: "PUT", body: { membership_id: selectedMembership, actions },
    });
    if (result) { setEditing(undefined); onChanged(); }
  };
  const revoke = async (event: FormEvent) => {
    event.preventDefault();
    if (!revoking) return;
    const result = await mutation.run<{ delegation: ServerDelegation }>("/api/v1/server-delegations/" + encodeURIComponent(revoking.id), {
      method: "DELETE", body: { expected_generation: revoking.generation, reason: reason.trim() },
    });
    if (result) { setRevoking(null); setReason(""); onChanged(); }
  };

  return <PageCard>
    <SectionHeader title={selectedServerID ? "实例委派详情" : "委派实例"} action={!selectedServerID && canDelegate && members.length > 1 ? <Button size="sm" onPress={openCreate}><Plus className="size-4" />{t("添加委派")}</Button> : undefined} />
    <StatePanel loading={loading} error={error} empty={!loading && !error && !delegations.length ? "暂无实例委派" : undefined} />
    {selectedServerID ? <DelegatedServerDetail customer={area === "user"} groupID={group?.id ?? ""} serverID={selectedServerID} delegations={selected} currentMembershipID={current?.id ?? ""} userID={userID} onEdit={openEdit} onRevoke={(delegation) => { setReason("revoked_by_owner"); setRevoking(delegation); }} /> : delegations.length ? area === "user" ? <div className="divide-y divide-separator border-t border-separator">{delegations.map((delegation) => {
      const mine = delegation.grantor_user_id === userID;
      return <article className="grid min-w-0 gap-3 px-4 py-3 sm:grid-cols-[minmax(0,1fr)_minmax(180px,.55fr)_auto] sm:items-center" key={delegation.id}><div className="min-w-0"><a className="truncate text-sm font-medium text-accent hover:underline" href={path(groupServerPath(delegation.group_id, delegation.server_id))}>{delegation.server_name}</a><p className="mt-1 text-xs text-muted">{t("生效于 {date}", { date: formatDate(delegation.interval.effective_from) })}</p></div><div className="min-w-0 text-sm"><p className="truncate">{delegation.grantee_name}</p><p className="mt-1 text-xs text-muted">{t("{count} 项权限", { count: delegation.actions.length })}</p></div>{mine ? <div className="flex gap-2"><IconButton label={t("编辑委派")} size="sm" variant="ghost" onPress={() => openEdit(delegation)}><Pencil className="size-4" /></IconButton><IconButton label={t("撤销委派")} size="sm" variant="ghost" className="text-danger" onPress={() => { setReason("revoked_by_owner"); setRevoking(delegation); }}><Trash2 className="size-4" /></IconButton></div> : null}</article>;
    })}</div> : <DataTable label="实例委派清单" minWidth="min-w-[860px]"><Table.Header><Table.Column isRowHeader>{t("实例")}</Table.Column><Table.Column>{t("受委派成员")}</Table.Column><Table.Column>{t("权限")}</Table.Column><Table.Column>{t("生效时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{delegations.map((delegation) => {
      const mine = delegation.grantor_user_id === userID;
      return <Table.Row key={delegation.id} href={path(groupServerPath(delegation.group_id, delegation.server_id))}><Table.Cell><div className="font-medium">{delegation.server_name}</div><div className="text-xs text-muted">{delegation.grantor_name}</div></Table.Cell><Table.Cell>{delegation.grantee_name}</Table.Cell><Table.Cell>{t("{count} 项", { count: delegation.actions.length })}</Table.Cell><Table.Cell>{formatDate(delegation.interval.effective_from)}</Table.Cell><Table.Cell>{mine ? <div className="flex gap-2"><IconButton label={t("编辑委派")} size="sm" variant="ghost" onPress={() => openEdit(delegation)}><Pencil className="size-4" /></IconButton><IconButton label={t("撤销委派")} size="sm" variant="ghost" className="text-danger" onPress={() => { setReason("revoked_by_owner"); setRevoking(delegation); }}><Trash2 className="size-4" /></IconButton></div> : "-"}</Table.Cell></Table.Row>;
    })}</Table.Body></DataTable> : null}
    {delegationsContinuation}
    <ActionDialog open={editing !== undefined} title={editing ? "编辑实例委派" : "添加实例委派"} error={mutation.error} pending={pending} dialogClassName="sm:max-w-2xl" confirmDisabled={!serverID || !selectedMembership || actions.length === 0} confirmLabel="保存委派" onClose={() => { setEditing(undefined); mutation.setError(null); }} onSubmit={save}>
      <SelectField aria-label="实例" isDisabled={Boolean(editing)} value={serverID} onValueChange={setServerID}>{editing ? <SelectOption value={editing.server_id}>{editing.server_name}</SelectOption> : owned.map((server) => <SelectOption key={server.server.id} value={server.server.id}>{server.server.name}</SelectOption>)}</SelectField>
      {editing === null ? <StatePanel loading={serverChoices.loading} error={serverChoices.error} empty={!serverChoices.loading && !serverChoices.error && !owned.length ? "暂无可委派实例" : undefined} onRetry={serverChoices.reload} /> : null}
      <SelectField aria-label="受委派成员" placeholder="选择受委派成员" isDisabled={Boolean(editing)} value={selectedMembership} onValueChange={setMembershipID}>{editing ? <SelectOption value={editing.grantee_membership_id}>{editing.grantee_name}</SelectOption> : eligibleMembers.map((member) => <SelectOption key={member.membership.id} value={member.membership.id}>{member.last_name}</SelectOption>)}</SelectField>
      {editing === null ? <PageContinuation hasMore={Boolean(serverChoices.data?.next_cursor)} loading={serverChoices.loadingMore} label="加载更多实例" onLoad={serverChoices.loadMore} /> : null}
      {editing === null ? membersContinuation : null}
      <div className="grid gap-2 sm:grid-cols-2">{delegatedActions.map((action) => <Checkbox key={action} isDisabled={action === "server.read"} isSelected={actions.includes(action)} onChange={(selectedValue) => toggleAction(action, selectedValue)}><Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(action)}</Checkbox.Content></Checkbox>)}</div>
    </ActionDialog>
    <ActionDialog open={revoking !== null} title="撤销实例委派" description="该成员的授权将立即失效。" error={mutation.error} pending={pending} destructive confirmDisabled={!reason.trim()} confirmLabel="撤销委派" onClose={() => { setRevoking(null); setReason(""); mutation.setError(null); }} onSubmit={revoke}><Field label="原因" value={reason} required onChange={setReason} /></ActionDialog>
  </PageCard>;
}

function DelegatedServerDetail({ customer, groupID, serverID, delegations, currentMembershipID, userID, onEdit, onRevoke }: {
  customer: boolean;
  groupID: string;
  serverID: string;
  delegations: GroupDelegation[];
  currentMembershipID: string;
  userID: string;
  onEdit: (delegation: GroupDelegation) => void;
  onRevoke: (delegation: GroupDelegation) => void;
}) {
  const { t } = useI18n();
  const path = useAreaPath();
  const delegation = delegations[0];
  const canOpen = delegations.length > 0 && (!customer || delegations.some((item) => item.grantor_user_id === userID || item.grantee_membership_id === currentMembershipID));
  return <div>
    <div className="flex flex-wrap items-center gap-2 border-b border-separator px-4 pb-3"><a className="text-sm text-accent" href={path(groupServersPath(groupID))}>← {t("返回委派清单")}</a>{canOpen ? <a className="ml-auto text-sm text-accent" href={path(serverPath(serverID))}>{t("打开实例")}</a> : null}</div>
    {delegation ? <DetailGrid><Detail label="实例">{delegation.server_name}</Detail>{!customer ? <Detail label="所有者">{delegation.grantor_name}</Detail> : null}<Detail label="已加载委派">{delegations.length}</Detail></DetailGrid> : null}
    {delegations.length ? customer ? <div className="divide-y divide-separator border-t border-separator">{delegations.map((item) => <article className="grid min-w-0 gap-3 px-4 py-3" key={item.id}><div className="flex min-w-0 flex-wrap items-center justify-between gap-2"><h3 className="truncate text-sm font-medium">{item.grantee_name}</h3><span className="text-xs text-muted">{formatDate(item.interval.effective_from)}</span></div><div className="flex flex-wrap gap-1">{item.actions.map((action) => <span key={action} className="rounded-md bg-surface-secondary px-2 py-1 text-xs">{t(action)}</span>)}</div>{item.grantor_user_id === userID ? <div className="flex gap-2"><Button size="sm" variant="secondary" onPress={() => onEdit(item)}>{t("编辑")}</Button><Button size="sm" variant="danger-soft" onPress={() => onRevoke(item)}>{t("撤销")}</Button></div> : null}</article>)}</div> : <DataTable label="实例委派详情" minWidth="min-w-[760px]"><Table.Header><Table.Column isRowHeader>{t("成员")}</Table.Column><Table.Column>{t("权限")}</Table.Column><Table.Column>{t("生效时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{delegations.map((item) => <Table.Row key={item.id}><Table.Cell>{item.grantee_name}</Table.Cell><Table.Cell><div className="flex max-w-2xl flex-wrap gap-1">{item.actions.map((action) => <span key={action} className="rounded-md bg-surface-secondary px-2 py-1 text-xs">{t(action)}</span>)}</div></Table.Cell><Table.Cell>{formatDate(item.interval.effective_from)}</Table.Cell><Table.Cell>{item.grantor_user_id === userID ? <div className="flex gap-2"><Button size="sm" variant="secondary" onPress={() => onEdit(item)}>{t("编辑")}</Button><Button size="sm" variant="danger-soft" onPress={() => onRevoke(item)}>{t("撤销")}</Button></div> : "-"}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
  </div>;
}

function GroupTabs({ id, current }: { id: string; current: "members" | "servers" }) {
  const { t } = useI18n();
  const path = useAreaPath();
  return <nav aria-label={t("用户组页面")} className="flex gap-2 border-t border-separator px-4 py-3"><a className={tabClass(current === "members")} href={path(groupMembersPath(id))}><UsersRound className="size-4" />{t("成员")}</a><a className={tabClass(current === "servers")} href={path(groupServersPath(id))}>{t("委派实例")}</a></nav>;
}

function tabClass(current: boolean) {
  return "inline-flex h-9 items-center gap-2 rounded-lg px-3 text-sm font-medium " + (current ? "bg-accent text-accent-foreground" : "text-muted hover:bg-default hover:text-foreground");
}

function principalUserID(principal: Principal) {
  if (principal.kind === "user") return principal.id;
  if (principal.kind === "api_token") return principal.owner_scope_id ?? "";
  return "";
}

function groupServersPath(id: string) { return "/groups/" + encodeURIComponent(id) + "/servers"; }
function groupServerPath(id: string, serverID: string) { return groupServersPath(id) + "/" + encodeURIComponent(serverID); }
