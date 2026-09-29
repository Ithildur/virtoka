package provider

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/pbsrepo"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// BackupCreateReconcile is the complete observation of one previously
// accepted Backup operation. GuestThawRecovered records a safety event even
// when the Backup itself failed and therefore has no result manifest.
type BackupCreateReconcile struct {
	Result             nodeproto.BackupCreateResult
	State              domain.OperationState
	GuestThawRecovered bool
}

// PBSRepository is the snapshot transport used by both backup providers.
type PBSRepository interface {
	Publish(context.Context, domain.ServerID, int64, []pbsrepo.Archive, domain.Bytes) (string, error)
	Exists(context.Context, string) (bool, error)
	Fetch(context.Context, string, string, string, string, domain.Bytes, domain.Bytes) error
	FetchBounded(context.Context, string, string, string, string, domain.Bytes, domain.Bytes) (domain.Bytes, error)
	Forget(context.Context, string) error
	Close() error
}

// OpenPBS opens the PBS revision and credentials attached to this operation.
func OpenPBS(root string, operationID domain.OperationID, target nodeproto.BackupRepositoryTarget) (PBSRepository, error) {
	if !target.IsPBS() || target.Secrets.PBS == nil {
		return nil, ErrInvalidTarget
	}
	return pbsrepo.New(root, operationID, *target.PBS, *target.Secrets.PBS)
}
