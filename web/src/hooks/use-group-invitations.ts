import type { GroupInvitation } from "../api/types";
import { useMutation, usePageAPI } from "./use-api";

export function useGroupInvitations(enabled: boolean, reloadGroups: () => void, refreshMilliseconds = 0) {
  const { reload, ...query } = usePageAPI<GroupInvitation>(enabled ? "/api/v1/group-invitations?limit=200" : null, refreshMilliseconds);
  const mutation = useMutation();

  const refresh = () => {
    reloadGroups();
    reload();
  };
  const respond = async (invitation: GroupInvitation, accept: boolean) => {
    const result = await mutation.run(`/api/v1/group-invitations/${encodeURIComponent(invitation.id)}/response`, {
      method: "POST", body: { accept },
    });
    if (result) refresh();
  };

  return { ...query, error: query.error || mutation.error, pending: mutation.pending, refresh, respond };
}
