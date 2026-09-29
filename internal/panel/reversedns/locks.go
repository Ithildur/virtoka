package reversedns

import (
	"context"
	"sync"
)

// AssignmentLocks orders PTR writes and revocations within the active Panel.
// The composition root shares one instance between API execution and cleanup.
// The zero value is ready for use; idle assignments retain no entries.
type AssignmentLocks struct {
	mu      sync.Mutex
	entries map[string]*assignmentLock
}

type assignmentLock struct {
	gate  chan struct{}
	users int
}

// Acquire waits for this assignment's prior work. The returned release must be
// called once after external effects and their database completion have ended.
func (locks *AssignmentLocks) Acquire(ctx context.Context, assignmentID string) (func(), error) {
	locks.mu.Lock()
	if locks.entries == nil {
		locks.entries = make(map[string]*assignmentLock)
	}
	entry := locks.entries[assignmentID]
	if entry == nil {
		entry = &assignmentLock{gate: make(chan struct{}, 1)}
		locks.entries[assignmentID] = entry
	}
	entry.users++
	locks.mu.Unlock()

	select {
	case entry.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-entry.gate
			locks.release(assignmentID, entry)
			return nil, err
		}
		return func() {
			<-entry.gate
			locks.release(assignmentID, entry)
		}, nil
	case <-ctx.Done():
		locks.release(assignmentID, entry)
		return nil, ctx.Err()
	}
}

func (locks *AssignmentLocks) release(assignmentID string, entry *assignmentLock) {
	locks.mu.Lock()
	defer locks.mu.Unlock()
	entry.users--
	if entry.users == 0 {
		delete(locks.entries, assignmentID)
	}
}
