package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumMailAttempts = 8

var errMailRender = errors.New("mail template produced invalid content")

var mailEventKinds = []string{
	"backup.health_changed",
	"group.invitation.created",
	"maintenance.cancelled",
	"maintenance.completed",
	"maintenance.published",
	"maintenance.released",
	"maintenance.updated",
	"notice.cancelled",
	"notice.completed",
	"notice.published",
	"notice.released",
	"notice.updated",
	"operation.failed",
	"operation.succeeded",
	"usage.finalized",
}

var mailDrivers = []domain.MailDriver{domain.MailDriverDisabled, domain.MailDriverSendmail, domain.MailDriverSMTP}

type builtinMailTemplate struct {
	Name      string
	Subject   string
	Body      string
	Version   uint32
	Required  bool
	Variables []string
}

var builtinMailTemplates = withMaintenanceTemplates(map[string]map[string]builtinMailTemplate{
	"group.invitation.created": {
		"zh-CN": {"用户组邀请", "用户组邀请", "{{.recipient_name}}，{{.inviter_name}} 邀请你加入用户组“{{.group_name}}”。\n\n登录后可接受或拒绝邀请。", 1, true, []string{"recipient_name", "inviter_name", "group_name"}},
		"en-US": {"Group invitation", "Group invitation", "{{.recipient_name}}, {{.inviter_name}} invited you to join “{{.group_name}}”.\n\nSign in to accept or decline the invitation.", 1, true, []string{"recipient_name", "inviter_name", "group_name"}},
	},
	"operation.failed": {
		"zh-CN": {"实例任务失败", "实例任务失败", "{{.recipient_name}}，{{.resource_name}}执行失败。\n\n任务：{{.operation_type}}{{.error_detail}}", 1, true, []string{"recipient_name", "resource_name", "operation_type", "error_detail"}},
		"en-US": {"Instance task failed", "Instance task failed", "{{.recipient_name}}, {{.resource_name}} failed.\n\nTask: {{.operation_type}}{{.error_detail}}", 1, true, []string{"recipient_name", "resource_name", "operation_type", "error_detail"}},
	},
	"operation.succeeded": {
		"zh-CN": {"实例任务完成", "实例任务已完成", "{{.recipient_name}}，{{.resource_name}}已完成。\n\n任务：{{.operation_type}}", 1, false, []string{"recipient_name", "resource_name", "operation_type"}},
		"en-US": {"Instance task completed", "Instance task completed", "{{.recipient_name}}, {{.resource_name}} completed.\n\nTask: {{.operation_type}}", 1, false, []string{"recipient_name", "resource_name", "operation_type"}},
	},
	"usage.finalized": {
		"zh-CN": {"用量周期结算", "用量周期已结算", "{{.recipient_name}}，实例“{{.server_name}}”的用量周期已结算。", 3, false, []string{"recipient_name", "server_name"}},
		"en-US": {"Usage cycle finalized", "Usage cycle finalized", "{{.recipient_name}}, a usage cycle for “{{.server_name}}” has been finalized.", 3, false, []string{"recipient_name", "server_name"}},
	},
	"backup.health_changed": {
		"zh-CN": {"备份状态异常", "备份状态异常", "{{.recipient_name}}，实例“{{.server_name}}”的备份需要检查。", 1, true, []string{"recipient_name", "server_name"}},
		"en-US": {"Backup health issue", "Backup health issue", "{{.recipient_name}}, a backup for “{{.server_name}}” requires attention.", 1, true, []string{"recipient_name", "server_name"}},
	},
})

// MailSettingsUpdate is the complete outbound mail configuration. An empty password
// keeps the existing encrypted password; a non-empty value replaces it.
type MailSettingsUpdate struct {
	Driver     domain.MailDriver
	Host       string
	Port       uint16
	FromEmail  string
	FromName   string
	Username   string
	Password   []byte
	TLSMode    domain.MailTLSMode
	EventKinds []string
}

// GetMailSettings returns safe defaults before mail delivery is configured.
func (s *Platform) GetMailSettings(ctx context.Context) (domain.MailSettings, error) {
	return readMailSettings(ctx, s.db)
}

// GetMailSettings reads the configuration within the current write transaction.
func (tx *PlatformTx) GetMailSettings(ctx context.Context) (domain.MailSettings, error) {
	return readMailSettings(ctx, tx.rw)
}

func readMailSettings(ctx context.Context, queryer sqlQueryer) (domain.MailSettings, error) {
	settings, _, err := getMailSettings(ctx, queryer)
	if errorsIsNoRows(err) {
		return domain.MailSettings{Driver: domain.MailDriverDisabled, Port: 587, TLSMode: domain.MailTLSStartTLS,
			EventKinds: slices.Clone(mailEventKinds), SupportedEventKinds: slices.Clone(mailEventKinds),
			SupportedDrivers: slices.Clone(mailDrivers)}, nil
	}
	return settings, err
}

