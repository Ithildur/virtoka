package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// CatalogImageCreate creates a stable display identity and its first revision.
type CatalogImageCreate struct {
	Name     string                  `json:"name"`
	Kind     domain.CatalogImageKind `json:"kind"`
	Revision ImageImportCreate       `json:"revision"`
}

// CatalogImageEnabledChange controls whether an image is offered for new work.
type CatalogImageEnabledChange struct {
	Enabled bool `json:"enabled"`
}

// ImageImportCreate fixes the source content contract. SourceURL is transient
// and is never copied into Operation input, Audit, or a response.
type ImageImportCreate struct {
	SourceURL string               `json:"source_url"`
	SHA256    string               `json:"sha256,omitempty"`
	Contract  domain.ImageContract `json:"contract"`
}

// ImageCopyCreate selects one platform storage target for an independent prewarm Operation.
type ImageCopyCreate struct {
	Storage domain.StorageRef `json:"storage"`
}

// CatalogImageCreated returns the stable identity and its first immutable revision.
type CatalogImageCreated struct {
	Image    domain.CatalogImage  `json:"image"`
	Revision domain.ImageRevision `json:"revision"`
}

// CreateCatalogImage persists a stable name and its first immutable revision.
func (service *ManagementService) CreateCatalogImage(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input CatalogImageCreate) (CatalogImageCreated, bool, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return CatalogImageCreated{}, false, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" {
		return CatalogImageCreated{}, false, fmt.Errorf("%w: bounded image identities are required", store.ErrInvalid)
	}
	prepared, source, err := service.prepareImageImport(ctx, input.Revision)
	if err != nil {
		return CatalogImageCreated{}, false, err
	}
	defer clear(source.SourceURL)
	input.Revision = prepared
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/catalog-images", input, 201,
		func(tx *store.PlatformTx) (CatalogImageCreated, error) {
			image, err := tx.CreateCatalogImage(ctx, input.Name, input.Kind)
			if err != nil {
				return CatalogImageCreated{}, err
			}
			source.ImageID = image.ID
			source.Actor = principalRef(actor)
			revision, err := tx.CreateImageRevisionSource(ctx, source)
			if err != nil {
				return CatalogImageCreated{}, err
			}
			result := CatalogImageCreated{Image: image, Revision: revision}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "catalog_image.create",
				domain.ResourceRef{Kind: domain.ResourceKindCatalogImage, ID: image.ID}, nil, result); err != nil {
				return CatalogImageCreated{}, err
			}
			return result, nil
		})
}

// ImportCatalogImage verifies and registers one platform-level source. Actual
// Provider copies are pulled lazily by the Host that first uses the revision.
func (service *ManagementService) ImportCatalogImage(ctx context.Context, actor domain.AuthPrincipal,
	command Command, imageID string, input ImageImportCreate) (domain.ImageRevision, bool, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.ImageRevision{}, false, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" {
		return domain.ImageRevision{}, false, fmt.Errorf("%w: bounded import identities are required", store.ErrInvalid)
	}
	image, err := service.store.GetCatalogImage(ctx, imageID)
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	if image.SubscriptionID != "" {
		return domain.ImageRevision{}, false, fmt.Errorf("%w: subscription image cannot be edited", store.ErrConflict)
	}
	prepared, source, err := service.prepareImageImport(ctx, input)
	if err != nil {
		return domain.ImageRevision{}, false, err
	}
	defer clear(source.SourceURL)
	input = prepared
	scope := "/api/v1/catalog-images/" + imageID + "/imports"
	return runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (domain.ImageRevision, error) {
			source.ImageID = imageID
			source.Actor = principalRef(actor)
			revision, err := tx.CreateImageRevisionSource(ctx, source)
			if err != nil {
				return domain.ImageRevision{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "catalog_image.import",
				domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: string(revision.ID)}, nil, revision); err != nil {
				return domain.ImageRevision{}, err
			}
			return revision, nil
		})
}

// ChangeCatalogImageEnabled enables or disables one catalog image.
func (service *ManagementService) ChangeCatalogImageEnabled(ctx context.Context,
	actor domain.AuthPrincipal, command Command, imageID string,
	input CatalogImageEnabledChange) (domain.CatalogImage, bool, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.CatalogImage{}, false, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" || imageID == "" {
		return domain.CatalogImage{}, false, fmt.Errorf("%w: bounded Catalog Image and idempotency identities are required", store.ErrInvalid)
	}
	scope := "/api/v1/catalog-images/" + imageID + "/enabled"
	return runCommand(ctx, service, actor, command, "PATCH", scope, input, 200,
		func(tx *store.PlatformTx) (domain.CatalogImage, error) {
			before, err := tx.GetCatalogImage(ctx, imageID)
			if err != nil {
				return domain.CatalogImage{}, err
			}
			image, err := tx.SetCatalogImageEnabled(ctx, imageID, input.Enabled)
			if err != nil {
				return domain.CatalogImage{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "catalog_image.enabled.change",
				domain.ResourceRef{Kind: domain.ResourceKindCatalogImage, ID: imageID}, before, image); err != nil {
				return domain.CatalogImage{}, err
			}
			return image, nil
		})
}

