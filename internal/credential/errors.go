package credential

import "errors"

// ErrInvalidCiphertext covers malformed, unauthenticated, or unavailable-key envelopes.
var ErrInvalidCiphertext = errors.New("invalid credential ciphertext")
