package provider

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
)

const maximumZFSARCStatsSize = 1 << 20

// DetectZFSARC returns the live ARC footprint when the kernel publishes valid
// ZFS statistics. Absence or an unreadable optional probe does not block the
// Provider inventory snapshot.
func DetectZFSARC() *domain.ZFSARC {
	raw, err := os.ReadFile("/proc/spl/kstat/zfs/arcstats")
	if err != nil || len(raw) == 0 || len(raw) > maximumZFSARCStatsSize {
		return nil
	}
	return parseZFSARC(raw)
}

func parseZFSARC(raw []byte) *domain.ZFSARC {
	var size, maximum domain.Bytes
	var sizeFound, maximumFound bool
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 {
			continue
		}
		value, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "size":
			size = domain.Bytes(value)
			sizeFound = true
		case "c_max":
			maximum = domain.Bytes(value)
			maximumFound = true
		}
	}
	if scanner.Err() != nil || !sizeFound || !maximumFound || maximum == 0 {
		return nil
	}
	return &domain.ZFSARC{SizeBytes: size, MaxBytes: maximum}
}
