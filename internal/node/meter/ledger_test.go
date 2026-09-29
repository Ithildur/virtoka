package meter

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/linkstats"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func TestCheckpointAndReplay(t *testing.T) {
	// Exercise the SQLite transactions without requiring a root-owned Node directory.
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), meterDatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	store := &Store{db: db, now: time.Now, installationID: "node"}
	if err := store.initialize(false); err != nil {
		t.Fatal(err)
	}
	links := make(map[uint32]linkstats.Snapshot)
	collector, err := OpenCollector(store, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	collector.readLinks = func() (map[uint32]linkstats.Snapshot, error) { return links, nil }
	start := time.Now().UTC().Truncate(time.Second)
	plan := nodeproto.MeterQuotaPlan{
		CycleID: "cycle", BindingGeneration: 1, StartedAt: start, EndsAt: start.Add(time.Hour),
		Target: nodeproto.ServerTarget{ServerID: "server", IncarnationID: "incarnation",
			PVE: &domain.PVEBindingRef{GuestType: domain.PVEGuestTypeQEMU, VMID: 100}},
		Policy:        domain.TrafficPolicy{Direction: domain.TrafficDirectionBoth, Enforcement: domain.TrafficEnforcementNone},
		IncludedBytes: 1000,
		NICs: []nodeproto.MeterQuotaNIC{
			{NICID: "private", MAC: "02:00:00:00:00:01"},
			{NICID: "public", MAC: "02:00:00:00:00:02", DeviceIndex: 1, CountsTowardAllowance: true},
		},
	}
	var mapping []nodeproto.MeterLink
	for i, nic := range plan.NICs {
		index := uint32(i + 1)
		name := fmt.Sprintf("tap100i%d", nic.DeviceIndex)
		mapping = append(mapping, nodeproto.MeterLink{
			NICID: nic.NICID, DeviceIndex: nic.DeviceIndex, NetworkNS: "root", InterfaceIndex: index,
			NICMAC: nic.MAC, InterfaceMAC: nic.MAC, DiagnosticName: name, CounterMap: "host_rx_server_egress",
			CalibrationID: domain.MeterCalibrationPVEQEMUTapBridge, ObservedAt: start, MonotonicNanos: 1,
		})
		links[index] = linkstats.Snapshot{Name: name, LinkMAC: nic.MAC, TXBytes: uint64(index) * 100,
			RXBytes: 50, ObservedAt: start.Add(5 * time.Minute), MonotonicNanos: 1 + uint64(5*time.Minute)}
	}
	states, err := collector.EnsureSources(plan.Target, 1, mapping, &plan)
	if err != nil {
		t.Fatal(err)
	}
	// A failed write must leave the same sample eligible for a retry.
	if _, err := db.Exec("PRAGMA query_only = ON"); err != nil {
		t.Fatal(err)
	}
	collector.Checkpoint()
	if collector.Status().Problem != "meter_store_unavailable" || store.Status().LatestSequence != 2 ||
		collector.ListQuotas()[0].CountedBytes != 0 {
		t.Fatal("failed checkpoint advanced the ledger or quota")
	}
	if _, err := db.Exec("PRAGMA query_only = OFF"); err != nil {
		t.Fatal(err)
	}
	collector.Checkpoint()
	if _, err := collector.EnsureSources(plan.Target, 1, mapping, &plan); err != nil {
		t.Fatal(err)
	}
	if quota := collector.ListQuotas()[0]; quota.CountedBytes != 250 || quota.ActiveSources != 1 {
		t.Fatalf("only the public NIC should be charged once, got %+v", quota)
	}
	terminal := links[1]
	terminal.ObservedAt = terminal.ObservedAt.Add(time.Second)
	terminal.MonotonicNanos += uint64(time.Second)
	links[1] = terminal
	if _, err := collector.Stop(states[0].SourceID, domain.CounterBoundaryServerStop); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Acknowledge(5); err != nil {
		t.Fatal(err)
	}
	if _, err := collector.AcknowledgeEnded([]domain.MeterSourceID{states[0].SourceID}); err != nil {
		t.Fatal(err)
	}
	raw, meta, err := store.Pull(2, 5000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var batch nodeproto.MeterLedgerBatch
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	if meta.Validate() != nil || meta.LocalAcknowledged != 5 || meta.FirstSequence != 3 || meta.LastSequence != 5 ||
		meta.RecordCount != 3 || meta.SourceCount != 2 || len(batch.Records) != 3 || len(batch.Sources) != 2 {
		t.Fatalf("wrong replay range or counts, got %+v", meta)
	}
	if batch.Sources[0].SourceID != states[0].SourceID || batch.Sources[0].EndedAt == nil ||
		batch.Sources[1].SourceID != states[1].SourceID || batch.Records[1].IngressBytes != 200 {
		t.Fatalf("replay lost archived or active evidence, got %+v %+v", meta, batch)
	}
	limit := uint64(len(raw) - 1)
	raw, meta, err = store.Pull(2, 5000, limit)
	if err != nil || uint64(len(raw)) > limit || meta.FirstSequence != 3 || meta.LastSequence >= 5 ||
		meta.RecordCount == 0 || meta.SourceCount != meta.RecordCount {
		t.Fatalf("invalid byte-limited replay prefix, got %+v %v", meta, err)
	}
	raw, meta, err = store.Pull(5, 5000, 1024)
	var empty nodeproto.MeterLedgerBatch
	if err != nil || meta.LocalAcknowledged != 5 || meta.LatestSequence != 5 || json.Unmarshal(raw, &empty) != nil ||
		empty.Sources == nil || len(empty.Sources) != 0 || empty.Records == nil || len(empty.Records) != 0 {
		t.Fatalf("caught-up pull returned %s %+v %v", raw, meta, err)
	}
}
