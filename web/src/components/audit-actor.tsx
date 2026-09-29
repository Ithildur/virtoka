import type { AuditEvent } from "../api/types";
import { useI18n } from "../i18n";

export function AuditActor({ event }: { event: AuditEvent }) {
  const { t } = useI18n();
  return <>
    <div>{event.actor_display_name || t(event.actor.kind)}</div>
    {event.actor_email ? <div className="text-xs text-muted">{event.actor_email}</div> : null}
    {event.impersonated_user_id ? <div className="text-xs">{t("模拟登录 {user}", { user: event.impersonated_user_name || event.impersonated_user_id })}</div> : null}
  </>;
}
