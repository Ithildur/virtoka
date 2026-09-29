package vf

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type networkInterface struct {
	IPv4 []address `json:"ipv4"`
	IPv6 []subnet  `json:"ipv6"`
}
type address struct {
	Address string `json:"address"`
}
type subnet struct {
	Subnet string `json:"subnet"`
	CIDR   int    `json:"cidr"`
}
type serverView struct {
	ID           int64         `json:"id"`
	OwnerID      int64         `json:"ownerId"`
	HypervisorID domain.HostID `json:"hypervisorId"`
	Suspended    bool          `json:"suspended"`
	Created      time.Time     `json:"created"`
	Name         string        `json:"name"`
	Hostname     *string       `json:"hostname" jsonschema:"nullable"`
	Settings     struct {
		Resources struct {
			Memory  uint64  `json:"memory"`
			Storage uint64  `json:"storage"`
			CPU     uint32  `json:"cpuCores"`
			Traffic float64 `json:"traffic"`
		} `json:"resources"`
	} `json:"settings"`
	Network struct {
		Interfaces []networkInterface `json:"interfaces"`
	} `json:"network"`
}

func (h *handler) readServer(ctx context.Context, id domain.ServerID) (serverView, error) {
	var out serverView
	s, err := h.db.GetServerSummary(ctx, id)
	if err != nil {
		return out, err
	}
	if s.Server.Lifecycle == domain.ServerLifecycleDeleted {
		return out, store.ErrNotFound
	}
	plan, err := h.db.GetPlanRevision(ctx, s.PlanRevisionID)
	if err != nil {
		return out, err
	}
	out.ID, out.Name = s.Server.Number, s.Server.Name
	owner, err := h.db.GetPlatformUser(ctx, s.OwnerID)
	if err != nil {
		return out, err
	}
	out.OwnerID, out.HypervisorID, out.Suspended, out.Created = owner.Number, s.HostID, s.Server.Suspended, s.Server.CreatedAt
	if !s.InstallationPending {
		out.Hostname = &s.Server.Name
	}
	res := &out.Settings.Resources
	res.CPU = plan.Spec.Resources.VCPUs
	res.Memory = uint64(plan.Spec.Resources.MemoryBytes) >> 20
	res.Storage = uint64(plan.Spec.Resources.StorageBytes) >> 30
	res.Traffic = float64(plan.Spec.Traffic.IncludedBytes) / float64(domain.BytesPerGB)
	nics, err := h.db.VFServerInterfaces(ctx, id)
	if err != nil {
		return out, err
	}
	out.Network.Interfaces = make([]networkInterface, 0, len(nics))
	for _, addresses := range nics {
		v := networkInterface{IPv4: []address{}, IPv6: []subnet{}}
		for _, prefix := range addresses {
			ip := prefix.Addr()
			if ip.Is4() {
				v.IPv4 = append(v.IPv4, address{ip.String()})
			} else {
				v.IPv6 = append(v.IPv6, subnet{ip.String(), prefix.Bits()})
			}
		}
		out.Network.Interfaces = append(out.Network.Interfaces, v)
	}
	return out, nil
}

func (h *handler) server(w http.ResponseWriter, r *http.Request) {
	id, err := h.serverID(r)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	out, err := h.readServer(r.Context(), id)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	httpboundary.WriteJSON(w, 200, data[serverView]{out})
}

type createServerRequest struct {
	ServiceRef           string      `json:"serviceRef"`
	UserID               json.Number `json:"userId"`
	PackageID            json.Number `json:"packageId"`
	HypervisorID         json.Number `json:"hypervisorId"`
	IPv4                 json.Number `json:"ipv4,omitempty"`
	CPUCores             json.Number `json:"cpuCores,omitempty"`
	Memory               json.Number `json:"memory,omitempty"`
	Storage              json.Number `json:"storage,omitempty"`
	Traffic              json.Number `json:"traffic,omitempty"`
	NetworkSpeedInbound  json.Number `json:"networkSpeedInbound,omitempty"`
	NetworkSpeedOutbound json.Number `json:"networkSpeedOutbound,omitempty"`
	NetworkProfile       json.Number `json:"networkProfile,omitempty"`
	StorageProfile       json.Number `json:"storageProfile,omitempty"`
}

var serviceRefPattern = regexp.MustCompile(`^(default|[A-Za-z][A-Za-z0-9]{0,4}):[1-9][0-9]{0,18}$`)

func (h *handler) createServer(w http.ResponseWriter, r *http.Request) {
	var input createServerRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		httpboundary.WriteJSON(w, 422, validation{[]string{"invalid server options"}})
		return
	}
	if !serviceRefPattern.MatchString(input.ServiceRef) {
		httpboundary.WriteJSON(w, 422, validation{[]string{"invalid or missing WHMCS serviceRef"}})
		return
	}
	numbers := make(map[string]int64)
	for key, value := range map[string]json.Number{
		"userId":               input.UserID,
		"packageId":            input.PackageID,
		"hypervisorId":         input.HypervisorID,
		"ipv4":                 input.IPv4,
		"cpuCores":             input.CPUCores,
		"memory":               input.Memory,
		"storage":              input.Storage,
		"traffic":              input.Traffic,
		"networkSpeedInbound":  input.NetworkSpeedInbound,
		"networkSpeedOutbound": input.NetworkSpeedOutbound,
		"networkProfile":       input.NetworkProfile,
		"storageProfile":       input.StorageProfile,
	} {
		if value == "" {
			continue
		}
		n, err := value.Int64()
		if err != nil || n < 0 {
			httpboundary.WriteJSON(w, 422, validation{[]string{"invalid " + key}})
			return
		}
		numbers[key] = n
	}
	if numbers["userId"] == 0 || numbers["packageId"] == 0 || numbers["hypervisorId"] == 0 {
		httpboundary.WriteJSON(w, 422, validation{[]string{"userId, packageId and hypervisorId are required"}})
		return
	}
	ctx := r.Context()
	id, err := h.management.PreallocateVFServer(ctx, httpboundary.AccountPrincipal(r), httpboundary.RequestID(ctx), input.ServiceRef, numbers)
	if err != nil {
		failure(w, r, err, "user or server not found")
		return
	}
	out, err := h.readServer(ctx, id)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	httpboundary.WriteJSON(w, 201, data[serverView]{out})
}
