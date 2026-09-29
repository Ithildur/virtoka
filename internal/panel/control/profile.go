package control

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ProfileCreate creates a stable provisioning profile and mutable draft.
type ProfileCreate struct {
	Name string                         `json:"name"`
	Spec domain.ProvisioningProfileSpec `json:"spec"`
}

// ProfileDraftUpdate replaces a mutable delivery draft.
type ProfileDraftUpdate struct {
	ExpectedRevision uint64                         `json:"expected_revision"`
	Spec             domain.ProvisioningProfileSpec `json:"spec"`
}

// ProfileCreated is the exact non-secret response stored for replay.
type ProfileCreated struct {
	Profile domain.ProvisioningProfile      `json:"profile"`
	Draft   domain.ProvisioningProfileDraft `json:"draft"`
}

// CreateProfile creates the stable identity and first delivery draft.
func (service *ManagementService) CreateProfile(ctx context.Context, actor domain.AuthPrincipal, command Command, input ProfileCreate) (ProfileCreated, bool, error) {
	if err := requireManagement(actor, "profiles:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return ProfileCreated{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/provisioning-profiles", input, 201,
		func(tx *store.PlatformTx) (ProfileCreated, error) {
			profile, draft, err := tx.CreateProvisioningProfile(ctx, input.Name, input.Spec, actor.ID)
			if err != nil {
				return ProfileCreated{}, err
			}
			result := ProfileCreated{Profile: profile, Draft: draft}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "provisioning_profile.create",
				domain.ResourceRef{Kind: domain.ResourceKindProfile, ID: string(profile.ID)}, nil, result); err != nil {
				return ProfileCreated{}, err
			}
			return result, nil
		})
}

// UpdateProfileDraft replaces only mutable delivery content.
func (service *ManagementService) UpdateProfileDraft(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.ProvisioningProfileID, input ProfileDraftUpdate) (domain.ProvisioningProfileDraft, bool, error) {
	if err := requireManagement(actor, "profiles:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.ProvisioningProfileDraft{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/provisioning-profiles/"+string(id)+"/draft", input, 200,
		func(tx *store.PlatformTx) (domain.ProvisioningProfileDraft, error) {
			draft, err := tx.UpdateProvisioningProfileDraft(ctx, id, input.ExpectedRevision, input.Spec, actor.ID)
			if err != nil {
				return domain.ProvisioningProfileDraft{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "provisioning_profile.draft.update",
				domain.ResourceRef{Kind: domain.ResourceKindProfile, ID: string(id)},
				map[string]uint64{"revision": input.ExpectedRevision}, draft); err != nil {
				return domain.ProvisioningProfileDraft{}, err
			}
			return draft, nil
		})
}

// PublishProfile snapshots a delivery draft after referenced resources exist.
func (service *ManagementService) PublishProfile(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.ProvisioningProfileID, input PublishDraft) (domain.ProvisioningProfileRevision, bool, error) {
	if err := requireManagement(actor, "profiles:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.ProvisioningProfileRevision{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/provisioning-profiles/"+string(id)+"/publish", input, 201,
		func(tx *store.PlatformTx) (domain.ProvisioningProfileRevision, error) {
			revision, err := tx.PublishProvisioningProfile(ctx, id, input.ExpectedRevision, actor.ID)
			if err != nil {
				return domain.ProvisioningProfileRevision{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "provisioning_profile.publish",
				domain.ResourceRef{Kind: domain.ResourceKindProfileRevision, ID: string(revision.ID)}, nil, revision); err != nil {
				return domain.ProvisioningProfileRevision{}, err
			}
			return revision, nil
		})
}

// RetireProfileRevision prevents new create/reinstall use.
func (service *ManagementService) RetireProfileRevision(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.ProvisioningProfileRevisionID, input RetireRevision) (RevisionRetired, bool, error) {
	if err := requireManagement(actor, "profiles:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return RevisionRetired{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/provisioning-profile-revisions/"+string(id)+"/retire", input, 200,
		func(tx *store.PlatformTx) (RevisionRetired, error) {
			if err := tx.RetireProvisioningProfileRevision(ctx, id, actor.ID, input.Reason); err != nil {
				return RevisionRetired{}, err
			}
			result := RevisionRetired{ID: string(id), RetiredAt: service.now().UTC()}
			return result, auditMutation(ctx, tx, actor, command.RequestID,
				"provisioning_profile_revision.retire", domain.ResourceRef{Kind: domain.ResourceKindProfileRevision, ID: string(id)}, nil,
				map[string]string{"reason": input.Reason})
		})
}
