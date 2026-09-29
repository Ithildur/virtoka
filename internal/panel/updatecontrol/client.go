package updatecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// PrepareResult is the non-secret handoff fact consumed by the installed root script.
type PrepareResult struct {
	UpdateID         string
	CandidateVersion string
	CandidateDigest  string
	CandidateSchema  uint64
	PreviousVersion  string
	PreviousSchema   uint64
	Phase            string
}

// RequestPrepare asks the running Panel to verify the release and enter the
// Panel maintenance handoff before the root executor switches files.
func RequestPrepare(ctx context.Context, socketPath, bundleRoot string,
	actor domain.PrincipalRef) (PrepareResult, error) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	connection, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return PrepareResult{}, fmt.Errorf("connect running Panel update control: %w", err)
	}
	defer connection.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = connection.SetDeadline(deadline)
	}
	unixConnection, ok := connection.(*net.UnixConn)
	if !ok {
		return PrepareResult{}, fmt.Errorf("update control connection is not Unix")
	}
	stopCancellation := interruptConnectionOnCancel(ctx, unixConnection)
	defer stopCancellation()
	if err := json.NewEncoder(connection).Encode(request{Action: "prepare", BundleRoot: bundleRoot, Actor: actor}); err != nil {
		return PrepareResult{}, errors.Join(err, ctx.Err())
	}
	// The server rejects trailing request values by decoding through EOF. Close
	// only the request direction so it can validate the complete frame before
	// writing the response on the other half of the socket.
	if err := unixConnection.CloseWrite(); err != nil {
		return PrepareResult{}, fmt.Errorf("finish update control request: %w", errors.Join(err, ctx.Err()))
	}
	decoder := json.NewDecoder(connection)
	decoder.DisallowUnknownFields()
	var wire response
	if err := decoder.Decode(&wire); err != nil {
		return PrepareResult{}, fmt.Errorf("read update control response: %w", errors.Join(err, ctx.Err()))
	}
	if !wire.OK || wire.UpdateID == "" || wire.CandidateVersion == "" || wire.CandidateDigest == "" ||
		wire.CandidateSchema == nil || wire.PreviousVersion == "" || wire.PreviousSchema == nil || wire.Phase == "" {
		if wire.Error == "" {
			wire.Error = "running Panel returned an incomplete update fact"
		}
		return PrepareResult{}, fmt.Errorf("%s", wire.Error)
	}
	return PrepareResult{UpdateID: wire.UpdateID, CandidateVersion: wire.CandidateVersion,
		CandidateDigest: wire.CandidateDigest, CandidateSchema: *wire.CandidateSchema,
		PreviousVersion: wire.PreviousVersion, PreviousSchema: *wire.PreviousSchema,
		Phase: wire.Phase}, nil
}