func getMailSettings(ctx context.Context, queryer sqlQueryer) (domain.MailSettings, credential.Envelope, error) {
	var settings domain.MailSettings
	var rawEvents string
	var updatedAt time.Time
	var password []byte
	var cipherVersion, keyVersion sql.NullInt64
	err := queryer.QueryRowContext(ctx, `SELECT driver, host, port, from_email, from_name,
		username, password_ciphertext, cipher_version, key_version, tls_mode,
		event_kinds_json, updated_at FROM mail_settings WHERE singleton = 1`).Scan(
		&settings.Driver, &settings.Host, &settings.Port, &settings.FromEmail, &settings.FromName,
		&settings.Username, &password, &cipherVersion, &keyVersion, &settings.TLSMode,
		&rawEvents, &updatedAt)
	if err != nil {
		return domain.MailSettings{}, credential.Envelope{}, err
	}
	if err := json.Unmarshal([]byte(rawEvents), &settings.EventKinds); err != nil {
		return domain.MailSettings{}, credential.Envelope{}, fmt.Errorf("decode mail event kinds: %w", err)
	}
	canonical, err := canonicalMailEvents(settings.EventKinds)
	if err != nil || !slices.Equal(canonical, settings.EventKinds) {
		return domain.MailSettings{}, credential.Envelope{}, fmt.Errorf("stored mail event kinds are invalid")
	}
	settings.SupportedEventKinds = slices.Clone(mailEventKinds)
	settings.SupportedDrivers = slices.Clone(mailDrivers)
	parsedUpdatedAt, err := readTime(updatedAt)
	if err != nil {
		return domain.MailSettings{}, credential.Envelope{}, err
	}
	settings.UpdatedAt = &parsedUpdatedAt
	settings.HasPassword = len(password) != 0
	envelope := credential.Envelope{Ciphertext: password}
	if settings.HasPassword {
		if !cipherVersion.Valid || !keyVersion.Valid {
			return domain.MailSettings{}, credential.Envelope{}, fmt.Errorf("stored mail credential is invalid")
		}
		envelope.CipherVersion = uint32(cipherVersion.Int64)
		envelope.KeyVersion = uint32(keyVersion.Int64)
	}
	return settings, envelope, nil
}

