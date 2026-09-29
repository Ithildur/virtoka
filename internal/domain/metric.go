package domain

import (
	"fmt"
	"time"
)

// MetricScope identifies the platform resource represented by a disposable
// observability series.
type MetricScope string

const (
	MetricScopeHost   MetricScope = "host"
	MetricScopeServer MetricScope = "server"
)

// MetricResolution selects the persisted observation layer. Raw samples are
// intentionally short-lived; hour and day values are deterministic rollups.
type MetricResolution string

const (
	MetricResolutionRaw  MetricResolution = "raw"
	MetricResolutionHour MetricResolution = "hour"
	MetricResolutionDay  MetricResolution = "day"
)

// MetricValues are normalized observability values. Network rates are bits
// per second and are unrelated to the cumulative byte counters used to bill.
type MetricValues struct {
	CPUBasisPoints               uint16 `json:"cpu_basis_points"`
	MemoryUsedBytes              Bytes  `json:"memory_used_bytes"`
	DiskUsedBytes                Bytes  `json:"disk_used_bytes"`
	DiskReadBytesPerSecond       uint64 `json:"disk_read_bytes_per_second"`
	DiskWriteBytesPerSecond      uint64 `json:"disk_write_bytes_per_second"`
	DiskReadOperationsPerSecond  uint64 `json:"disk_read_operations_per_second"`
	DiskWriteOperationsPerSecond uint64 `json:"disk_write_operations_per_second"`
	RXBitsPerSecond              uint64 `json:"rx_bits_per_second"`
	TXBitsPerSecond              uint64 `json:"tx_bits_per_second"`
}

// Validate rejects impossible normalized values at every protocol boundary.
func (values MetricValues) Validate() error {
	if values.CPUBasisPoints > 10_000 {
		return fmt.Errorf("CPU utilization must not exceed 10000 basis points")
	}
	return nil
}

// MetricPoint is one raw observation or one aggregate bucket. Average is the
// graph value; Maximum preserves short spikes after downsampling.
type MetricPoint struct {
	ObservedAt time.Time    `json:"observed_at"`
	Samples    uint64       `json:"samples"`
	Average    MetricValues `json:"average"`
	Maximum    MetricValues `json:"maximum"`
}

// MetricSeries is one explicitly bounded platform query result.
type MetricSeries struct {
	Scope      MetricScope      `json:"scope"`
	ResourceID string           `json:"resource_id"`
	Resolution MetricResolution `json:"resolution"`
	From       time.Time        `json:"from"`
	To         time.Time        `json:"to"`
	Points     []MetricPoint    `json:"points"`
}
