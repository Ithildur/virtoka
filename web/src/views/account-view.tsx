import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { Table } from "@heroui/react/table";
import { Check, KeyRound, Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";

import type { AccountProfile, APIToken, Group, MFAStatus, Principal, User, UserSSHKey } from "../api/types";
import { ActionDialog } from "../components/action-dialog";
import { Area, Field } from "../components/fields";
import { GroupCreateDialog } from "../components/group-create-dialog";
import { MailPreferenceCard } from "../components/mail-preference-card";
import { useAreaPath, useRouteArea } from "../components/route-area";
import { DataTable, Detail, DetailGrid, IconButton, PageCard, PageContinuation, SectionHeader, StatePanel, Status, formatDate } from "../components/ui";
import { WorkspaceTabs } from "../components/workspace-tabs";
import { useAPI, useMutation, usePageAPI } from "../hooks/use-api";
import { useGroupInvitations } from "../hooks/use-group-invitations";
import { useWorkspaceTab } from "../hooks/use-workspace-tab";
import { useI18n } from "../i18n";
import { leaveImpersonation, notifySessionChange } from "../lib/session";
import { groupMembersPath } from "../routes";

const accountTabs = ["profile", "security", "notifications", "groups", "tokens"] as const;

export function AccountView({ principal, onProfileSaved }: { principal: Principal; onProfileSaved: (user: User) => void }) {
  const { t } = useI18n();
  const area = useRouteArea();
  const path = useAreaPath();
  const [tab, selectTab] = useWorkspaceTab("virtoka.account.tab", accountTabs, "profile");
  const profile = useAPI<AccountProfile>(tab === "profile" || tab === "tokens" ? "/api/v1/auth/profile" : null);
  const mfa = useAPI<MFAStatus>(tab === "security" ? "/api/v1/users/" + encodeURIComponent(principal.id) + "/mfa" : null, 30_000);
  const sshKeys = useAPI<{ items: UserSSHKey[] }>(tab === "security" ? "/api/v1/auth/ssh-keys" : null);
  const groupsURL = area === "admin" ? "/api/v1/users/" + encodeURIComponent(principal.id) + "/groups?limit=200" : "/api/v1/groups?limit=200";
  const groups = usePageAPI<Group>(tab === "groups" ? groupsURL : null, 30_000);
  const invitations = useGroupInvitations(tab === "groups", groups.reload, 30_000);
  const tokens = usePageAPI<APIToken>(tab === "tokens" ? "/api/v1/auth/tokens?limit=200" : null);
  const mutation = useMutation();
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [groupOpen, setGroupOpen] = useState(false);
  const [tokenOpen, setTokenOpen] = useState(false);
  const [sshKeyOpen, setSSHKeyOpen] = useState(false);
  const [sshKeyName, setSSHKeyName] = useState("");
  const [sshPublicKey, setSSHPublicKey] = useState("");
  const [revokingSSHKey, setRevokingSSHKey] = useState<UserSSHKey | null>(null);
  const [revoking, setRevoking] = useState<APIToken | null>(null);
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [email, setEmail] = useState("");
  const [lastName, setLastName] = useState("");
  const [firstName, setFirstName] = useState("");
  const [tokenName, setTokenName] = useState("");
  const availableScopes = profile.data?.token_scopes;
  const [scopes, setScopes] = useState<string[]>([]);
  const [bearer, setBearer] = useState("");

  const changePassword = async (event: FormEvent) => {
    event.preventDefault();
    if (newPassword !== confirmPassword) { mutation.setError(t("两次输入的新密码不一致")); return; }
    const ok = await mutation.runVoid("/api/v1/auth/password", { method: "POST", body: { current_password: currentPassword, new_password: newPassword } });
    setCurrentPassword(""); setNewPassword(""); setConfirmPassword("");
    if (!ok) return;
    if (principal.impersonator_id) return leaveImpersonation();
    notifySessionChange();
    window.location.assign("/");
  };
  const openProfile = () => {
    if (!profile.data?.user) return;
    setEmail(profile.data.user.email);
    setLastName(profile.data.user.last_name);
    setFirstName(profile.data.user.first_name);
    setProfileOpen(true);
  };
  const changeProfile = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ user: User }>("/api/v1/auth/profile", { method: "PATCH", body: { email, last_name: lastName, first_name: firstName } });
    if (result) {
      profile.updateData(current => ({ ...current, user: result.user }));
      onProfileSaved(result.user);
      setProfileOpen(false);
    }
  };
  const createToken = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ bearer?: string }>("/api/v1/auth/tokens", { method: "POST", body: { name: tokenName, scopes } });
    if (result) { setBearer(result.bearer ?? ""); setTokenOpen(false); setTokenName(""); tokens.reload(); }
  };
  const revoke = async (event: FormEvent) => {
    event.preventDefault();
    if (!revoking) return;
    const ok = await mutation.runVoid("/api/v1/auth/tokens/" + encodeURIComponent(revoking.id), { method: "DELETE", body: {} });
    if (ok) { setRevoking(null); tokens.reload(); }
  };
  const createSSHKey = async (event: FormEvent) => {
    event.preventDefault();
    const result = await mutation.run<{ key: UserSSHKey }>("/api/v1/auth/ssh-keys", {
      method: "POST", body: { name: sshKeyName.trim(), public_key: sshPublicKey.trim() },
    });
    if (result) { setSSHKeyOpen(false); setSSHKeyName(""); setSSHPublicKey(""); sshKeys.reload(); }
  };
  const revokeSSHKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!revokingSSHKey) return;
    const ok = await mutation.runVoid("/api/v1/auth/ssh-keys/" + encodeURIComponent(revokingSSHKey.id), { method: "DELETE", body: {} });
    if (ok) { setRevokingSSHKey(null); sshKeys.reload(); }
  };
  const toggleScope = (scope: string, enabled: boolean) => setScopes((current) => enabled ? [...current, scope].sort() : current.filter((item) => item !== scope));
  const activeTokens = (tokens.data?.items ?? []).filter((token) => !token.revoked_at);

  return <div className="grid min-w-0 gap-3">
    <WorkspaceTabs ariaLabel={t("账户")} items={[{ id: "profile", label: t("资料") }, { id: "security", label: t("安全") }, { id: "notifications", label: t("邮件") }, { id: "groups", label: t("用户组") }, { id: "tokens", label: t("API 令牌") }]} selectedKey={tab} onSelectionChange={selectTab}>
      {tab === "profile" ? <PageCard><SectionHeader title="账户资料" action={<Button size="sm" variant="secondary" onPress={openProfile}>{t("编辑资料")}</Button>} /><StatePanel loading={profile.loading} error={profile.error} onRetry={profile.reload} />{profile.data?.user ? <DetailGrid><Detail label="邮箱">{profile.data.user.email}</Detail><Detail label="姓">{profile.data.user.last_name}</Detail><Detail label="名">{profile.data.user.first_name}</Detail><Detail label="角色">{t(profile.data.user.role)}</Detail><Detail label="状态"><Status value={profile.data.user.lifecycle} /></Detail><Detail label="更新时间">{formatDate(profile.data.user.updated_at)}</Detail></DetailGrid> : null}</PageCard> : null}
      {tab === "security" ? <div className="grid min-w-0 gap-3">
        <PageCard><SectionHeader title="登录安全" action={<Button size="sm" variant="secondary" onPress={() => setPasswordOpen(true)}><KeyRound className="size-4" />{t("修改密码")}</Button>} /><StatePanel loading={mfa.loading} error={mfa.error} onRetry={mfa.reload} />{mfa.data ? <DetailGrid><Detail label="MFA"><Status value={mfa.data.enabled ? "enabled" : "disabled"} /></Detail><Detail label="可用恢复代码">{mfa.data.remaining_recovery_codes}</Detail></DetailGrid> : null}</PageCard>
        <PageCard><SectionHeader title="实例 SSH 公钥" action={<Button isDisabled={(sshKeys.data?.items.length ?? 0) >= 10} size="sm" onPress={() => setSSHKeyOpen(true)}><Plus className="size-4" />{t("添加公钥")}</Button>} /><StatePanel loading={sshKeys.loading} error={sshKeys.error} empty={!sshKeys.loading && !sshKeys.data?.items.length ? "暂无 SSH 公钥" : undefined} onRetry={sshKeys.reload} />{sshKeys.data?.items.length ? <DataTable label="SSH 公钥"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("指纹")}</Table.Column><Table.Column>{t("添加时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{sshKeys.data.items.map((key) => <Table.Row key={key.id}><Table.Cell>{key.name}</Table.Cell><Table.Cell><code className="break-all text-xs">{key.fingerprint}</code></Table.Cell><Table.Cell>{formatDate(key.created_at)}</Table.Cell><Table.Cell><IconButton label={t("删除公钥")} size="sm" variant="danger-soft" onPress={() => setRevokingSSHKey(key)}><Trash2 className="size-4" /></IconButton></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}</PageCard>
      </div> : null}
      {tab === "notifications" ? <MailPreferenceCard path="/api/v1/auth/notifications" /> : null}
      {tab === "groups" ? <div className="grid min-w-0 gap-3">{invitations.data?.items.length ? <PageCard><SectionHeader title="待处理邀请" /><DataTable label="用户组邀请"><Table.Header><Table.Column isRowHeader>{t("用户组")}</Table.Column><Table.Column>{t("到期时间")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{invitations.data.items.map((invitation) => <Table.Row key={invitation.id}><Table.Cell>{invitation.group_name}</Table.Cell><Table.Cell>{formatDate(invitation.expires_at)}</Table.Cell><Table.Cell><div className="flex gap-2"><Button isDisabled={invitations.pending} size="sm" onPress={() => void invitations.respond(invitation, true)}>{t("接受")}</Button><Button isDisabled={invitations.pending} size="sm" variant="secondary" onPress={() => void invitations.respond(invitation, false)}>{t("拒绝")}</Button></div></Table.Cell></Table.Row>)}</Table.Body></DataTable><PageContinuation hasMore={Boolean(invitations.data?.next_cursor)} loading={invitations.loadingMore} onLoad={invitations.loadMore} /></PageCard> : null}<PageCard><SectionHeader title="用户组" action={<Button size="sm" onPress={() => setGroupOpen(true)}><Plus className="size-4" />{t("创建用户组")}</Button>} /><StatePanel loading={groups.loading || invitations.loading} error={groups.error || invitations.error} empty={!groups.loading && !groups.data?.items.length ? "暂无用户组" : undefined} onRetry={invitations.refresh} />{groups.data?.items.length ? <DataTable label="用户组"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("状态")}</Table.Column><Table.Column>{t("更新时间")}</Table.Column></Table.Header><Table.Body>{groups.data.items.map((group) => <Table.Row key={group.id} href={path(groupMembersPath(group.id))}><Table.Cell>{group.name}</Table.Cell><Table.Cell><Status value={group.lifecycle} /></Table.Cell><Table.Cell>{formatDate(group.updated_at)}</Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}<PageContinuation hasMore={Boolean(groups.data?.next_cursor)} loading={groups.loadingMore} onLoad={groups.loadMore} /></PageCard></div> : null}
      {tab === "tokens" ? <PageCard>
        <SectionHeader title="API 令牌" action={availableScopes?.length ? <Button size="sm" onPress={() => { setScopes([]); setTokenOpen(true); }}>{t("创建令牌")}</Button> : undefined} />
        {bearer ? <div className="px-4 pb-4"><Alert status="warning"><Alert.Content><Alert.Title>{t("令牌值仅显示一次")}</Alert.Title><Alert.Description><code className="mt-2 block break-all text-xs">{bearer}</code></Alert.Description></Alert.Content><Button size="sm" variant="ghost" onPress={() => setBearer("")}><Check className="size-4" />{t("已保存")}</Button></Alert></div> : null}
        <StatePanel loading={tokens.loading || profile.loading} error={profile.error ?? tokens.error} empty={activeTokens.length === 0 ? "暂无有效令牌" : undefined} onRetry={profile.error ? profile.reload : tokens.reload} />
        {activeTokens.length ? <DataTable label="API 令牌"><Table.Header><Table.Column isRowHeader>{t("名称")}</Table.Column><Table.Column>{t("前缀")}</Table.Column><Table.Column>{t("权限范围")}</Table.Column><Table.Column>{t("最后使用")}</Table.Column><Table.Column>{t("操作")}</Table.Column></Table.Header><Table.Body>{activeTokens.map((token) => <Table.Row key={token.id}><Table.Cell>{token.name}</Table.Cell><Table.Cell><code className="text-xs">{token.prefix}</code></Table.Cell><Table.Cell>{token.scopes.map((scope) => t(scope)).join(" · ")}</Table.Cell><Table.Cell>{token.last_used_at ? formatDate(token.last_used_at) : t("从未")}</Table.Cell><Table.Cell><IconButton label={t("撤销令牌")} size="sm" variant="danger-soft" onPress={() => setRevoking(token)}><Trash2 className="size-4" /></IconButton></Table.Cell></Table.Row>)}</Table.Body></DataTable> : null}
        <PageContinuation hasMore={Boolean(tokens.data?.next_cursor)} loading={tokens.loadingMore} onLoad={tokens.loadMore} />
      </PageCard> : null}
    </WorkspaceTabs>
    <ActionDialog open={passwordOpen} title="修改密码" description="保存后，当前会话和 API 令牌立即失效。" error={mutation.error} pending={mutation.pending} confirmDisabled={!currentPassword || !newPassword || !confirmPassword} confirmLabel="更新并退出" onClose={() => { setPasswordOpen(false); setCurrentPassword(""); setNewPassword(""); setConfirmPassword(""); mutation.setError(null); }} onSubmit={changePassword}><Field label="当前密码" value={currentPassword} type="password" required onChange={setCurrentPassword} /><Field label="新密码" value={newPassword} type="password" required onChange={setNewPassword} /><Field label="确认新密码" value={confirmPassword} type="password" required onChange={setConfirmPassword} /></ActionDialog>
    <ActionDialog open={sshKeyOpen} title="添加实例 SSH 公钥" error={mutation.error} pending={mutation.pending} confirmDisabled={!sshKeyName.trim() || !sshPublicKey.trim()} confirmLabel="添加公钥" onClose={() => { setSSHKeyOpen(false); setSSHKeyName(""); setSSHPublicKey(""); mutation.setError(null); }} onSubmit={createSSHKey}><Field label="名称" value={sshKeyName} required onChange={setSSHKeyName} /><Area label="OpenSSH 公钥" value={sshPublicKey} required onChange={setSSHPublicKey} /></ActionDialog>
    <ActionDialog open={revokingSSHKey !== null} title="删除 SSH 公钥" description="已提交的任务仍使用原公钥。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="删除公钥" onClose={() => { setRevokingSSHKey(null); mutation.setError(null); }} onSubmit={revokeSSHKey}><span className="text-sm">{revokingSSHKey?.name}</span></ActionDialog>
    <ActionDialog open={profileOpen} title="编辑资料" error={mutation.error} pending={mutation.pending} confirmDisabled={!email.trim() || !lastName.trim() || !firstName.trim()} confirmLabel="保存资料" onClose={() => { setProfileOpen(false); mutation.setError(null); }} onSubmit={changeProfile}><Field label="邮箱" value={email} type="email" required onChange={setEmail} /><div className="grid gap-3 sm:grid-cols-2"><Field label="姓" value={lastName} required onChange={setLastName} /><Field label="名" value={firstName} required onChange={setFirstName} /></div></ActionDialog>
    <GroupCreateDialog open={groupOpen} onClose={() => setGroupOpen(false)} onCreated={groups.reload} />
    {availableScopes?.length ? <ActionDialog open={tokenOpen} title="创建 API 令牌" description="令牌值仅显示一次。" error={mutation.error} pending={mutation.pending} confirmDisabled={!tokenName.trim() || scopes.length === 0} confirmLabel="创建令牌" onClose={() => { setTokenOpen(false); setTokenName(""); setScopes([]); mutation.setError(null); }} onSubmit={createToken}>
      <Field label="名称" value={tokenName} required onChange={setTokenName} />
      <fieldset className="min-w-0">
        <legend className="text-sm font-medium">{t("权限范围")}</legend>
        <Checkbox className="my-2" isIndeterminate={scopes.length > 0 && scopes.length < availableScopes.length} isSelected={scopes.length === availableScopes.length} onChange={() => setScopes(scopes.length === availableScopes.length ? [] : availableScopes)}>
          <Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t("全选")}</Checkbox.Content>
        </Checkbox>
        <div className="grid gap-2 sm:grid-cols-2">
          {availableScopes.map((scope) => <Checkbox key={scope} isSelected={scopes.includes(scope)} onChange={(enabled) => toggleScope(scope, enabled)}>
            <Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{t(scope)}</Checkbox.Content>
          </Checkbox>)}
        </div>
      </fieldset>
    </ActionDialog> : null}
    <ActionDialog open={revoking !== null} title="撤销 API 令牌" description="令牌将立即失效。" error={mutation.error} pending={mutation.pending} destructive confirmLabel="撤销令牌" onClose={() => { setRevoking(null); mutation.setError(null); }} onSubmit={revoke}><span className="text-sm">{revoking?.name}</span></ActionDialog>
  </div>;
}