// SetMailSettings validates and atomically replaces the outbound mail configuration.
func (tx *PlatformTx) SetMailSettings(ctx context.Context, input MailSettingsUpdate) (domain.MailSettings, error) {
	input.Host = strings.TrimSpace(input.Host)
	input.FromName = strings.TrimSpace(input.FromName)
	input.Username = strings.TrimSpace(input.Username)
	if len(input.Host) > 253 || strings.IndexFunc(input.Host, invalidMailHostRune) >= 0 ||
		len(input.FromName) > 128 || input.FromName != "" && (!utf8.ValidString(input.FromName) || strings.ContainsAny(input.FromName, "\r\n")) ||
		len(input.Username) > 254 || strings.ContainsAny(input.Username, "\r\n") {
		return domain.MailSettings{}, fmt.Errorf("%w: mail settings are invalid", ErrInvalid)
	}
	fromEmail := ""
	var err error
	if input.FromEmail != "" {
		fromEmail, err = normalizeEmail(input.FromEmail)
		if err != nil {
			return domain.MailSettings{}, err
		}
	}
	if input.Port == 0 {
		input.Port = 587
	}
	if input.TLSMode != domain.MailTLSStartTLS && input.TLSMode != domain.MailTLSImplicit && input.TLSMode != domain.MailTLSNone {
		return domain.MailSettings{}, fmt.Errorf("%w: mail TLS mode is invalid", ErrInvalid)
	}
	if !slices.Contains(mailDrivers, input.Driver) {
		return domain.MailSettings{}, fmt.Errorf("%w: mail driver is invalid", ErrInvalid)
	}
	if input.Driver == domain.MailDriverSMTP && input.Username != "" && input.TLSMode == domain.MailTLSNone {
		return domain.MailSettings{}, fmt.Errorf("%w: authenticated SMTP requires TLS", ErrInvalid)
	}
	events, err := canonicalMailEvents(input.EventKinds)
	if err != nil {
		return domain.MailSettings{}, err
	}
	if input.Driver != domain.MailDriverDisabled && (fromEmail == "" || input.FromName == "") ||
		input.Driver == domain.MailDriverSMTP && input.Host == "" {
		return domain.MailSettings{}, fmt.Errorf("%w: active mail delivery requires a valid sender and transport", ErrInvalid)
	}
	if len(input.Password) > 4096 || bytesContainControl(input.Password) {
		return domain.MailSettings{}, fmt.Errorf("%w: mail password is invalid", ErrInvalid)
	}
	var envelope credential.Envelope
	if len(input.Password) != 0 {
		envelope, err = tx.keyring.Seal("mail-password", []string{"settings"}, input.Password)
		if err != nil {
			return domain.MailSettings{}, err
		}
	} else {
		_, envelope, err = getMailSettings(ctx, tx.rw)
		if err != nil && !errorsIsNoRows(err) {
			return domain.MailSettings{}, err
		}
	}
	if input.Driver == domain.MailDriverSMTP && input.Username != "" && len(envelope.Ciphertext) == 0 {
		return domain.MailSettings{}, fmt.Errorf("%w: authenticated SMTP requires a password", ErrInvalid)
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		return domain.MailSettings{}, err
	}
	var password any
	var cipherVersion any
	var keyVersion any
	if len(envelope.Ciphertext) != 0 {
		password = envelope.Ciphertext
		cipherVersion = envelope.CipherVersion
		keyVersion = envelope.KeyVersion
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO mail_settings (
		singleton, driver, host, port, from_email, from_name, username,
		password_ciphertext, cipher_version, key_version, tls_mode, event_kinds_json, updated_at
	) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(singleton) DO UPDATE SET driver = excluded.driver, host = excluded.host,
		port = excluded.port, from_email = excluded.from_email, from_name = excluded.from_name,
		username = excluded.username, password_ciphertext = excluded.password_ciphertext,
		cipher_version = excluded.cipher_version, key_version = excluded.key_version,
		tls_mode = excluded.tls_mode, event_kinds_json = excluded.event_kinds_json,
		updated_at = excluded.updated_at`, input.Driver, input.Host, input.Port,
		fromEmail, input.FromName, input.Username, password, cipherVersion, keyVersion,
		input.TLSMode, string(rawEvents), databaseTime(tx.now))
	if err != nil {
		return domain.MailSettings{}, dbError(err)
	}
	if input.Driver == domain.MailDriverDisabled {
		if err := tx.reconcileChangedDeliveries(ctx, `UPDATE mail_deliveries SET state = 'failed',
			last_error_code = 'mail_disabled', next_attempt_at = ?
			WHERE state = 'pending' RETURNING event_id`, tx.now); err != nil {
			return domain.MailSettings{}, err
		}
	}
	settings, _, err := getMailSettings(ctx, tx.rw)
	return settings, err
}

func canonicalMailEvents(events []string) ([]string, error) {
	if len(events) == 0 || len(events) > len(mailEventKinds) {
		return nil, fmt.Errorf("%w: mail event kinds are invalid", ErrInvalid)
	}
	canonical := slices.Clone(events)
	slices.Sort(canonical)
	for index, event := range canonical {
		if !slices.Contains(mailEventKinds, event) || index > 0 && canonical[index-1] == event {
			return nil, fmt.Errorf("%w: mail event kind is unsupported or duplicated", ErrInvalid)
		}
	}
	for _, eventKind := range mailEventKinds {
		if builtinMailTemplates[eventKind]["zh-CN"].Required && !slices.Contains(canonical, eventKind) {
			return nil, fmt.Errorf("%w: required mail event is missing", ErrInvalid)
		}
	}
	return canonical, nil
}

func invalidMailHostRune(value rune) bool {
	return unicode.IsSpace(value) || unicode.IsControl(value) || value == '/' || value == '\\'
}

func bytesContainControl(value []byte) bool {
	return strings.ContainsAny(string(value), "\r\n\x00")
}

func (tx *PlatformTx) prepareMailDelivery(ctx context.Context, eventID, eventKind string, settings domain.MailSettings) error {
	if settings.Driver == domain.MailDriverDisabled || !slices.Contains(settings.EventKinds, eventKind) {
		return nil
	}
	var aggregateKind, aggregateID, payload string
	var createdAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT aggregate_kind, aggregate_id, payload_json, created_at
		FROM outbox_events WHERE id = ?`, eventID).Scan(&aggregateKind, &aggregateID, &payload, &createdAt); err != nil {
		return err
	}
	event := domain.OutboxEvent{ID: eventID, Kind: eventKind, AggregateKind: aggregateKind,
		AggregateID: aggregateID, Payload: json.RawMessage(payload)}
	var err error
	event.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return err
	}
	recipient, subject, body, found, err := tx.renderMail(ctx, event)
	if err != nil && !errors.Is(err, errMailRender) || !found {
		return err
	}
	state, code := "pending", ""
	if err != nil {
		state, code = "failed", "mail_render_failed"
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO mail_deliveries (
		event_id, recipient_email, subject, body, state, next_attempt_at, last_error_code
	) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(event_id, recipient_email) DO NOTHING`,
		eventID, recipient, subject, body, state, databaseTime(tx.now), code)
	if err != nil {
		return dbError(err)
	}
	return nil
}

type mailTarget struct {
	UserID    domain.UserID
	Email     string
	Variables map[string]string
}

func (tx *PlatformTx) renderMail(ctx context.Context, event domain.OutboxEvent) (string, string, string, bool, error) {
	target, found, err := tx.resolveMailTarget(ctx, event)
	if err != nil || !found {
		return "", "", "", found, err
	}
	preference := domain.MailPreference{UserID: target.UserID, Locale: "zh-CN", DisabledEventKinds: []string{}, OptionalEventKinds: optionalMailEvents()}
	if target.UserID != "" {
		preference, err = getMailPreference(ctx, tx.rw, target.UserID)
		if err != nil {
			return "", "", "", false, err
		}
	}
	spec, ok := builtinMailTemplates[event.Kind][preference.Locale]
	if !ok {
		return "", "", "", false, fmt.Errorf("stored mail locale is unsupported")
	}
	if !spec.Required && slices.Contains(preference.DisabledEventKinds, event.Kind) {
		return "", "", "", false, nil
	}
	if event.Kind == "operation.failed" {
		message := target.Variables["error_message"]
		if message != "" {
			if preference.Locale == "zh-CN" {
				target.Variables["error_detail"] = "\n原因：" + message
			} else {
				target.Variables["error_detail"] = "\nReason: " + message
			}
		}
	}
	if event.Kind == "operation.failed" || event.Kind == "operation.succeeded" {
		serverName := target.Variables["server_name"]
		if preference.Locale == "zh-CN" {
			target.Variables["resource_name"] = "任务"
			if serverName != "" {
				target.Variables["resource_name"] = "实例“" + serverName + "”的任务"
			}
		} else {
			target.Variables["resource_name"] = "The task"
			if serverName != "" {
				target.Variables["resource_name"] = "The task for “" + serverName + "”"
			}
		}
	}
	effective, err := effectiveMailTemplate(ctx, tx.rw, event.Kind, preference.Locale)
	if err != nil {
		return "", "", "", false, err
	}
	subject, err := executeMailTemplate("subject", effective.Subject, effective.Variables, target.Variables)
	if err != nil {
		return target.Email, "", "", true, fmt.Errorf("%w: %v", errMailRender, err)
	}
	body, err := executeMailTemplate("body", effective.Body, effective.Variables, target.Variables)
	if err != nil {
		return target.Email, "", "", true, fmt.Errorf("%w: %v", errMailRender, err)
	}
	if subject == "" || len(subject) > 256 || strings.ContainsAny(subject, "\r\n") || body == "" || len(body) > 16384 {
		return target.Email, "", "", true, errMailRender
	}
	return target.Email, subject, body, true, nil
}

func (tx *PlatformTx) resolveMailTarget(ctx context.Context, event domain.OutboxEvent) (mailTarget, bool, error) {
	target := mailTarget{Variables: map[string]string{}}
	var err error
	switch event.AggregateKind {
	case "maintenance_notification":
		return tx.maintenanceMailTarget(ctx, event)
	case "group_invitation":
		var recipientName, groupName, inviter string
		err = tx.rw.QueryRowContext(ctx, `SELECT invitee.email, invitee.id, invitee.last_name,
			group_value.name, inviter.last_name FROM group_invitations invitation
			JOIN groups group_value ON group_value.id = invitation.group_id
			JOIN users inviter ON inviter.id = invitation.inviter_user_id
			JOIN users invitee ON invitee.id = invitation.invitee_user_id
			WHERE invitation.id = ? AND invitation.state = 'pending' AND invitation.expires_at > ?
			  AND invitee.lifecycle = 'active'`, event.AggregateID, databaseTime(tx.now)).Scan(&target.Email, &target.UserID, &recipientName, &groupName, &inviter)
		target.Variables["recipient_name"] = recipientName
		target.Variables["group_name"], target.Variables["inviter_name"] = groupName, inviter
	case "usage_cycle":
		var serverName, recipientName string
		err = tx.rw.QueryRowContext(ctx, `SELECT account.id, account.email, account.last_name, server.name FROM usage_cycles cycle
			JOIN users account ON account.id = cycle.owner_id JOIN servers server ON server.id = cycle.server_id
			WHERE cycle.id = ?`, event.AggregateID).Scan(&target.UserID, &target.Email, &recipientName, &serverName)
		target.Variables["recipient_name"], target.Variables["server_name"] = recipientName, serverName
	case "operation":
		var serverName, recipientName, operationType, errorMessage string
		err = tx.rw.QueryRowContext(ctx, `SELECT account.id, account.email, account.last_name, COALESCE(server.name, ''),
			operation.type, operation.error_message FROM operations operation
			LEFT JOIN operation_resources resource ON resource.operation_id = operation.id AND resource.resource_kind = 'server'
			LEFT JOIN servers server ON server.id = resource.resource_id
			LEFT JOIN server_assignments assignment ON assignment.server_id = server.id
				AND assignment.effective_from <= ? AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
			JOIN users account ON account.id = COALESCE(assignment.owner_id,
				CASE WHEN operation.actor_kind = 'user' THEN operation.actor_id END)
			WHERE operation.id = ? ORDER BY resource.resource_id LIMIT 1`, databaseTime(tx.now), databaseTime(tx.now), event.AggregateID).
			Scan(&target.UserID, &target.Email, &recipientName, &serverName, &operationType, &errorMessage)
		target.Variables["recipient_name"], target.Variables["server_name"] = recipientName, serverName
		target.Variables["operation_type"], target.Variables["error_message"] = operationType, errorMessage
	case "backup", "server":
		var serverName, recipientName string
		if event.AggregateKind == "backup" {
			err = tx.rw.QueryRowContext(ctx, `SELECT account.id, account.email, account.last_name, server.name FROM backups backup
				JOIN servers server ON server.id = backup.server_id JOIN server_assignments assignment ON assignment.server_id = server.id
					AND assignment.effective_from <= ? AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
				JOIN users account ON account.id = assignment.owner_id WHERE backup.id = ?`, databaseTime(tx.now), databaseTime(tx.now), event.AggregateID).
				Scan(&target.UserID, &target.Email, &recipientName, &serverName)
		} else {
			err = tx.rw.QueryRowContext(ctx, `SELECT account.id, account.email, account.last_name, server.name FROM servers server
				JOIN server_assignments assignment ON assignment.server_id = server.id
					AND assignment.effective_from <= ? AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)
				JOIN users account ON account.id = assignment.owner_id WHERE server.id = ?`, databaseTime(tx.now), databaseTime(tx.now), event.AggregateID).
				Scan(&target.UserID, &target.Email, &recipientName, &serverName)
		}
		target.Variables["recipient_name"], target.Variables["server_name"] = recipientName, serverName
	default:
		return mailTarget{}, false, nil
	}
	if errorsIsNoRows(err) {
		return mailTarget{}, false, nil
	}
	return target, err == nil, err
}

// ListMailTemplates returns every effective locale variant in stable order.
func (s *Platform) ListMailTemplates(ctx context.Context) ([]domain.MailTemplate, error) {
	return listMailTemplates(ctx, s.db)
}

func (tx *PlatformTx) ListMailTemplates(ctx context.Context) ([]domain.MailTemplate, error) {
	return listMailTemplates(ctx, tx.rw)
}

func listMailTemplates(ctx context.Context, queryer sqlQueryer) ([]domain.MailTemplate, error) {
	items := make([]domain.MailTemplate, 0, len(mailEventKinds)*2)
	for _, eventKind := range mailEventKinds {
		for _, locale := range []string{"zh-CN", "en-US"} {
			item, err := effectiveMailTemplate(ctx, queryer, eventKind, locale)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	return items, nil
}

func effectiveMailTemplate(ctx context.Context, queryer sqlQueryer, eventKind, locale string) (domain.MailTemplate, error) {
	spec, ok := builtinMailTemplates[eventKind][locale]
	if !ok {
		return domain.MailTemplate{}, fmt.Errorf("%w: mail template identity is invalid", ErrInvalid)
	}
	result := domain.MailTemplate{EventKind: eventKind, Locale: locale, Name: spec.Name, Subject: spec.Subject,
		Body: spec.Body, Version: spec.Version, Required: spec.Required, Variables: slices.Clone(spec.Variables)}
	var updatedAt time.Time
	err := queryer.QueryRowContext(ctx, `SELECT subject, body, updated_at FROM mail_template_overrides
		WHERE event_kind = ? AND locale = ?`, eventKind, locale).Scan(&result.Subject, &result.Body, &updatedAt)
	if errorsIsNoRows(err) {
		return result, nil
	}
	if err != nil {
		return domain.MailTemplate{}, err
	}
	parsed, err := readTime(updatedAt)
	if err != nil {
		return domain.MailTemplate{}, err
	}
	result.Overridden, result.UpdatedAt = true, &parsed
	return result, nil
}

// SetMailTemplateOverride validates template execution before persistence.
func (tx *PlatformTx) SetMailTemplateOverride(ctx context.Context, eventKind, locale, subject, body, actorID string) (domain.MailTemplate, error) {
	subject, body = strings.TrimSpace(subject), strings.TrimSpace(body)
	spec, ok := builtinMailTemplates[eventKind][locale]
	if !ok || actorID == "" || subject == "" || body == "" || len(subject) > 256 || len(body) > 16384 || strings.ContainsAny(subject, "\r\n") {
		return domain.MailTemplate{}, fmt.Errorf("%w: mail template override is invalid", ErrInvalid)
	}
	sample := make(map[string]string, len(spec.Variables))
	for _, variable := range spec.Variables {
		sample[variable] = "sample"
	}
	if _, err := executeMailTemplate("subject", subject, spec.Variables, sample); err != nil {
		return domain.MailTemplate{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if _, err := executeMailTemplate("body", body, spec.Variables, sample); err != nil {
		return domain.MailTemplate{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO mail_template_overrides
		(event_kind, locale, subject, body, updated_by, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(event_kind, locale) DO UPDATE SET subject = excluded.subject, body = excluded.body,
		updated_by = excluded.updated_by, updated_at = excluded.updated_at`, eventKind, locale, subject, body, actorID, databaseTime(tx.now))
	if err != nil {
		return domain.MailTemplate{}, dbError(err)
	}
	return effectiveMailTemplate(ctx, tx.rw, eventKind, locale)
}