// DeleteCatalogImage closes one stable catalog identity without rewriting or
// deleting revisions already referenced by existing resources.
func (service *ManagementService) DeleteCatalogImage(ctx context.Context, actor domain.AuthPrincipal,
	command Command, imageID string) (domain.CatalogImage, bool, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.CatalogImage{}, false, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" || imageID == "" {
		return domain.CatalogImage{}, false, fmt.Errorf("%w: bounded Catalog Image and idempotency identities are required", store.ErrInvalid)
	}
	scope := "/api/v1/catalog-images/" + imageID
	return runCommand(ctx, service, actor, command, "DELETE", scope, struct{}{}, 200,
		func(tx *store.PlatformTx) (domain.CatalogImage, error) {
			image, changed, err := tx.RetireCatalogImage(ctx, imageID)
			if err != nil {
				return domain.CatalogImage{}, err
			}
			if changed {
				if err := auditMutation(ctx, tx, actor, command.RequestID, "catalog_image.delete",
					domain.ResourceRef{Kind: domain.ResourceKindCatalogImage, ID: imageID}, nil, image); err != nil {
					return domain.CatalogImage{}, err
				}
			}
			return image, nil
		})
}

func (service *ManagementService) prepareImageImport(ctx context.Context,
	input ImageImportCreate) (ImageImportCreate, store.ImageSourceCreate, error) {
	input.Contract = withDefaultCredentialUser(input.Contract)
	input.SHA256 = strings.ToLower(input.SHA256)
	if input.SHA256 != "" && len(input.SHA256) != sha256.Size*2 {
		return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: SHA-256 must be empty or 64 hexadecimal characters", store.ErrInvalid)
	}
	if input.SHA256 != "" {
		if _, err := hex.DecodeString(input.SHA256); err != nil {
			return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: SHA-256 must be empty or 64 hexadecimal characters", store.ErrInvalid)
		}
	}
	canonicalURL, err := outbound.ValidatePublicDownloadURL(input.SourceURL)
	if err != nil {
		return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: Catalog source URL: %v", store.ErrInvalid, err)
	}
	metadata, err := service.imageSources.Head(ctx, canonicalURL)
	if err != nil {
		return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: Catalog source HEAD: %v", store.ErrInvalid, err)
	}
	if metadata.ContentLength > int64(domain.MaximumCatalogImageBytes) {
		return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: Catalog source exceeds the image size limit", store.ErrInvalid)
	}
	format, err := catalogImageFormat(metadata.FinalURL, canonicalURL, metadata.Filename)
	if err != nil {
		return ImageImportCreate{}, store.ImageSourceCreate{}, fmt.Errorf("%w: %v", store.ErrInvalid, err)
	}
	expectedDigest := ""
	if input.SHA256 != "" {
		expectedDigest = "sha256:" + input.SHA256
	}
	return input, store.ImageSourceCreate{
		ExpectedDigest: expectedDigest,
		Format:         format,
		MediaType:      metadata.MediaType,
		Contract:       input.Contract,
		SourceURL:      []byte(canonicalURL),
		CheckedAt:      service.now().UTC(),
	}, nil
}

func withDefaultCredentialUser(contract domain.ImageContract) domain.ImageContract {
	if contract.Guest == nil {
		return contract
	}
	guest := *contract.Guest
	guest.CredentialUser = strings.TrimSpace(guest.CredentialUser)
	if guest.CredentialUser == "" {
		switch guest.Family {
		case domain.GuestOSLinux:
			guest.CredentialUser = "root"
		case domain.GuestOSWindows:
			guest.CredentialUser = "Administrator"
		}
	}
	contract.Guest = &guest
	return contract
}

func catalogImageFormat(candidates ...string) (string, error) {
	for _, candidate := range candidates {
		filename := candidate
		if parsed, err := url.Parse(candidate); err == nil && parsed.IsAbs() {
			filename = parsed.Path
		}
		switch strings.ToLower(path.Ext(filename)) {
		case ".qcow2":
			return "qcow2", nil
		case ".raw", ".img":
			return "raw", nil
		case ".iso":
			return "iso", nil
		}
	}
	return "", fmt.Errorf("Catalog source filename must end in .qcow2, .raw, .img, or .iso")
}

// DeleteCatalogImageCopy creates one ownership-checked backend deletion
// Operation. The caller supplies only the platform copy ID.
func (service *ManagementService) DeleteCatalogImageCopy(ctx context.Context, actor domain.AuthPrincipal,
	command Command, copyID string) (domain.Operation, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Operation{}, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" || copyID == "" {
		return domain.Operation{}, fmt.Errorf("%w: bounded ImageCopy and idempotency identities are required", store.ErrInvalid)
	}
	keyHash := sha256.Sum256([]byte("virtoka:image-copy-delete-idempotency:v1\x00" + command.Key + "\x00" + copyID))
	return service.store.CreateImageDeleteIntent(ctx, store.ImageDeleteCreate{
		CopyID: copyID, Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency: domain.OperationIdempotency{
			Method: "POST", ResourceScope: "/api/v1/image-copy-batches/delete/" + copyID,
			KeyHash: keyHash, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		},
	})
}

// CreateCatalogImageCopy starts or reuses one storage-scoped image prewarm.
func (service *ManagementService) CreateCatalogImageCopy(ctx context.Context, actor domain.AuthPrincipal,
	command Command, revisionID domain.ImageRevisionID, input ImageCopyCreate) (store.ImageCopyCreateResult, error) {
	if err := requireManagement(actor, "images:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return store.ImageCopyCreateResult{}, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" ||
		revisionID == "" || input.Storage.Validate() != nil {
		return store.ImageCopyCreateResult{}, fmt.Errorf("%w: bounded ImageCopy identities are required", store.ErrInvalid)
	}
	scope := "/api/v1/image-revisions/" + string(revisionID) + "/copies/" + input.Storage.ID()
	keyHash := sha256.Sum256([]byte("virtoka:image-copy-idempotency:v1\x00" + command.Key + "\x00" + input.Storage.ID()))
	return service.store.CreateImageCopyIntent(ctx, store.ImageCopyCreate{
		RevisionID: revisionID, Storage: input.Storage, Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency: domain.OperationIdempotency{
			Method: "POST", ResourceScope: scope, KeyHash: keyHash,
			ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour),
		},
	})
}
