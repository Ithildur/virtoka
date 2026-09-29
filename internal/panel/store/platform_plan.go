package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// requirePlanInstallation checks the Plan's zone and system image allowlists.
func requirePlanInstallation(ctx context.Context, reader sqlQueryer, spec domain.PlanSpec,
	zoneID domain.AvailabilityZoneID, imageRevision domain.ImageRevisionID) error {
	if zoneID != "" {
		if err := requirePlanZone(spec, zoneID); err != nil {
			return err
		}
	}
	if len(spec.SystemImages.AllowedImageIDs) == 0 {
		return fmt.Errorf("%w: installation image is not allowed by the Plan", ErrConflict)
	}
	var imageID string
	if err := reader.QueryRowContext(ctx, `SELECT image_id FROM image_revisions WHERE id = ?`, imageRevision).Scan(&imageID); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: installation image revision is unavailable", ErrConflict)
		}
		return err
	}
	if !slices.Contains(spec.SystemImages.AllowedImageIDs, imageID) {
		return fmt.Errorf("%w: installation image is not allowed by the Plan", ErrConflict)
	}
	return nil
}

func requirePlanZone(spec domain.PlanSpec, zoneID domain.AvailabilityZoneID) error {
	if len(spec.AvailabilityZoneIDs) != 0 && !slices.Contains(spec.AvailabilityZoneIDs, zoneID) {
		return fmt.Errorf("%w: Plan is not available in the Host availability zone", ErrConflict)
	}
	return nil
}

// CreatePlan creates a stable Plan and its first validated draft.
func (tx *PlatformTx) CreatePlan(ctx context.Context, name string, spec domain.PlanSpec, actorID string) (domain.Plan, domain.PlanDraft, error) {
	if err := validateDisplayName(name, "plan name"); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, err
	}
	if err := spec.Validate(); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := tx.validatePlanMedia(ctx, spec.Media, false); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, err
	}
	if err := tx.validatePlanInstallation(ctx, spec, false); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, err
	}
	if actorID == "" {
		return domain.Plan{}, domain.PlanDraft{}, fmt.Errorf("%w: actor id is required", ErrInvalid)
	}
	id, err := newID("plan")
	if err != nil {
		return domain.Plan{}, domain.PlanDraft{}, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return domain.Plan{}, domain.PlanDraft{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO plans (id, name, lifecycle, created_at, updated_at)
		VALUES (?, ?, 'active', ?, ?)`, id, name, now, now); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO plan_drafts (plan_id, spec_json, revision, updated_at, updated_by)
		VALUES (?, ?, 1, ?, ?)`, id, string(raw), now, actorID); err != nil {
		return domain.Plan{}, domain.PlanDraft{}, dbError(err)
	}
	return domain.Plan{ID: domain.PlanID(id), Name: name, Lifecycle: domain.PlanLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now},
		domain.PlanDraft{PlanID: domain.PlanID(id), Spec: spec, Revision: 1, UpdatedAt: tx.now, UpdatedBy: actorID}, nil
}