func (tx *PlatformTx) DeleteMailTemplateOverride(ctx context.Context, eventKind, locale string) (domain.MailTemplate, error) {
	if _, ok := builtinMailTemplates[eventKind][locale]; !ok {
		return domain.MailTemplate{}, ErrInvalid
	}
	result, err := tx.rw.ExecContext(ctx, `DELETE FROM mail_template_overrides WHERE event_kind = ? AND locale = ?`, eventKind, locale)
	if err != nil {
		return domain.MailTemplate{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.MailTemplate{}, err
	}
	return effectiveMailTemplate(ctx, tx.rw, eventKind, locale)
}

func executeMailTemplate(name, source string, variables []string, values map[string]string) (string, error) {
	allowed := make(map[string]string, len(variables))
	for _, variable := range variables {
		allowed[variable] = values[variable]
	}
	parsed, err := template.New(name).Option("missingkey=error").Parse(source)
	if err != nil {
		return "", fmt.Errorf("parse mail %s template: %w", name, err)
	}
	var output bytes.Buffer
	if err := parsed.Execute(&output, allowed); err != nil {
		return "", fmt.Errorf("execute mail %s template: %w", name, err)
	}
	return strings.TrimSpace(output.String()), nil
}

func optionalMailEvents() []string {
	result := make([]string, 0, len(mailEventKinds))
	for _, eventKind := range mailEventKinds {
		if !builtinMailTemplates[eventKind]["zh-CN"].Required {
			result = append(result, eventKind)
		}
	}
	return result
}

func (s *Platform) GetMailPreference(ctx context.Context, userID domain.UserID) (domain.MailPreference, error) {
	return getMailPreference(ctx, s.db, userID)
}

func (tx *PlatformTx) GetMailPreference(ctx context.Context, userID domain.UserID) (domain.MailPreference, error) {
	return getMailPreference(ctx, tx.rw, userID)
}

func getMailPreference(ctx context.Context, queryer sqlQueryer, userID domain.UserID) (domain.MailPreference, error) {
	result := domain.MailPreference{UserID: userID, Locale: "zh-CN", DisabledEventKinds: []string{}, OptionalEventKinds: optionalMailEvents()}
	var raw string
	var updatedAt time.Time
	err := queryer.QueryRowContext(ctx, `SELECT locale, disabled_event_kinds_json, updated_at
		FROM user_mail_preferences WHERE user_id = ?`, userID).Scan(&result.Locale, &raw, &updatedAt)
	if errorsIsNoRows(err) {
		return result, nil
	}
	if err != nil {
		return domain.MailPreference{}, err
	}
	if err := json.Unmarshal([]byte(raw), &result.DisabledEventKinds); err != nil {
		return domain.MailPreference{}, err
	}
	canonical, err := canonicalOptionalMailEvents(result.DisabledEventKinds)
	if err != nil || !slices.Equal(canonical, result.DisabledEventKinds) {
		return domain.MailPreference{}, fmt.Errorf("stored mail preference is invalid")
	}
	parsedUpdatedAt, err := readTime(updatedAt)
	if err == nil {
		result.UpdatedAt = &parsedUpdatedAt
	}
	return result, err
}

func (tx *PlatformTx) SetMailPreference(ctx context.Context, userID domain.UserID, locale string, disabled []string) (domain.MailPreference, error) {
	if locale != "zh-CN" && locale != "en-US" {
		return domain.MailPreference{}, ErrInvalid
	}
	canonical, err := canonicalOptionalMailEvents(disabled)
	if err != nil {
		return domain.MailPreference{}, err
	}
	var exists bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND lifecycle <> 'closed')`, userID).Scan(&exists); err != nil {
		return domain.MailPreference{}, err
	}
	if !exists {
		return domain.MailPreference{}, ErrNotFound
	}
	raw, _ := json.Marshal(canonical)
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO user_mail_preferences (user_id, locale, disabled_event_kinds_json, updated_at)
		VALUES (?, ?, ?, ?) ON CONFLICT(user_id) DO UPDATE SET locale = excluded.locale,
		disabled_event_kinds_json = excluded.disabled_event_kinds_json, updated_at = excluded.updated_at`, userID, locale, string(raw), databaseTime(tx.now))
	if err != nil {
		return domain.MailPreference{}, dbError(err)
	}
	return getMailPreference(ctx, tx.rw, userID)
}

