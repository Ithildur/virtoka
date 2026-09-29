package httpresource

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodepair"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
)

// MeterAuditor verifies the retained Node and Panel usage evidence on request.
type MeterAuditor interface {
	AuditMeter(context.Context, domain.HostID) error
}

// HostRefresher performs one bounded typed Node observation pass.
type HostRefresher interface {
	Refresh(context.Context, domain.HostID, bool) error
	ReadMeterHistory(context.Context, domain.HostID,
		nodeproto.MeterHistoryListRequest) (nodeproto.MeterHistoryListResponse, error)
	ProbeStorageLocation(context.Context, domain.HostID,
		nodeproto.NativeStorageProbeRequest) (nodeproto.NativeStorageProbeResponse, error)
	QualifyStorageLocation(context.Context, domain.HostID,
		nodeproto.NativeStorageQualificationRequest) (nodeproto.NativeStorageQualificationResponse, error)
}

// HostConnections exposes only the live per-Host control-lane fact required
// by HTTP representations.
type HostConnections interface {
	Connected(domain.HostID, string) bool
}

// HostEnroller is the narrow synchronous bootstrap surface. Bootstrap
// credentials never enter a generic command or durable Operation payload.
type HostEnroller interface {
	ProbeHostKey(context.Context, domain.HostID, enrollment.AuditContext) (domain.Host, error)
	ConfirmHostKey(context.Context, domain.HostID, string, enrollment.AuditContext) (domain.Host, error)
	ChangeHostEndpoint(context.Context, domain.HostID, domain.SSHAddress, enrollment.AuditContext) (domain.Host, error)
	ChangeHostEnrollment(context.Context, domain.HostID, domain.ProviderProfile, domain.SSHAddress, enrollment.AuditContext) (domain.Host, error)
	Enroll(context.Context, domain.HostID, string, enrollment.BootstrapCredential, enrollment.EnrollOptions, enrollment.AuditContext) (domain.Host, error)
	RepairControlIdentity(context.Context, domain.HostID, string, enrollment.BootstrapCredential, enrollment.AuditContext) (domain.Host, error)
	RotateIdentity(context.Context, domain.HostID, string, enrollment.AuditContext) (domain.Operation, error)
	SetHostMaintenance(context.Context, domain.HostID, bool, enrollment.AuditContext) (domain.Host, error)
	RemoveHost(context.Context, domain.HostID, string, bool, enrollment.AuditContext) (domain.Operation, error)
	StartPairing(context.Context, domain.HostID, enrollment.PairingOptions, enrollment.AuditContext) (enrollment.PairingWindow, error)
	PairingAvailable() bool
	Pairing(domain.HostID) (enrollment.PairingWindow, error)
	CancelPairing(context.Context, domain.HostID, enrollment.AuditContext) error
	PairIdentity(context.Context, nodepair.IdentityRequest) (nodepair.Identity, error)
	CompletePairing(context.Context, nodepair.Completion) (domain.Host, error)
	BuildManualPackage(context.Context, domain.HostID, enrollment.PairingOptions, enrollment.AuditContext) (*enrollment.ManualPackage, error)
}
