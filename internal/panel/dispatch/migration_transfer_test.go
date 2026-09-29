package dispatch

import (
	"context"
	"testing"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// The last chunk commits while the Panel is waiting for the destination.
type finishingTransfer struct {
	NodeCaller
	source nodeproto.DataTransferStatus
}

func (nodes *finishingTransfer) Call(_ context.Context, host domain.HostID, _ nodeproto.Protocol,
	_ nodeproto.Method, _ domain.OperationID, _, response any) error {
	status := response.(*nodeproto.DataTransferStatus)
	if host == 2 {
		nodes.source.CommittedOffset = 1 << 20
		*status = nodeproto.DataTransferStatus{State: domain.DataTransferStateSucceeded, CommittedOffset: 1 << 20}
	} else {
		*status = nodes.source
	}
	return nil
}

func TestMigrationFinishesDuringPoll(t *testing.T) {
	nodes := &finishingTransfer{source: nodeproto.DataTransferStatus{State: domain.DataTransferStateTransferring}}
	dispatcher := Dispatcher{node: nodes}
	source, destination, err := dispatcher.migrationTransferStatus(t.Context(),
		migrationRoute{source: 1, destination: 2}, nodeproto.DataTransferRef{TransferID: "disk", OperationID: "move"})
	if err != nil {
		t.Fatal(err)
	}
	if destination.State != domain.DataTransferStateSucceeded || source.CommittedOffset != destination.CommittedOffset {
		t.Fatalf("completed disk appears incomplete: source %+v, destination %+v", source, destination)
	}
}