func canonicalOptionalMailEvents(events []string) ([]string, error) {
	optional := optionalMailEvents()
	if len(events) > len(optional) {
		return nil, ErrInvalid
	}
	result := slices.Clone(events)
	slices.Sort(result)
	for index, eventKind := range result {
		if !slices.Contains(optional, eventKind) || index > 0 && result[index-1] == eventKind {
			return nil, ErrInvalid
		}
	}
	return result, nil
}

const claimableMailDeliveries = `FROM mail_deliveries delivery
	JOIN outbox_events event ON event.id = delivery.event_id
	JOIN mail_settings settings ON settings.singleton = 1
	WHERE delivery.state IN ('pending', 'delivering') AND delivery.next_attempt_at <= ?
	  AND event.state = 'delivering' AND settings.driver <> 'disabled'`

// ClaimMailDelivery leases one message before SMTP network I/O.
func (s *Platform) ClaimMailDelivery(ctx context.Context, lease time.Duration) (domain.MailAttempt, DeliveryClaim, error) {
	if lease < 5*time.Second || lease > time.Minute {
		return domain.MailAttempt{}, DeliveryEmpty, fmt.Errorf("%w: mail delivery lease is invalid", ErrInvalid)
	}
	due, err := s.hasDueWork(ctx, "SELECT 1 "+claimableMailDeliveries, databaseTime(time.Now()))
	if err != nil || !due {
		return domain.MailAttempt{}, DeliveryEmpty, err
	}
	var attempt domain.MailAttempt
	var envelope credential.Envelope
	var payload string
	var createdAt, settingsUpdatedAt time.Time
	var password []byte
	var cipherVersion, keyVersion sql.NullInt64
	claim := DeliveryEmpty
	err = s.Write(ctx, func(tx *PlatformTx) error {
		err := tx.rw.QueryRowContext(ctx, `SELECT delivery.event_id, delivery.recipient_email,
			delivery.subject, delivery.body, delivery.attempt_count, event.kind, event.aggregate_kind,
			event.aggregate_id, event.payload_json, event.created_at, settings.driver, settings.host,
			settings.port, settings.from_email, settings.from_name, settings.username,
			settings.password_ciphertext, settings.cipher_version, settings.key_version, settings.tls_mode,
			settings.updated_at `+claimableMailDeliveries+`
			ORDER BY delivery.next_attempt_at, event.created_at, delivery.recipient_email LIMIT 1`, databaseTime(tx.now)).Scan(
			&attempt.Event.ID, &attempt.Recipient, &attempt.Subject, &attempt.Body, &attempt.Attempt,
			&attempt.Event.Kind, &attempt.Event.AggregateKind, &attempt.Event.AggregateID, &payload, &createdAt,
			&attempt.Settings.Driver, &attempt.Settings.Host, &attempt.Settings.Port, &attempt.Settings.FromEmail,
			&attempt.Settings.FromName, &attempt.Settings.Username, &password, &cipherVersion, &keyVersion,
			&attempt.Settings.TLSMode, &settingsUpdatedAt)
		if errorsIsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		attempt.Event.Payload = json.RawMessage(payload)
		switch attempt.Event.AggregateKind {
		case "maintenance_notification", "group_invitation":
			recipient, subject, body, valid, renderErr := tx.renderMail(ctx, attempt.Event)
			var failure string
			switch {
			case errors.Is(renderErr, errMailRender):
				failure = "mail_render_failed"
			case renderErr != nil:
				return renderErr
			case !valid || recipient != attempt.Recipient:
				failure = "superseded"
			}
			if failure != "" {
				if _, err := tx.rw.ExecContext(ctx, `UPDATE mail_deliveries SET state='failed', last_error_code=? WHERE event_id=? AND recipient_email=?`, failure, attempt.Event.ID, attempt.Recipient); err != nil {
					return err
				}
				claim = DeliverySkipped
				return tx.reconcileOutboxEvents(ctx, attempt.Event.ID)
			}
			attempt.Subject, attempt.Body = subject, body
		}
		attempt.Event.CreatedAt, err = readTime(createdAt)
		if err != nil {
			return err
		}
		parsedSettingsUpdatedAt, err := readTime(settingsUpdatedAt)
		if err != nil {
			return err
		}
		attempt.Settings.UpdatedAt = &parsedSettingsUpdatedAt
		result, err := tx.rw.ExecContext(ctx, `UPDATE mail_deliveries SET state = 'delivering',
			attempt_count = attempt_count + 1, next_attempt_at = ?
			WHERE event_id = ? AND recipient_email = ? AND state IN ('pending', 'delivering')
			  AND next_attempt_at <= ?`, databaseTime(tx.now.Add(lease)), attempt.Event.ID,
			attempt.Recipient, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: mail delivery was claimed concurrently", ErrConflict)
		}
		attempt.Attempt++
		if len(password) != 0 {
			envelope = credential.Envelope{Ciphertext: password,
				CipherVersion: uint32(cipherVersion.Int64), KeyVersion: uint32(keyVersion.Int64)}
		}
		claim = DeliveryReady
		return nil
	})
	if err != nil || claim != DeliveryReady {
		return domain.MailAttempt{}, claim, err
	}
	if len(envelope.Ciphertext) != 0 {
		attempt.Password, err = s.keyring.Open(envelope, "mail-password", []string{"settings"})
		if err != nil {
			completeErr := s.CompleteMailDelivery(ctx, attempt, false, "credential_unavailable")
			return domain.MailAttempt{}, DeliveryEmpty, errors.Join(fmt.Errorf("open mail credential: %w", err), completeErr)
		}
	}
	return attempt, claim, nil
}