// UpdatePlanDraft uses an exact expected revision to prevent lost edits.
func (tx *PlatformTx) UpdatePlanDraft(ctx context.Context, planID domain.PlanID, expected uint64, spec domain.PlanSpec, actorID string) (domain.PlanDraft, error) {
	if expected == 0 || actorID == "" {
		return domain.PlanDraft{}, fmt.Errorf("%w: expected revision and actor are required", ErrInvalid)
	}
	if err := spec.Validate(); err != nil {
		return domain.PlanDraft{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := tx.validatePlanMedia(ctx, spec.Media, false); err != nil {
		return domain.PlanDraft{}, err
	}
	if err := tx.validatePlanInstallation(ctx, spec, false); err != nil {
		return domain.PlanDraft{}, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return domain.PlanDraft{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE plan_drafts SET
		spec_json = ?, revision = revision + 1, updated_at = ?, updated_by = ?
		WHERE plan_id = ? AND revision = ?
		  AND EXISTS (SELECT 1 FROM plans WHERE id = plan_drafts.plan_id AND lifecycle = 'active')`,
		string(raw), databaseTime(tx.now), actorID, planID, expected)
	if err != nil {
		return domain.PlanDraft{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.PlanDraft{}, fmt.Errorf("%w: plan draft revision changed", ErrConflict)
	}
	return domain.PlanDraft{PlanID: planID, Spec: spec, Revision: expected + 1, UpdatedAt: tx.now, UpdatedBy: actorID}, nil
}

// PublishPlan snapshots the current draft as a new immutable revision.
func (tx *PlatformTx) PublishPlan(ctx context.Context, planID domain.PlanID, expectedDraft uint64, actorID string) (domain.PlanRevision, error) {
	if expectedDraft == 0 || actorID == "" {
		return domain.PlanRevision{}, fmt.Errorf("%w: expected draft revision and actor are required", ErrInvalid)
	}
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT draft.spec_json
		FROM plan_drafts draft JOIN plans plan ON plan.id = draft.plan_id
		WHERE draft.plan_id = ? AND draft.revision = ? AND plan.lifecycle = 'active'`, planID, expectedDraft).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.PlanRevision{}, fmt.Errorf("%w: plan draft revision changed or plan is retired", ErrConflict)
		}
		return domain.PlanRevision{}, err
	}
	var spec domain.PlanSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return domain.PlanRevision{}, fmt.Errorf("decode plan draft: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return domain.PlanRevision{}, fmt.Errorf("%w: stored plan draft is invalid: %v", ErrInvalid, err)
	}
	if err := tx.validatePlanMedia(ctx, spec.Media, true); err != nil {
		return domain.PlanRevision{}, err
	}
	if err := tx.validatePlanInstallation(ctx, spec, true); err != nil {
		return domain.PlanRevision{}, err
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision_number), 0) + 1 FROM plan_revisions WHERE plan_id = ?`, planID).Scan(&number); err != nil {
		return domain.PlanRevision{}, err
	}
	id, err := newID("plan_revision")
	if err != nil {
		return domain.PlanRevision{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO plan_revisions (
		id, plan_id, revision_number, source_draft_revision, spec_json, published_at, published_by
	) VALUES (?, ?, ?, ?, ?, ?, ?)`, id, planID, number, expectedDraft, raw, databaseTime(tx.now), actorID)
	if err != nil {
		return domain.PlanRevision{}, dbError(err)
	}
	return domain.PlanRevision{ID: domain.PlanRevisionID(id), PlanID: planID, Number: number, Spec: spec, PublishedAt: tx.now}, nil
}

func (tx *PlatformTx) validatePlanInstallation(ctx context.Context, spec domain.PlanSpec, requireRevision bool) error {
	if len(spec.SystemImages.AllowedImageIDs) > 0 {
		raw, err := json.Marshal(spec.SystemImages.AllowedImageIDs)
		if err != nil {
			return err
		}
		var valid int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM catalog_images image
			WHERE image.id IN (SELECT value FROM jsonb_array_elements_text(?::jsonb))
			  AND image.kind = 'bootable' AND image.lifecycle = 'active' AND image.enabled = TRUE
			  AND (? = FALSE OR 'provisioning' = (SELECT revision.contract_json ->> 'purpose' FROM image_revisions revision
			    WHERE revision.image_id = image.id AND revision.retired_at IS NULL
			    ORDER BY (revision.id = image.current_revision_id) DESC NULLS LAST, revision.revision_number DESC LIMIT 1))`, string(raw), requireRevision).Scan(&valid); err != nil {
			return err
		}
		if valid != len(spec.SystemImages.AllowedImageIDs) {
			return fmt.Errorf("%w: Plan system images must be active provisioning images", ErrInvalid)
		}
	}
	if len(spec.AvailabilityZoneIDs) > 0 {
		raw, err := json.Marshal(spec.AvailabilityZoneIDs)
		if err != nil {
			return err
		}
		var valid int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM availability_zones
			WHERE id IN (SELECT value FROM jsonb_array_elements_text(?::jsonb))`, string(raw)).Scan(&valid); err != nil {
			return err
		}
		if valid != len(spec.AvailabilityZoneIDs) {
			return fmt.Errorf("%w: Plan availability zones must exist", ErrInvalid)
		}
	}
	return nil
}

