package control

import (
	"context"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type ReverseDNSProviderCreate struct {
	Name             string `json:"name"`
	Server           string `json:"server"`
	Zone             string `json:"zone"`
	KeyName          string `json:"key_name"`
	Algorithm        string `json:"algorithm"`
	Secret           string `json:"secret"`
	TTL              uint32 `json:"ttl"`
	TimeoutSeconds   uint8  `json:"timeout_seconds"`
	ApprovalRequired bool   `json:"approval_required"`
}

type ReverseDNSRequestCreate struct {
	AssignmentID string `json:"assignment_id"`
	Hostname     string `json:"hostname"`
}

type ReverseDNSReview struct {
	Approve bool   `json:"approve"`
	Reason  string `json:"reason"`
}

func (service *ManagementService) CreateReverseDNSProvider(ctx context.Context,
	actor domain.AuthPrincipal, command Command, input ReverseDNSProviderCreate) (domain.ReverseDNSProvider, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator); err != nil {
		return domain.ReverseDNSProvider{}, false, err
	}
	return runCommand(ctx, service, actor, command, "POST", "/api/v1/reverse-dns-providers", input, 201,
		func(tx *store.PlatformTx) (domain.ReverseDNSProvider, error) {
			item, err := tx.CreateReverseDNSProvider(ctx, store.ReverseDNSProviderCreate{
				Name: input.Name, Server: input.Server, Zone: input.Zone, KeyName: input.KeyName,
				Algorithm: input.Algorithm, Secret: input.Secret, TTL: input.TTL,
				TimeoutSeconds: input.TimeoutSeconds, ApprovalRequired: input.ApprovalRequired,
			})
			if err != nil {
				return domain.ReverseDNSProvider{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "reverse_dns.provider.create",
				domain.ResourceRef{Kind: domain.ResourceKindReverseDNSProvider, ID: string(item.ID)}, nil, item); err != nil {
				return domain.ReverseDNSProvider{}, err
			}
			return item, nil
		})
}

func (service *ManagementService) RequestReverseDNS(ctx context.Context, actor domain.AuthPrincipal,
	command Command, serverID domain.ServerID, input ReverseDNSRequestCreate) (domain.ReverseDNSRecord, bool, error) {
	facts, err := service.store.ServerAccessFacts(ctx, serverID, service.now().UTC(), actor)
	if err != nil {
		return domain.ReverseDNSRecord{}, false, err
	}
	if err := AuthorizeServer(actor, facts, domain.ActionServerReverseDNS); err != nil {
		return domain.ReverseDNSRecord{}, false, err
	}
	scope := "/api/v1/servers/" + string(serverID) + "/reverse-dns"
	item, reused, err := runCommand(ctx, service, actor, command, "POST", scope, input, 201,
		func(tx *store.PlatformTx) (domain.ReverseDNSRecord, error) {
			created, err := tx.RequestReverseDNS(ctx, serverID, input.AssignmentID, input.Hostname, actor.ID)
			if err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "reverse_dns.request",
				domain.ResourceRef{Kind: domain.ResourceKindReverseDNSRecord, ID: created.ID}, nil, created); err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			return created, nil
		})
	if err != nil || item.State != domain.ReverseDNSApplying {
		return item, reused, err
	}
	item, err = service.applyReverseDNS(ctx, item.ID)
	return item, reused, err
}

func (service *ManagementService) ReviewReverseDNS(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id string, input ReverseDNSReview) (domain.ReverseDNSRecord, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.ReverseDNSRecord{}, false, err
	}
	scope := "/api/v1/reverse-dns/requests/" + id + "/reviews"
	item, reused, err := runCommand(ctx, service, actor, command, "POST", scope, input, 200,
		func(tx *store.PlatformTx) (domain.ReverseDNSRecord, error) {
			before, err := tx.GetReverseDNSRecord(ctx, id)
			if err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			updated, err := tx.ReviewReverseDNS(ctx, id, actor.ID, input.Approve, input.Reason)
			if err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "reverse_dns.review",
				domain.ResourceRef{Kind: domain.ResourceKindReverseDNSRecord, ID: id}, before, updated); err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			return updated, nil
		})
	if err != nil || item.State != domain.ReverseDNSApplying {
		return item, reused, err
	}
	item, err = service.applyReverseDNS(ctx, item.ID)
	return item, reused, err
}

func (service *ManagementService) RetryReverseDNS(ctx context.Context, actor domain.AuthPrincipal,
	command Command, id string) (domain.ReverseDNSRecord, bool, error) {
	if err := requireManagement(actor, "providers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.ReverseDNSRecord{}, false, err
	}
	scope := "/api/v1/reverse-dns/requests/" + id + "/retry"
	item, reused, err := runCommand(ctx, service, actor, command, "POST", scope, struct{}{}, 200,
		func(tx *store.PlatformTx) (domain.ReverseDNSRecord, error) {
			before, err := tx.GetReverseDNSRecord(ctx, id)
			if err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			updated, err := tx.RetryReverseDNS(ctx, id, actor.ID)
			if err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "reverse_dns.retry",
				domain.ResourceRef{Kind: domain.ResourceKindReverseDNSRecord, ID: id}, before, updated); err != nil {
				return domain.ReverseDNSRecord{}, err
			}
			return updated, nil
		})
	if err != nil {
		return item, reused, err
	}
	item, err = service.applyReverseDNS(ctx, item.ID)
	return item, reused, err
}

func (service *ManagementService) applyReverseDNS(ctx context.Context,
	id string) (domain.ReverseDNSRecord, error) {
	before, err := service.store.GetReverseDNSRecord(ctx, id)
	if err != nil || before.State != domain.ReverseDNSApplying {
		return before, err
	}
	release, err := service.reverseDNSLocks.Acquire(ctx, before.AssignmentID)
	if err != nil {
		return domain.ReverseDNSRecord{}, err
	}
	defer release()
	before, err = service.store.GetReverseDNSRecord(ctx, id)
	if err != nil || before.State != domain.ReverseDNSApplying {
		return before, err
	}
	runtime, err := service.store.GetReverseDNSRuntime(ctx, before.ProviderID)
	errorCode := "credential_unavailable"
	var updateErr error
	if err == nil {
		updateErr = service.reverseDNS.SetPTR(ctx, runtime, before.Address, before.Hostname)
		clear(runtime.Secret)
		errorCode = "update_failed"
	} else {
		updateErr = err
	}
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var after domain.ReverseDNSRecord
	err = service.store.Write(finalizeCtx, func(tx *store.PlatformTx) error {
		var finishErr error
		after, finishErr = tx.FinishReverseDNS(finalizeCtx, id, before.AttemptedAt, updateErr == nil, errorCode)
		if finishErr != nil {
			return finishErr
		}
		beforeJSON, jsonErr := auditJSON(before)
		if jsonErr != nil {
			return jsonErr
		}
		afterJSON, jsonErr := auditJSON(after)
		if jsonErr != nil {
			return jsonErr
		}
		result := domain.AuditSucceeded
		if updateErr != nil {
			result = domain.AuditFailed
		}
		_, jsonErr = tx.AppendAudit(finalizeCtx, store.AuditCreate{RequestID: "reverse-dns-apply/" + id,
			Actor:  domain.PrincipalRef{Kind: domain.PrincipalKindSystem, ID: "reverse-dns", Role: domain.RoleAdministrator},
			Action: "reverse_dns.apply", Resource: domain.ResourceRef{Kind: domain.ResourceKindReverseDNSRecord, ID: id},
			Before: beforeJSON, After: afterJSON, Result: result})
		return jsonErr
	})
	return after, err
}
