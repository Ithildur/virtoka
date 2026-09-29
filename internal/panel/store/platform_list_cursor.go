package store

import (
	"fmt"
	"time"
)

// MaxListCursorIDBytes covers resource IDs including Node-scheduled backups.
const MaxListCursorIDBytes = 128

// ListCursor is a keyset position for time-ordered public activity lists.
// ID is the deterministic tie-breaker when multiple facts share one timestamp.
type ListCursor struct {
	At time.Time
	ID string
}

func listCursorValues(cursor ListCursor) (*time.Time, string, error) {
	if cursor.At.IsZero() && cursor.ID == "" {
		return nil, "", nil
	}
	if cursor.At.IsZero() || cursor.ID == "" || len(cursor.ID) > MaxListCursorIDBytes {
		return nil, "", fmt.Errorf("%w: list cursor is invalid", ErrInvalid)
	}
	at := cursor.At.UTC()
	return &at, cursor.ID, nil
}
