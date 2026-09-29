package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const unsealedImageImportsSQL = `SELECT copy.revision_id
	FROM image_copies copy JOIN operation_dispatches dispatch ON dispatch.operation_id = copy.operation_id
	JOIN image_revisions revision ON revision.id = copy.revision_id
	WHERE copy.state = 'staging' AND revision.digest = ''`

// PrepareImageImportDispatch derives the complete secret-free Node request
// from immutable catalog, pool, Host, copy, and DataTransfer facts.
func (s *Platform) PrepareImageImportDispatch(ctx context.Context, operationID domain.OperationID, origin *url.URL) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareImageImportDispatch(ctx, operationID, origin)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareImageImportDispatch(ctx context.Context, operationID domain.OperationID, origin *url.URL) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeImageImport || operation.State != domain.OperationStateQueued ||
		operation.BindingGeneration == 0 {
		return OperationDispatch{}, fmt.Errorf("%w: queued Image import Operation is required", ErrConflict)
	}
	var intent domain.ImportImageIntent
	if err := json.Unmarshal(operation.Input, &intent); err != nil || intent.ImageID == "" ||
		intent.RevisionID == "" || intent.Storage.Validate() != nil ||
		intent.MaximumBytes == 0 || intent.MaximumBytes > domain.MaximumCatalogImageBytes ||
		(intent.Format != "qcow2" && intent.Format != "raw" && intent.Format != "iso") {
		return OperationDispatch{}, fmt.Errorf("stored Image import intent is invalid")
	}
	var revisionNumber uint64
	var digest, format, contractRaw, objectID, copyState, backendKind string
	var size databaseBytes
	var hostID domain.HostID
	var providerID domain.ProviderID
	var storageBackend, rootPath, mountIdentity string
	var poolHostID int64
	var shared bool
	var official bool
	if intent.Storage.PoolID != "" {
		err = tx.rw.QueryRowContext(ctx, `SELECT revision.revision_number, revision.digest,
			revision.size_bytes, revision.format, revision.contract_json, '', copy.state, copy.backend_kind,
			COALESCE(storage.host_id, 0), storage.provider_id, storage.backend_identity, storage.shared, COALESCE(image.subscription_id = 'official', false)
			FROM image_revisions revision
			JOIN catalog_images image ON image.id = revision.image_id
			JOIN image_copies copy ON copy.revision_id = revision.id AND copy.operation_id = ?
			JOIN storage_pools storage ON storage.id = copy.storage_pool_id AND storage.lifecycle = 'active'
			WHERE revision.id = ? AND revision.image_id = ?
			  AND copy.storage_pool_id = ?`, operation.ID, intent.RevisionID, intent.ImageID,
			intent.Storage.PoolID).Scan(&revisionNumber, &digest, &size, &format, &contractRaw, &objectID, &copyState,
			&backendKind, &poolHostID, &providerID, &storageBackend, &shared, &official)
	} else {
		err = tx.rw.QueryRowContext(ctx, `SELECT revision.revision_number, revision.digest,
			revision.size_bytes, revision.format, revision.contract_json, copy.native_object_path, copy.state, copy.backend_kind,
			storage.host_id, storage.provider_id, storage.root_path, storage.mount_identity, COALESCE(image.subscription_id = 'official', false)
			FROM image_revisions revision
			JOIN catalog_images image ON image.id = revision.image_id
			JOIN image_copies copy ON copy.revision_id = revision.id AND copy.operation_id = ?
			JOIN storage_locations storage ON storage.id = copy.storage_location_id AND storage.lifecycle = 'active'
			WHERE revision.id = ? AND revision.image_id = ?
			  AND copy.storage_location_id = ?`, operation.ID, intent.RevisionID, intent.ImageID,
			intent.Storage.LocationID).Scan(&revisionNumber, &digest, &size, &format, &contractRaw, &objectID, &copyState,
			&backendKind, &poolHostID, &providerID, &rootPath, &mountIdentity, &official)
	}
	if err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, fmt.Errorf("%w: staged Image import resources are unavailable", ErrConflict)
		}
		return OperationDispatch{}, err
	}
	sizeBytes, err := readDBBytes(size)
	if err != nil {
		return OperationDispatch{}, err
	}
	manifest := &intent.SourceManifest
	if copyState != "staging" || revisionNumber != operation.BindingGeneration || format != intent.Format ||
		manifest.ObjectID != string(intent.RevisionID) || manifest.SizeBytes != 0 && manifest.SizeBytes != sizeBytes ||
		manifest.Digest != "" && digest != "" && manifest.Digest != digest {
		return OperationDispatch{}, fmt.Errorf("%w: staged Image import differs from immutable intent", ErrConflict)
	}
	if manifest.Digest == "" && digest == "" {
		var importing bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM (`+unsealedImageImportsSQL+`) uploading WHERE revision_id = ?)`, intent.RevisionID).Scan(&importing); err != nil {
			return OperationDispatch{}, err
		}
		if importing {
			return OperationDispatch{}, fmt.Errorf("%w: waiting for the first verified image digest", ErrCapacity)
		}
	}
	if sizeBytes > 0 {
		manifest.Digest, manifest.SizeBytes = digest, sizeBytes
	}
	var contract domain.ImageContract
	if json.Unmarshal([]byte(contractRaw), &contract) != nil || contract.Validate(format) != nil {
		return OperationDispatch{}, fmt.Errorf("%w: staged Image import contract is invalid", ErrConflict)
	}
	var hostResource string
	if err := tx.rw.QueryRowContext(ctx, `SELECT resource_id FROM operation_resources
		WHERE operation_id = ? AND resource_kind = 'host'`, operation.ID).Scan(&hostResource); err != nil {
		return OperationDispatch{}, err
	}
	parsedHost, err := strconv.ParseInt(hostResource, 10, 64)
	if err != nil || parsedHost <= 0 {
		return OperationDispatch{}, fmt.Errorf("stored Image import Host is invalid")
	}
	hostID = domain.HostID(parsedHost)
	if intent.Storage.PoolID != "" && (!shared && poolHostID != parsedHost || shared && poolHostID != 0) ||
		intent.Storage.LocationID != "" && poolHostID != parsedHost {
		return OperationDispatch{}, fmt.Errorf("%w: Image import pool placement changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, providerID)
	if err != nil {
		return OperationDispatch{}, err
	}
	expectedProfile := domain.NodeProfileNativeQEMU
	if providerValue.Kind == domain.ProviderKindPVE {
		expectedProfile = domain.NodeProfilePVE
	}
	if host.ProviderID != providerValue.ID || host.Profile != expectedProfile ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityImageImport) ||
		!providerValue.Capabilities.Has(domain.CapabilityImageImport) {
		return OperationDispatch{}, fmt.Errorf("%w: Image import Host is not writable", ErrConflict)
	}
	transfer, err := tx.prepareImageImportTransfer(ctx, operation, intent, hostID, official, origin)
	if err != nil {
		return OperationDispatch{}, err
	}
	if transfer.Purpose != domain.DataTransferImageImport || transfer.State != domain.DataTransferStateAuthorized ||
		transfer.Source != (domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointCatalog, ID: string(intent.RevisionID)}) ||
		transfer.Destination != (domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost, ID: fmt.Sprint(hostID)}) ||
		transfer.Manifest != intent.SourceManifest {
		return OperationDispatch{}, fmt.Errorf("%w: Image DataTransfer differs from intent", ErrConflict)
	}
	request := nodeproto.ImageImportRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID,
			BindingGeneration: operation.BindingGeneration},
		TransferID: transfer.ID, RevisionID: intent.RevisionID, Storage: intent.Storage,
		Manifest: intent.SourceManifest, MaximumBytes: intent.MaximumBytes, Format: intent.Format,
		SourceURL: []byte("https://catalog.invalid/object"),
	}
	switch {
	case providerValue.Kind == domain.ProviderKindNativeQEMU && intent.Storage.ProviderKind() == domain.ProviderKindNativeQEMU &&
		(backendKind == "native_base" || backendKind == "native_media"):
		request.Native = &nodeproto.NativeImageImportTarget{Location: nodeproto.NativeStorageTarget{
			LocationID: intent.Storage.LocationID, RootPath: rootPath, MountIdentity: mountIdentity}, ObjectPath: objectID}
	case providerValue.Kind == domain.ProviderKindPVE && intent.Storage.ProviderKind() == domain.ProviderKindPVE && backendKind == "pve_template":
		if contract.Guest == nil {
			return OperationDispatch{}, fmt.Errorf("%w: PVE template image has no Guest contract", ErrConflict)
		}
		requiredArchitecture := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[contract.Guest.Architecture]
		if requiredArchitecture == "" || host.Architecture != requiredArchitecture {
			return OperationDispatch{}, fmt.Errorf("%w: PVE image architecture differs from import Host", ErrConflict)
		}
		vmid, exists, reserveErr := tx.reservedPVEVMID(ctx, operation.ID)
		if reserveErr != nil {
			return OperationDispatch{}, reserveErr
		}
		if !exists {
			return OperationDispatch{}, fmt.Errorf("%w: PVE Image VMID is unavailable", ErrConflict)
		}
		identity := digest
		if identity == "" {
			identity = string(intent.RevisionID)
		}
		request.PVE = &nodeproto.PVEImageImportTarget{Storage: storageBackend, VMID: vmid,
			Name: pveCatalogTemplateName(revisionNumber, identity), Architecture: contract.Guest.Architecture,
			Firmware: contract.Guest.Firmware}
	case providerValue.Kind == domain.ProviderKindPVE && intent.Storage.ProviderKind() == domain.ProviderKindPVE && backendKind == "pve_media":
		request.PVEMedia = &nodeproto.PVEMediaImportTarget{Storage: storageBackend,
			Filename: pveCatalogMediaName(operation.ID)}
	default:
		return OperationDispatch{}, fmt.Errorf("%w: Image import Provider target changed", ErrConflict)
	}
	digestValue, err := nodeproto.ImageImportInputDigest(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("build Image import digest: %w", err)
	}
	request.Operation.InputDigest = digestValue
	request.SourceURL = nil
	if request.ValidateIntent() != nil {
		return OperationDispatch{}, fmt.Errorf("built Image import request is invalid")
	}
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 1<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Image import dispatch")
	}
	if _, err := tx.StartDataTransfer(ctx, transfer.ID); err != nil {
		return OperationDispatch{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, hostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodImageImport,
		string(payload), digestValue, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) prepareImageImportTransfer(ctx context.Context, operation domain.Operation,
	intent domain.ImportImageIntent, hostID domain.HostID, official bool, origin *url.URL) (domain.DataTransfer, error) {
	transfer, err := tx.dataTransferByOperation(ctx, operation.ID)
	if err == nil {
		return transfer, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return domain.DataTransfer{}, err
	}
	source, err := tx.imageRevisionSource(ctx, intent.RevisionID)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	defer clear(source.URL)
	downloadURL, err := imageDownloadURL(source.URL, official, origin)
	if err != nil {
		return domain.DataTransfer{}, err
	}
	defer clear(downloadURL)
	if source.ExpectedDigest != "" && intent.SourceManifest.Digest != source.ExpectedDigest {
		return domain.DataTransfer{}, fmt.Errorf("%w: ImageRevision source digest changed", ErrConflict)
	}
	transfer, err = tx.CreateImageImportDataTransfer(ctx, operation.ID,
		domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointCatalog, ID: string(intent.RevisionID)},
		domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost, ID: strconv.FormatInt(int64(hostID), 10)},
		intent.SourceManifest, tx.now.Add(24*time.Hour))
	if err != nil {
		return domain.DataTransfer{}, err
	}
	authorizationRaw := sha256.Sum256(bytesJoin([]byte("image-source-v1"), []byte(operation.ID),
		[]byte(transfer.ID), []byte(intent.SourceManifest.Digest), downloadURL))
	transfer, err = tx.AuthorizeExternalDataTransfer(ctx, transfer.ID,
		"sha256:"+hex.EncodeToString(authorizationRaw[:]))
	if err != nil {
		return domain.DataTransfer{}, err
	}
	if _, err := tx.CreateOperationSecret(ctx, operation.ID, domain.SecretDirectionInput,
		domain.OperationSecretImageSource, downloadURL, transfer.ExpiresAt); err != nil {
		return domain.DataTransfer{}, err
	}
	return transfer, nil
}

// The configured origin affects new transfers only; signed revision sources
// remain unchanged and existing transfers retain their authorized URL.
func imageDownloadURL(source []byte, official bool, origin *url.URL) ([]byte, error) {
	if !official || origin == nil {
		return source, nil
	}
	parsed, err := url.Parse(string(source))
	if err != nil {
		return nil, fmt.Errorf("parse official image source: %w", err)
	}
	parsed.Scheme, parsed.Host = origin.Scheme, origin.Host
	return []byte(parsed.String()), nil
}

// CompleteImageImport atomically publishes a verified copy, consumes the
// source bearer, closes DataTransfer, and completes the Manager Operation.
func (s *Platform) CompleteImageImport(ctx context.Context, dispatch OperationDispatch) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeImageImport || current.Method != nodeproto.MethodImageImport ||
			current.State != OperationDispatchAcknowledged || current.NodeState != domain.OperationStateSucceeded ||
			len(current.NodeResult) == 0 || operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Image import is not ready to complete", ErrConflict)
		}
		request, requestErr := nodeproto.DecodePayload[nodeproto.ImageImportRequest](current.Payload, 1<<20)
		result, resultErr := nodeproto.DecodePayload[nodeproto.ImageImportResult](current.NodeResult, 64<<10)
		if requestErr != nil || request.ValidateIntent() != nil || resultErr != nil || !result.Matches(request) {
			return fmt.Errorf("%w: Node Image result differs from durable intent", ErrConflict)
		}
		var copyID, copyState, copyKind string
		var copyMedia, copyObject *string
		if err := tx.rw.QueryRowContext(ctx, `SELECT id, state, backend_kind, pve_media_volume_id, native_object_path FROM image_copies
			WHERE revision_id = ? AND storage_pool_id IS NOT DISTINCT FROM ?
			  AND storage_location_id IS NOT DISTINCT FROM ? AND operation_id = ?`, request.RevisionID,
			nullStoragePoolID(request.Storage.PoolID), nullStorageLocationID(request.Storage.LocationID),
			operation.ID).Scan(&copyID, &copyState, &copyKind, &copyMedia, &copyObject); err != nil {
			return err
		}
		if copyState != "staging" || request.Native != nil &&
			(copyKind != "native_base" && copyKind != "native_media" || copyObject == nil ||
				*copyObject != result.Ref.Native.ObjectPath) || request.PVE != nil && copyKind != "pve_template" ||
			request.PVEMedia != nil && (copyKind != "pve_media" || copyMedia != nil) {
			return fmt.Errorf("%w: staged ImageCopy changed", ErrConflict)
		}
		if request.PVE != nil {
			pve := result.Ref.PVE
			updated, updateErr := tx.rw.ExecContext(ctx, `UPDATE image_copies SET
				pve_guest_type = ?, pve_template_vmid = ?, pve_system_disk = ?, updated_at = ?
				WHERE id = ? AND state = 'staging' AND pve_template_vmid IS NULL
				  AND pve_system_disk IS NULL AND native_object_path IS NULL`, pve.GuestType,
				pve.TemplateVMID, pve.SystemDisk, databaseTime(tx.now), copyID)
			if updateErr != nil {
				return dbError(updateErr)
			}
			if err := requireChanged(updated); err != nil {
				return fmt.Errorf("%w: staged PVE ImageCopy changed", ErrConflict)
			}
		} else if request.PVEMedia != nil {
			updated, updateErr := tx.rw.ExecContext(ctx, `UPDATE image_copies SET
				pve_media_volume_id = ?, updated_at = ?
				WHERE id = ? AND state = 'staging' AND pve_media_volume_id IS NULL
				  AND pve_guest_type IS NULL AND pve_template_vmid IS NULL
				  AND pve_system_disk IS NULL AND native_object_path IS NULL`,
				result.Ref.PVEMedia.VolumeID, databaseTime(tx.now), copyID)
			if updateErr != nil {
				return dbError(updateErr)
			}
			if err := requireChanged(updated); err != nil {
				return fmt.Errorf("%w: staged PVE media ImageCopy changed", ErrConflict)
			}
		}
		transfer, err := tx.GetDataTransfer(ctx, request.TransferID)
		if err != nil {
			return err
		}
		if transfer.Manifest != request.Manifest {
			return fmt.Errorf("%w: Image DataTransfer changed", ErrConflict)
		}
		transfer, err = tx.SealImageImportDataTransfer(ctx, transfer.ID, result.Digest, result.SizeBytes)
		if err != nil {
			return err
		}
		if err := tx.sealImageRevision(ctx, request.RevisionID, result.Digest, result.SizeBytes); err != nil {
			return err
		}
		if transfer.State == domain.DataTransferStateTransferring {
			transfer, err = tx.SetDataTransferState(ctx, transfer.ID,
				domain.DataTransferStateTransferring, domain.DataTransferStateVerifying)
			if err == nil {
				transfer, err = tx.SetDataTransferState(ctx, transfer.ID,
					domain.DataTransferStateVerifying, domain.DataTransferStateSucceeded)
			}
		} else if transfer.State == domain.DataTransferStateUncertain {
			transfer, err = tx.SetDataTransferState(ctx, transfer.ID,
				domain.DataTransferStateUncertain, domain.DataTransferStateSucceeded)
		} else {
			err = fmt.Errorf("%w: Image DataTransfer is not completable", ErrConflict)
		}
		if err != nil || transfer.State != domain.DataTransferStateSucceeded {
			return err
		}
		if err := tx.MarkImageCopyReady(ctx, copyID); err != nil {
			return err
		}
		if request.PVE != nil {
			allocation, allocationErr := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET
				state = 'bound', updated_at = ? WHERE operation_id = ? AND kind = 'pve_vmid'
				  AND value = ? AND state IN ('reserved', 'uncertain')`, databaseTime(tx.now),
				operation.ID, strconv.FormatUint(uint64(request.PVE.VMID), 10))
			if allocationErr != nil {
				return dbError(allocationErr)
			}
			if err := requireChanged(allocation); err != nil {
				return fmt.Errorf("%w: PVE Image allocation changed", ErrConflict)
			}
		}
		if err := tx.applyInputOperationSecret(ctx, operation, domain.OperationSecretImageSource); err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}