func (tx *PlatformTx) validatePlanMedia(ctx context.Context, policy domain.PlanMediaPolicy,
	requireRevision bool) error {
	if len(policy.AllowedImageIDs) == 0 {
		return nil
	}
	raw, err := json.Marshal(policy.AllowedImageIDs)
	if err != nil {
		return err
	}
	var valid int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM catalog_images image
		WHERE image.id IN (SELECT value FROM jsonb_array_elements_text(?::jsonb))
		  AND image.kind = 'install_media' AND image.lifecycle = 'active' AND image.enabled = TRUE
		  AND (? = FALSE OR EXISTS (
		    SELECT 1 FROM image_revisions revision
		    WHERE revision.image_id = image.id AND revision.retired_at IS NULL
		      AND revision.format = 'iso'
		      AND revision.contract_json ->> 'purpose' = 'install_media'
		  ))`, string(raw), requireRevision).Scan(&valid); err != nil {
		return err
	}
	if valid != len(policy.AllowedImageIDs) {
		return fmt.Errorf("%w: Plan CD/DVD images must be active installation-media catalog entries", ErrInvalid)
	}
	return nil
}

// RetirePlanRevision prevents new assignment without rewriting the revision.
func (tx *PlatformTx) RetirePlanRevision(ctx context.Context, revisionID domain.PlanRevisionID, actorID string, reason string) error {
	if actorID == "" || reason == "" {
		return fmt.Errorf("%w: actor and retirement reason are required", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO plan_revision_retirements (revision_id, retired_at, retired_by, reason)
		VALUES (?, ?, ?, ?)`, revisionID, databaseTime(tx.now), actorID, reason)
	return dbError(err)
}

// GetPlanDraft returns the mutable draft with its optimistic revision.
func (s *Platform) GetPlanDraft(ctx context.Context, planID domain.PlanID) (domain.PlanDraft, error) {
	var draft domain.PlanDraft
	var raw string
	var updatedAt time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT plan_id, spec_json, revision, updated_at, updated_by
		FROM plan_drafts WHERE plan_id = ?`, planID).Scan(
		&draft.PlanID, &raw, &draft.Revision, &updatedAt, &draft.UpdatedBy,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.PlanDraft{}, ErrNotFound
		}
		return domain.PlanDraft{}, fmt.Errorf("read Plan draft: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &draft.Spec); err != nil {
		return domain.PlanDraft{}, fmt.Errorf("decode Plan draft: %w", err)
	}
	var err error
	draft.UpdatedAt, err = readTime(updatedAt)
	return draft, err
}

// GetPlanRevision returns immutable content and optional retirement time.
func (s *Platform) GetPlanRevision(ctx context.Context, id domain.PlanRevisionID) (domain.PlanRevision, error) {
	return getPlanRevision(ctx, s.db, id)
}

const planRevisionSelect = `SELECT revision.id, revision.plan_id, revision.revision_number,
	revision.spec_json, revision.published_at, retirement.retired_at
	FROM plan_revisions revision
	LEFT JOIN plan_revision_retirements retirement ON retirement.revision_id = revision.id`

func getPlanRevision(ctx context.Context, reader sqlQueryer, id domain.PlanRevisionID) (domain.PlanRevision, error) {
	return scanPlanRevision(reader.QueryRowContext(ctx, planRevisionSelect+" WHERE revision.id = ?", id))
}

func scanPlanRevision(row scanner) (domain.PlanRevision, error) {
	var revision domain.PlanRevision
	var raw []byte
	var publishedAt time.Time
	var retiredAt sql.NullTime
	if err := row.Scan(&revision.ID, &revision.PlanID, &revision.Number, &raw, &publishedAt, &retiredAt); err != nil {
		if errorsIsNoRows(err) {
			return domain.PlanRevision{}, ErrNotFound
		}
		return domain.PlanRevision{}, fmt.Errorf("read plan revision: %w", err)
	}
	if err := json.Unmarshal(raw, &revision.Spec); err != nil {
		return domain.PlanRevision{}, err
	}
	var err error
	revision.PublishedAt, err = readTime(publishedAt)
	if err != nil {
		return domain.PlanRevision{}, err
	}
	revision.RetiredAt, err = timePtr(retiredAt)
	return revision, err
}
