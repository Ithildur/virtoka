package control

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/security"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// UserCreate creates a platform user.
type UserCreate struct {
	Email     string      `json:"email"`
	LastName  string      `json:"last_name"`
	FirstName string      `json:"first_name"`
	Role      domain.Role `json:"role"`
	Password  string      `json:"password"`
}

// UserRoleChange changes the authorization role and revokes current auth.
type UserRoleChange struct {
	Role domain.Role `json:"role"`
}

// UserLifecycleChange changes only the user lifecycle.
type UserLifecycleChange struct {
	Lifecycle domain.UserLifecycle `json:"lifecycle"`
}

// UserLifecycleBatchChange applies one lifecycle to an explicit set of accounts.
type UserLifecycleBatchChange struct {
	UserIDs   []domain.UserID      `json:"user_ids"`
	Lifecycle domain.UserLifecycle `json:"lifecycle"`
}

// ChangeUsersLifecycle commits all account changes, authentication revocations and audits together.
func (service *ManagementService) ChangeUsersLifecycle(ctx context.Context, actor domain.AuthPrincipal, command Command, input UserLifecycleBatchChange) ([]domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return nil, false, err
	}
	if len(input.UserIDs) < 1 || len(input.UserIDs) > 50 {
		return nil, false, fmt.Errorf("%w: select between 1 and 50 users", store.ErrInvalid)
	}
	if !input.Lifecycle.Valid() {
		return nil, false, fmt.Errorf("%w: user lifecycle is invalid", store.ErrInvalid)
	}
	input.UserIDs = slices.Clone(input.UserIDs)
	slices.Sort(input.UserIDs)
	for index, id := range input.UserIDs {
		if strings.TrimSpace(string(id)) == "" || len(id) > 256 || (index > 0 && id == input.UserIDs[index-1]) {
			return nil, false, fmt.Errorf("%w: user IDs must be nonempty and unique", store.ErrInvalid)
		}
		if input.Lifecycle != domain.UserLifecycleActive && actor.Kind == domain.PrincipalKindUser && string(id) == actor.ID {
			return nil, false, fmt.Errorf("%w: the current account cannot be disabled in a batch", store.ErrConflict)
		}
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/users/batch/lifecycle", input, 200,
		func(tx *store.PlatformTx) ([]domain.User, error) {
			users := make([]domain.User, 0, len(input.UserIDs))
			for _, id := range input.UserIDs {
				user, err := changeUserLifecycle(ctx, tx, actor, command.RequestID, id, input.Lifecycle)
				if err != nil {
					return nil, err
				}
				users = append(users, user)
			}
			return users, nil
		})
}

// UserProfileChange updates the managed user's login address and names.
type UserProfileChange struct {
	Email     string `json:"email"`
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
}

// UserPasswordReset replaces one managed user's credential.
type UserPasswordReset struct {
	Password string `json:"password"`
}

// CreateUser creates a managed platform account with an Argon2id credential.
func (service *ManagementService) CreateUser(ctx context.Context, actor domain.AuthPrincipal, command Command, input UserCreate) (domain.User, bool, error) {
	return service.createUser(ctx, actor, command, input, nil)
}

// CreateVFUser binds the new customer to the billing account before the user becomes visible.
func (service *ManagementService) CreateVFUser(ctx context.Context, actor domain.AuthPrincipal, command Command, input UserCreate, relation store.VFUserRelation) (domain.User, bool, error) {
	input.Role = domain.RoleUser
	return service.createUser(ctx, actor, command, input, &relation)
}

func (service *ManagementService) createUser(ctx context.Context, actor domain.AuthPrincipal, command Command, input UserCreate, relation *store.VFUserRelation) (domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return domain.User{}, false, err
	}
	hash, err := security.HashPassword(input.Password)
	if err != nil {
		return domain.User{}, false, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	scope := "/api/v1/users"
	var receiptInput any = input
	if relation != nil {
		scope = "/api/vf/v1/users"
		receiptInput = struct {
			UserCreate
			store.VFUserRelation
		}{input, *relation}
	}
	return runCommand(ctx, service, actor, command, "POST", scope, receiptInput, 201,
		func(tx *store.PlatformTx) (domain.User, error) {
			user, err := tx.CreatePlatformUser(ctx, store.PlatformUserCreate{
				Email: input.Email, LastName: input.LastName, FirstName: input.FirstName,
				Role: input.Role, PasswordHash: hash,
			})
			if err != nil {
				return domain.User{}, err
			}
			if relation != nil {
				if err := tx.LinkVFUser(ctx, user.ID, *relation); err != nil {
					return domain.User{}, err
				}
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "user.create",
				domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(user.ID)}, nil, user); err != nil {
				return domain.User{}, err
			}
			return user, nil
		})
}

