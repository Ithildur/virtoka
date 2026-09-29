package store

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound           = errors.New("not found")
	ErrConflict           = errors.New("conflict")
	ErrInvalid            = errors.New("invalid")
	ErrCapacity           = errors.New("capacity exceeded")
	ErrMaintenance        = errors.New("maintenance mode")
	ErrOperationUncertain = errors.New("operation uncertain")
	ErrSecretExpired      = errors.New("secret expired")
)

// ErrHostAlreadyManaged means another current Host owns the machine or PVE node.
var ErrHostAlreadyManaged = fmt.Errorf("%w: target machine is already managed", ErrConflict)
