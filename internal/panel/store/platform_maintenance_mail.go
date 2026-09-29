package store

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

func withMaintenanceTemplates(result map[string]map[string]builtinMailTemplate) map[string]map[string]builtinMailTemplate {
	for _, event := range []struct{ kind, zh, en string }{
		{"published", "计划维护通知", "Scheduled maintenance"},
		{"updated", "维护更新", "Maintenance update"},
		{"completed", "维护完成", "Maintenance completed"},
		{"cancelled", "维护取消", "Maintenance cancelled"},
		{"released", "维护影响解除", "Maintenance no longer affects your service"},
	} {
		variables := []string{"recipient_name", "title", "content", "impact", "starts_at", "ends_at", "server_names", "server_count"}
		result["maintenance."+event.kind] = map[string]builtinMailTemplate{
			"zh-CN": {Name: event.zh, Subject: event.zh + "：{{.title}}", Body: "{{.recipient_name}}，\n\n{{.title}}\n{{.content}}\n\n预期影响：{{.impact}}\n预计开始：{{.starts_at}}\n预计结束：{{.ends_at}}\n\n当前相关实例（共 {{.server_count}} 台，列出前 50 台）：\n{{.server_names}}\n\n登录实例管理页面查看当前维护状态。", Version: 1, Required: true, Variables: variables},
			"en-US": {Name: event.en, Subject: event.en + ": {{.title}}", Body: "{{.recipient_name}},\n\n{{.title}}\n{{.content}}\n\nExpected impact: {{.impact}}\nScheduled start: {{.starts_at}}\nScheduled end: {{.ends_at}}\n\nCurrently related instances ({{.server_count}} total, first 50 listed):\n{{.server_names}}\n\nSign in to the instance page for the current maintenance status.", Version: 1, Required: true, Variables: variables},
		}
	}
	for _, event := range []struct{ kind, zh, en string }{
		{"published", "服务通知", "Service notice"},
		{"updated", "通知更新", "Notice updated"},
		{"completed", "通知结束", "Notice concluded"},
		{"cancelled", "通知撤回", "Notice withdrawn"},
		{"released", "通知关联解除", "Notice no longer applies"},
	} {
		variables := []string{"recipient_name", "title", "content", "impact", "starts_at", "ends_at", "server_names", "server_count"}
		result["notice."+event.kind] = map[string]builtinMailTemplate{
			"zh-CN": {Name: event.zh, Subject: event.zh + "：{{.title}}", Body: "{{.recipient_name}}，\n\n{{.title}}\n{{.content}}\n\n当前相关实例（共 {{.server_count}} 台，列出前 50 台）：\n{{.server_names}}", Version: 1, Required: true, Variables: variables},
			"en-US": {Name: event.en, Subject: event.en + ": {{.title}}", Body: "{{.recipient_name}},\n\n{{.title}}\n{{.content}}\n\nCurrently related instances ({{.server_count}} total, first 50 listed):\n{{.server_names}}", Version: 1, Required: true, Variables: variables},
		}
	}
	return result
}

func (tx *PlatformTx) maintenanceMailTarget(ctx context.Context, event domain.OutboxEvent) (mailTarget, bool, error) {
	var target mailTarget
	var snapshot, recipientName, names string
	var count int
	released := strings.HasSuffix(event.Kind, ".released")
	err := tx.rw.QueryRowContext(ctx, `WITH requested AS NOT MATERIALIZED (`+noticeServersForRead+`)
		SELECT n.user_id, account.email, account.last_name, history.snapshot_json,
			COALESCE(related.names, ''), COALESCE(related.total, 0)
		FROM maintenance_notifications n
		JOIN users account ON account.id = n.user_id AND account.lifecycle = 'active'
		JOIN maintenances m ON m.id = n.maintenance_id AND m.revision = n.revision
		JOIN maintenance_revisions history ON history.maintenance_id = m.id AND history.revision = m.revision
		CROSS JOIN LATERAL (
			SELECT string_agg(name, E'\n' ORDER BY server_id) AS names, max(total) AS total
			FROM (
				SELECT requested.name, requested.server_id, count(*) OVER () AS total
				FROM jsonb_array_elements_text(n.server_ids_json) ids(id)
				JOIN requested ON requested.server_id = ids.id AND requested.owner_id = n.user_id
				WHERE ? OR m.state IN ('completed', 'cancelled') OR `+noticeMatches+`
				ORDER BY requested.server_id LIMIT 50
			) listed
		) related
		WHERE n.id = ? AND NOT EXISTS (
			SELECT FROM maintenance_notifications newer WHERE newer.maintenance_id = m.id
			  AND newer.user_id = n.user_id AND (newer.created_at, newer.id) > (n.created_at, n.id)
		)
		AND CASE WHEN ? THEN NOT EXISTS (
			SELECT FROM requested WHERE requested.owner_id = n.user_id AND `+noticeMatches+`
		) ELSE m.state IN ('completed', 'cancelled') OR related.total > 0 END`,
		released, event.AggregateID, released).Scan(&target.UserID, &target.Email, &recipientName, &snapshot, &names, &count)
	if errorsIsNoRows(err) {
		return target, false, nil
	}
	if err != nil {
		return target, false, err
	}
	var history domain.MaintenanceRevision
	if err := json.Unmarshal([]byte(snapshot), &history); err != nil {
		return target, false, err
	}
	target.Variables = map[string]string{"recipient_name": recipientName, "title": history.Title, "content": history.Content, "impact": history.Impact,
		"starts_at": history.StartsAt.UTC().Format(time.RFC3339), "ends_at": history.EndsAt.UTC().Format(time.RFC3339),
		"server_names": names, "server_count": strconv.Itoa(count)}
	return target, true, nil
}
