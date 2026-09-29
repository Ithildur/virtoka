// Package controlrenew rotates per-Host mTLS certificates without SSH or
// Panel-side private-key storage.
package controlrenew

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/controltls"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type Caller interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method,
		domain.OperationID, any, any) error
}

type Connections interface {
	HasIdentity(domain.HostID, string, string) bool
	WaitIdentity(context.Context, domain.HostID, string, string) error
	Disconnect(domain.HostID)
}

const (
	renewalWindow  = 30 * 24 * time.Hour
	hostTimeout    = 2 * time.Minute
	maxConcurrency = 8
	batchSize      = 256
)

// Config identifies the server certificate and its files.
type Config struct {
	ServerFiles controltls.Files
	ServerName  string
}

type Worker struct {
	store       *store.Platform
	nodes       Caller
	connections Connections
	authority   *controltls.Authority
	logger      *slog.Logger
	config      Config
}

func New(platform *store.Platform, nodes Caller, connections Connections,
	authority *controltls.Authority, logger *slog.Logger, config Config) (*Worker, error) {
	if platform == nil || nodes == nil || connections == nil || authority == nil || logger == nil ||
		config.ServerName == "" ||
		config.ServerFiles.CACertificate == "" || config.ServerFiles.CAKey == "" ||
		config.ServerFiles.ServerCertificate == "" || config.ServerFiles.ServerKey == "" {
		return nil, fmt.Errorf("control certificate renewal configuration is invalid")
	}
	return &Worker{store: platform, nodes: nodes, connections: connections,
		authority: authority, logger: logger, config: config}, nil
}

// RunPass renews the server certificate and processes due host rotations.
func (worker *Worker) RunPass(ctx context.Context) {
	renewed, err := controltls.RenewServerCertificate(worker.config.ServerFiles,
		worker.config.ServerName, renewalWindow)
	if err != nil {
		if ctx.Err() == nil {
			worker.logger.Error("control server certificate renewal failed", "error", err)
		}
	} else if renewed {
		worker.logger.Info("control server certificate renewed")
	}
	renewBefore := time.Now().UTC().Add(renewalWindow)
	var after domain.HostID
	for {
		renewals, err := worker.store.ListHostControlRenewals(ctx,
			renewBefore, after, batchSize)
		if err != nil {
			if ctx.Err() == nil {
				worker.logger.Error("list Host control renewals failed", "error", err)
			}
			return
		}
		semaphore := make(chan struct{}, maxConcurrency)
		var tasks sync.WaitGroup
		for _, renewal := range renewals {
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				tasks.Wait()
				return
			}
			tasks.Add(1)
			go func(renewal store.HostControlRenewal) {
				defer tasks.Done()
				defer func() { <-semaphore }()
				hostContext, cancel := context.WithTimeout(ctx, hostTimeout)
				defer cancel()
				if err := worker.renew(hostContext, renewal); err != nil && hostContext.Err() == nil {
					worker.logger.Warn("Host control certificate renewal pending",
						"host_id", renewal.HostID, "error", err)
				}
			}(renewal)
		}
		tasks.Wait()
		if len(renewals) < batchSize {
			return
		}
		after = renewals[len(renewals)-1].HostID
	}
}

func (worker *Worker) renew(ctx context.Context, renewal store.HostControlRenewal) error {
	pending := renewal.Pending
	if pending == nil {
		var prepared nodeproto.ControlIdentityPrepareResponse
		if err := worker.nodes.Call(ctx, renewal.HostID, nodeproto.ProtocolMaintenanceV1,
			nodeproto.MethodControlIdentityPrepare, "",
			nodeproto.ControlIdentityPrepareRequest{InstallationID: renewal.InstallationID}, &prepared); err != nil {
			return err
		}
		if prepared.Validate() != nil || prepared.InstallationID != renewal.InstallationID ||
			prepared.CurrentFingerprint != renewal.Active.Fingerprint {
			return fmt.Errorf("Node active control identity differs from Panel")
		}
		issued, err := worker.authority.IssueHostCSR(int64(renewal.HostID), prepared.CSR)
		if err != nil {
			return err
		}
		if issued.KeyFingerprint != prepared.CandidateKeyFingerprint {
			return fmt.Errorf("issued control certificate key differs from Node CSR")
		}
		created, err := worker.store.CreatePendingHostControlRotation(ctx, renewal.HostID,
			issued.Fingerprint, issued.KeyFingerprint, issued.Serial, issued.ExpiresAt, issued.Certificate)
		if err != nil {
			return err
		}
		pending = &created
	}
	if !worker.connections.HasIdentity(renewal.HostID, renewal.InstallationID, pending.Fingerprint) {
		var installed nodeproto.ControlIdentityInstallResponse
		request := nodeproto.ControlIdentityInstallRequest{
			InstallationID: renewal.InstallationID, CandidateKeyFingerprint: pending.KeyFingerprint,
			CertificateFingerprint: pending.Fingerprint, Certificate: pending.Certificate,
		}
		if err := worker.nodes.Call(ctx, renewal.HostID, nodeproto.ProtocolMaintenanceV1,
			nodeproto.MethodControlIdentityInstall, "", request, &installed); err != nil {
			return err
		}
		if installed.Validate() != nil || installed.InstallationID != renewal.InstallationID ||
			installed.Fingerprint != pending.Fingerprint || !installed.ExpiresAt.Equal(pending.ExpiresAt) {
			return fmt.Errorf("Node installed a different control identity")
		}
		if err := worker.connections.WaitIdentity(ctx, renewal.HostID,
			renewal.InstallationID, pending.Fingerprint); err != nil {
			return err
		}
	}
	if err := worker.store.CommitHostControlRotation(ctx, renewal.HostID,
		renewal.Active.ID, pending.ID); err != nil {
		return err
	}
	worker.connections.Disconnect(renewal.HostID)
	return nil
}