func pveCatalogMediaName(operationID domain.OperationID) string {
	return "virtoka-" + string(operationID) + ".iso"
}

func pveCatalogTemplateName(revision uint64, digest string) string {
	fingerprint := strings.TrimPrefix(digest, "sha256:")
	if _, suffix, found := strings.Cut(fingerprint, "_"); found {
		fingerprint = suffix
	}
	if len(fingerprint) > 12 {
		fingerprint = fingerprint[:12]
	}
	return fmt.Sprintf("catalog-r%d-%s", revision, fingerprint)
}

func (tx *PlatformTx) sealImageRevision(ctx context.Context, id domain.ImageRevisionID,
	digest string, size domain.Bytes) error {
	if !validSHA256Digest(digest) || size == 0 || size > domain.MaximumCatalogImageBytes {
		return fmt.Errorf("%w: verified ImageRevision content is invalid", ErrInvalid)
	}
	var storedDigest string
	var storedSize databaseBytes
	if err := tx.rw.QueryRowContext(ctx, `SELECT digest, size_bytes FROM image_revisions
		WHERE id = ? FOR UPDATE`, id).Scan(&storedDigest, &storedSize); err != nil {
		return dbError(err)
	}
	currentSize, err := readDBBytes(storedSize)
	if err != nil {
		return err
	}
	if storedDigest == digest && currentSize == size {
		return nil
	}
	if storedDigest != "" || currentSize != 0 {
		return fmt.Errorf("%w: ImageRevision content changed", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE image_revisions SET digest = ?, size_bytes = ?
		WHERE id = ? AND retired_at IS NULL AND digest = '' AND size_bytes = 0`,
		digest, dbBytes(size), id)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: ImageRevision content changed", ErrConflict)
	}
	return nil
}

func (tx *PlatformTx) failImageImport(ctx context.Context, operation domain.Operation) error {
	if operation.Type != domain.OperationTypeImageImport {
		return fmt.Errorf("%w: Image import Operation is required", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE image_copies SET state = 'failed', updated_at = ?
		WHERE operation_id = ? AND state = 'staging'`, databaseTime(tx.now), operation.ID); err != nil {
		return dbError(err)
	}
	transfer, err := tx.dataTransferByOperation(ctx, operation.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if err == nil && transfer.State != domain.DataTransferStateFailed && transfer.State != domain.DataTransferStateExpired {
		if _, err := tx.SetDataTransferState(ctx, transfer.ID, transfer.State, domain.DataTransferStateFailed); err != nil {
			return err
		}
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'released',
		updated_at = ?, released_at = ? WHERE operation_id = ? AND kind = 'pve_vmid'
		AND state IN ('reserved', 'uncertain')`, now, now, operation.ID); err != nil {
		return dbError(err)
	}
	if err := tx.releasePVEAllocator(ctx, operation.ID); err != nil {
		return err
	}
	if _, err := readOperationSecret(ctx, tx.rw, operation.ID, domain.SecretDirectionInput,
		domain.OperationSecretImageSource); errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return tx.discardInputOperationSecret(ctx, operation, domain.OperationSecretImageSource)
}

func (tx *PlatformTx) markImageImportUncertain(ctx context.Context, operation domain.Operation) error {
	transfer, err := tx.dataTransferByOperation(ctx, operation.ID)
	if err != nil {
		return err
	}
	if transfer.State == domain.DataTransferStateUncertain {
		return nil
	}
	if transfer.State != domain.DataTransferStateTransferring && transfer.State != domain.DataTransferStateVerifying {
		return fmt.Errorf("%w: Image DataTransfer cannot become uncertain", ErrConflict)
	}
	if _, err = tx.SetDataTransferState(ctx, transfer.ID, transfer.State, domain.DataTransferStateUncertain); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_allocations SET state = 'uncertain', updated_at = ?
		WHERE operation_id = ? AND kind = 'pve_vmid' AND state = 'reserved'`, databaseTime(tx.now), operation.ID); err != nil {
		return dbError(err)
	}
	return tx.releasePVEAllocator(ctx, operation.ID)
}
