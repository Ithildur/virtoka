package domain

import (
	"fmt"
	"strconv"

	"github.com/invopop/jsonschema"
)

// Bytes is an unsigned byte quantity encoded as a decimal JSON string.
// String encoding preserves the full uint64 range in browser and API clients.
type Bytes uint64

// BytesPerGB is the number of bytes in one decimal gigabyte.
const BytesPerGB Bytes = 1_000_000_000

// JSONSchema describes the canonical unsigned decimal string used on the wire.
func (Bytes) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Format: "uint64-decimal", Pattern: "^(0|[1-9][0-9]{0,19})$"}
}

// MarshalJSON emits a lossless decimal string.
func (value Bytes) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, strconv.FormatUint(uint64(value), 10)), nil
}

// UnmarshalJSON accepts only a canonical decimal string.
func (value *Bytes) UnmarshalJSON(data []byte) error {
	if len(data) < 3 || data[0] != '"' || data[len(data)-1] != '"' {
		return fmt.Errorf("decode bytes: value must be a decimal JSON string")
	}
	raw, err := strconv.Unquote(string(data))
	if err != nil {
		return fmt.Errorf("decode bytes: %w", err)
	}
	parsed, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("decode bytes: %w", err)
	}
	if len(raw) > 1 && raw[0] == '0' {
		return fmt.Errorf("decode bytes: value must use canonical decimal form")
	}
	*value = Bytes(parsed)
	return nil
}
