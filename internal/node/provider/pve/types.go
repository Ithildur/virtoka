package pve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// Probe is the local topology identity and capability result.
type Probe struct {
	Version         string                     `json:"version"`
	ClusterIdentity string                     `json:"cluster_identity"`
	ClusterName     string                     `json:"cluster_name,omitempty"`
	NodeName        string                     `json:"node_name"`
	Quorate         bool                       `json:"quorate"`
	Nodes           []nodeproto.PVEClusterNode `json:"nodes"`
	CPUTypes        []string                   `json:"cpu_types,omitempty"`
	Capabilities    domain.CapabilitySet       `json:"capabilities"`
}

// Guest is a bounded PVE observation and not a platform Server identity.
type Guest = domain.PVEBackendObservation

type clusterStatus struct {
	Type    string  `json:"type"`
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Node    string  `json:"node"`
	NodeID  pveUint `json:"nodeid"`
	Online  pveBool `json:"online"`
	Quorate pveBool `json:"quorate"`
}

type guestResource struct {
	VMID      pveUint  `json:"vmid"`
	Type      string   `json:"type"`
	Node      string   `json:"node"`
	Name      string   `json:"name"`
	Status    string   `json:"status"`
	QMPStatus string   `json:"qmpstatus"`
	CPUs      pveUint  `json:"cpus"`
	Template  pveBool  `json:"template"`
	MaxCPU    pveUint  `json:"maxcpu"`
	MaxMem    pveUint  `json:"maxmem"`
	MaxDisk   pveUint  `json:"maxdisk"`
	CPU       pveRatio `json:"cpu"`
	Mem       pveUint  `json:"mem"`
	Disk      pveUint  `json:"disk"`
	Uptime    pveUint  `json:"uptime"`
	NetIn     *pveUint `json:"netin"`
	NetOut    *pveUint `json:"netout"`
	Tags      string   `json:"tags"`
}

type guestConfig struct {
	Tags   string `json:"tags"`
	Digest string `json:"digest"`
}

type nodeStatus struct {
	CPU     pveRatio `json:"cpu"`
	Uptime  pveUint  `json:"uptime"`
	CPUInfo struct {
		CPUs  pveUint `json:"cpus"`
		Model string  `json:"model"`
	} `json:"cpuinfo"`
	Memory struct {
		Total pveUint `json:"total"`
		Used  pveUint `json:"used"`
	} `json:"memory"`
	RootFS struct {
		Total pveUint `json:"total"`
		Used  pveUint `json:"used"`
	} `json:"rootfs"`
}

type nodeRRDPoint struct {
	Time   pveUint                   `json:"time"`
	CPU    pveOptionalRatio          `json:"cpu"`
	NetIn  pveOptionalBytesPerSecond `json:"netin"`
	NetOut pveOptionalBytesPerSecond `json:"netout"`
}

type guestAgentInterface struct {
	Name            string                `json:"name"`
	HardwareAddress string                `json:"hardware-address"`
	IPAddresses     []guestAgentIPAddress `json:"ip-addresses"`
}

type guestAgentIPAddress struct {
	Address string  `json:"ip-address"`
	Type    string  `json:"ip-address-type"`
	Prefix  pveUint `json:"prefix"`
}

type storageStatus struct {
	Storage string  `json:"storage"`
	Type    string  `json:"type"`
	Content string  `json:"content"`
	Active  pveBool `json:"active"`
	Enabled pveBool `json:"enabled"`
	Shared  pveBool `json:"shared"`
	Total   pveUint `json:"total"`
	Used    pveUint `json:"used"`
	Avail   pveUint `json:"avail"`
}

type networkStatus struct {
	Interface       string  `json:"iface"`
	Type            string  `json:"type"`
	Active          pveBool `json:"active"`
	BridgeVLANAware pveBool `json:"bridge_vlan_aware"`
	BridgePorts     string  `json:"bridge_ports"`
	BondSlaves      string  `json:"slaves"`
	VLANParent      string  `json:"vlan-raw-device"`
	CIDR            string  `json:"cidr"`
	CIDR6           string  `json:"cidr6"`
}

type pendingConfigEntry struct {
	Key     string          `json:"key"`
	Pending json.RawMessage `json:"pending"`
	Delete  json.RawMessage `json:"delete"`
}

type haServiceStatus struct {
	ServiceID string `json:"sid"`
	Status    string `json:"status"`
	State     string `json:"state"`
	Request   string `json:"request_state"`
}

// pveUint is deliberately confined to the PVE boundary. PVE endpoints may
// encode the same non-negative integer as either a JSON number or a decimal
// string, while the public platform API has a stricter lossless encoding.
type pveUint uint64

func (value *pveUint) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return fmt.Errorf("empty PVE integer")
	}
	if raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return err
		}
		raw = []byte(encoded)
	}
	if len(raw) == 0 || len(raw) > 1 && raw[0] == '0' {
		return fmt.Errorf("invalid PVE integer")
	}
	for _, digit := range raw {
		if digit < '0' || digit > '9' {
			return fmt.Errorf("invalid PVE integer")
		}
	}
	parsed, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid PVE integer")
	}
	*value = pveUint(parsed)
	return nil
}

// pveBool accepts the actual PVE wire forms without leaking that looseness
// into domain or public API types.
type pveBool bool

func (value *pveBool) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte("1")) || bytes.Equal(raw, []byte(`"1"`)) {
		*value = true
		return nil
	}
	if bytes.Equal(raw, []byte("false")) || bytes.Equal(raw, []byte("0")) || bytes.Equal(raw, []byte(`"0"`)) {
		*value = false
		return nil
	}
	return fmt.Errorf("invalid PVE boolean")
}

type pveBytesPerSecond float64

func (value *pveBytesPerSecond) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 1 && raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return err
		}
		raw = []byte(encoded)
	}
	parsed, err := strconv.ParseFloat(string(raw), 64)
	// One EiB/s is already far outside the supported physical domain and keeps
	// the later bytes/s to bits/s conversion safely below uint64 overflow.
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > 1<<60 {
		return fmt.Errorf("invalid PVE network rate")
	}
	*value = pveBytesPerSecond(parsed)
	return nil
}

type pveOptionalBytesPerSecond struct {
	Value pveBytesPerSecond
	Valid bool
}

func (value *pveOptionalBytesPerSecond) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		*value = pveOptionalBytesPerSecond{}
		return nil
	}
	var parsed pveBytesPerSecond
	if err := parsed.UnmarshalJSON(raw); err != nil {
		return err
	}
	*value = pveOptionalBytesPerSecond{Value: parsed, Valid: true}
	return nil
}

// pveRatio normalizes PVE's number-or-string ratio at the Provider boundary.
// Floating point never leaves this disposable observability adapter.
type pveRatio uint16

func (value *pveRatio) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 1 && raw[0] == '"' {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return err
		}
		raw = []byte(encoded)
	}
	parsed, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > 1 {
		return fmt.Errorf("invalid PVE ratio")
	}
	*value = pveRatio(math.Round(parsed * 10_000))
	return nil
}

type pveOptionalRatio struct {
	Value pveRatio
	Valid bool
}

func (value *pveOptionalRatio) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		*value = pveOptionalRatio{}
		return nil
	}
	var parsed pveRatio
	if err := parsed.UnmarshalJSON(raw); err != nil {
		return err
	}
	*value = pveOptionalRatio{Value: parsed, Valid: true}
	return nil
}
