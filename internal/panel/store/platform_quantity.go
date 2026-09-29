package store

import (
	"database/sql/driver"
	"fmt"
	"math"
	"strconv"

	"github.com/Ithildur/virtoka/internal/domain"
)

type databaseBytes struct {
	value domain.Bytes
	valid bool
}

func dbBytes(value domain.Bytes) driver.Valuer {
	return databaseBytes{value: value, valid: true}
}

// Scan keeps PostgreSQL's signed BIGINT representation at the Store boundary.
// Domain byte quantities remain unsigned, but the schema and this scanner reject
// values outside the common non-negative int64 range.
func (value *databaseBytes) Scan(raw any) error {
	if value == nil {
		return fmt.Errorf("byte quantity destination is nil")
	}
	if raw == nil {
		*value = databaseBytes{}
		return nil
	}
	var parsed int64
	var err error
	switch raw := raw.(type) {
	case int64:
		parsed = raw
	case string:
		parsed, err = strconv.ParseInt(raw, 10, 64)
	case []byte:
		parsed, err = strconv.ParseInt(string(raw), 10, 64)
	default:
		return fmt.Errorf("stored byte quantity has PostgreSQL type %T", raw)
	}
	if err != nil || parsed < 0 {
		return fmt.Errorf("stored byte quantity is outside PostgreSQL BIGINT range")
	}
	*value = databaseBytes{value: domain.Bytes(parsed), valid: true}
	return nil
}

func (value databaseBytes) Value() (driver.Value, error) {
	if !value.valid {
		return nil, nil
	}
	if uint64(value.value) > math.MaxInt64 {
		return nil, fmt.Errorf("byte quantity is outside PostgreSQL BIGINT range")
	}
	return int64(value.value), nil
}

func readDBBytes(raw databaseBytes) (domain.Bytes, error) {
	if !raw.valid {
		return 0, fmt.Errorf("stored byte quantity is null")
	}
	return raw.value, nil
}