// CompleteMailDelivery records one SMTP result and advances its Outbox event.
func (s *Platform) CompleteMailDelivery(ctx context.Context, attempt domain.MailAttempt, delivered bool, errorCode string) error {
	if attempt.Event.ID == "" || attempt.Recipient == "" || attempt.Attempt == 0 ||
		(!delivered && (errorCode == "" || len(errorCode) > 128)) || delivered && errorCode != "" {
		return fmt.Errorf("%w: mail delivery result is invalid", ErrInvalid)
	}
	return s.Write(ctx, func(tx *PlatformTx) error {
		var storedAttempt uint32
		var state string
		var driver domain.MailDriver
		if err := tx.rw.QueryRowContext(ctx, `SELECT delivery.attempt_count, delivery.state, settings.driver
			FROM mail_deliveries delivery JOIN mail_settings settings ON settings.singleton = 1
			WHERE delivery.event_id = ? AND delivery.recipient_email = ?`, attempt.Event.ID, attempt.Recipient).
			Scan(&storedAttempt, &state, &driver); err != nil {
			return err
		}
		if state != "delivering" || storedAttempt != attempt.Attempt {
			return fmt.Errorf("%w: mail delivery lease changed", ErrConflict)
		}
		if !delivered && driver == domain.MailDriverDisabled {
			errorCode = "mail_disabled"
		}
		if delivered {
			_, err := tx.rw.ExecContext(ctx, `UPDATE mail_deliveries SET state = 'delivered',
				delivered_at = ?, last_error_code = '' WHERE event_id = ? AND recipient_email = ?
				AND state = 'delivering' AND attempt_count = ?`, databaseTime(tx.now), attempt.Event.ID,
				attempt.Recipient, attempt.Attempt)
			if err != nil {
				return dbError(err)
			}
		} else if driver == domain.MailDriverDisabled || attempt.Attempt >= maximumMailAttempts || errorCode == "credential_unavailable" {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE mail_deliveries SET state = 'failed',
				last_error_code = ?, next_attempt_at = ? WHERE event_id = ? AND recipient_email = ?
				AND state = 'delivering' AND attempt_count = ?`, errorCode, databaseTime(tx.now),
				attempt.Event.ID, attempt.Recipient, attempt.Attempt); err != nil {
				return dbError(err)
			}
		} else {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE mail_deliveries SET state = 'pending',
				last_error_code = ?, next_attempt_at = ? WHERE event_id = ? AND recipient_email = ?
				AND state = 'delivering' AND attempt_count = ?`, errorCode,
				databaseTime(tx.now.Add(webhookBackoff(attempt.Attempt))), attempt.Event.ID,
				attempt.Recipient, attempt.Attempt); err != nil {
				return dbError(err)
			}
		}
		return tx.reconcileOutboxEvents(ctx, attempt.Event.ID)
	})
}