// ChangeUserRole revokes existing authentication in the same transaction.
func (service *ManagementService) ChangeUserRole(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.UserID, input UserRoleChange) (domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return domain.User{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/users/"+string(id)+"/role", input, 200,
		func(tx *store.PlatformTx) (domain.User, error) {
			before, err := tx.GetPlatformUser(ctx, id)
			if err != nil {
				return domain.User{}, err
			}
			user, err := tx.SetUserRole(ctx, id, input.Role)
			if err != nil {
				return domain.User{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "user.role.change",
				domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(id)}, before, user); err != nil {
				return domain.User{}, err
			}
			return user, nil
		})
}

// ChangeUserLifecycle applies suspend/close independently from ownership.
func (service *ManagementService) ChangeUserLifecycle(ctx context.Context, actor domain.AuthPrincipal, command Command, id domain.UserID, input UserLifecycleChange) (domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return domain.User{}, false, err
	}
	if !input.Lifecycle.Valid() {
		return domain.User{}, false, fmt.Errorf("%w: user lifecycle is invalid", store.ErrInvalid)
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/users/"+string(id)+"/lifecycle", input, 200,
		func(tx *store.PlatformTx) (domain.User, error) {
			return changeUserLifecycle(ctx, tx, actor, command.RequestID, id, input.Lifecycle)
		})
}

func changeUserLifecycle(ctx context.Context, tx *store.PlatformTx, actor domain.AuthPrincipal,
	requestID string, id domain.UserID, lifecycle domain.UserLifecycle) (domain.User, error) {
	before, err := tx.GetPlatformUser(ctx, id)
	if err != nil {
		return domain.User{}, err
	}
	if before.Lifecycle == lifecycle {
		return before, nil
	}
	if before.Lifecycle == domain.UserLifecycleClosed {
		return domain.User{}, fmt.Errorf("%w: closed user %d cannot be restored", store.ErrConflict, before.Number)
	}
	user, err := tx.SetUserLifecycle(ctx, id, lifecycle)
	if err != nil {
		return domain.User{}, err
	}
	if err := auditMutation(ctx, tx, actor, requestID, "user.lifecycle.change",
		domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(id)}, before, user); err != nil {
		return domain.User{}, err
	}
	return user, nil
}

// ChangeUserProfile updates mutable contact data under an idempotent command.
func (service *ManagementService) ChangeUserProfile(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.UserID, input UserProfileChange) (domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return domain.User{}, false, err
	}
	return runCommand(ctx, service, actor, command, "PATCH", "/api/v1/users/"+string(id), input, 200,
		func(tx *store.PlatformTx) (domain.User, error) {
			before, err := tx.GetPlatformUser(ctx, id)
			if err != nil {
				return domain.User{}, err
			}
			user, err := tx.SetUserProfile(ctx, id, input.Email, input.LastName, input.FirstName)
			if err != nil {
				return domain.User{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "user.profile.change",
				domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(id)}, before, user); err != nil {
				return domain.User{}, err
			}
			return user, nil
		})
}

// ResetUserPassword writes no secret into persisted command receipts or Audit.
// All of the target account's sessions and API tokens are revoked in the same
// idempotent write.
func (service *ManagementService) ResetUserPassword(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id domain.UserID, input UserPasswordReset) (domain.User, bool, error) {
	if err := requireManagement(actor, "users:write", domain.RoleAdministrator); err != nil {
		return domain.User{}, false, err
	}
	if !actor.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return domain.User{}, false, recentAuthenticationError(actor)
	}
	hash, err := security.HashPassword(input.Password)
	if err != nil {
		return domain.User{}, false, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/users/"+string(id)+"/password-reset",
		input, 200, func(tx *store.PlatformTx) (domain.User, error) {
			user, err := tx.GetPlatformUser(ctx, id)
			if err != nil {
				return domain.User{}, err
			}
			if user.Lifecycle == domain.UserLifecycleClosed {
				return domain.User{}, store.ErrConflict
			}
			if err := tx.UpdatePassword(ctx, domain.PrincipalKindUser, string(id), hash); err != nil {
				return domain.User{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "user.password.reset",
				domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(id)}, nil, nil); err != nil {
				return domain.User{}, err
			}
			return user, nil
		})
}
