package store

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"net/netip"
	"slices"
)

type ipAllocationOrder uint8

const (
	ipSequential ipAllocationOrder = iota
	ipRandom
)

// selectIPAddress chooses from ordered, disjoint allocation ranges without
// enumerating their addresses. Random selection is uniform across addresses,
// including IPv6 ranges whose size exceeds uint64.
func selectIPAddress(free []addressInterval, order ipAllocationOrder) (netip.Addr, error) {
	if len(free) == 0 {
		return netip.Addr{}, fmt.Errorf("%w: IP allocation ranges are exhausted", ErrConflict)
	}
	if order == ipSequential {
		return free[0].first, nil
	}
	var total big.Int
	for _, interval := range free {
		total.Add(&total, addressIntervalSize(interval))
	}
	offset, err := rand.Int(rand.Reader, &total)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("choose free IP address: %w", err)
	}
	index := 0
	for ; index < len(free)-1; index++ {
		size := addressIntervalSize(free[index])
		if offset.Cmp(size) < 0 {
			break
		}
		offset.Sub(offset, size)
	}
	raw := free[index].first.As16()
	var address big.Int
	address.SetBytes(raw[:])
	address.Add(&address, offset)
	address.FillBytes(raw[:])
	return netip.AddrFrom16(raw).Unmap(), nil
}

func (tx *PlatformTx) freePoolAddresses(ctx context.Context, prefixID string, excluded []netip.Addr) ([]addressInterval, error) {
	ranges, err := readAddressIntervals(ctx, tx.rw, `SELECT first_address, last_address FROM network_ip_ranges
		WHERE prefix_id = ? ORDER BY first_address`, prefixID)
	if err != nil {
		return nil, err
	}
	blocked, err := readAddressIntervals(ctx, tx.rw, `SELECT first_address, last_address FROM network_ip_reservations
		WHERE prefix_id = ? AND released_at IS NULL
		UNION ALL SELECT assignment.address, assignment.address FROM ip_assignments assignment WHERE assignment.prefix_id = ?
		  AND assignment.lifecycle <> 'released'
		UNION ALL SELECT address, address FROM pending_ptr_addresses WHERE prefix_id = ?`, prefixID, prefixID, prefixID)
	if err != nil {
		return nil, err
	}
	for _, address := range excluded {
		blocked = append(blocked, addressInterval{first: address, last: address})
	}
	return availableAddressRanges(ranges, blocked), nil
}

func readAddressIntervals(ctx context.Context, reader sqlRowsQueryer, query string, args ...any) ([]addressInterval, error) {
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var intervals []addressInterval
	for rows.Next() {
		var firstRaw, lastRaw []byte
		if err := rows.Scan(&firstRaw, &lastRaw); err != nil {
			return nil, err
		}
		first, firstOK := parseDBAddress(firstRaw)
		last, lastOK := parseDBAddress(lastRaw)
		if !firstOK || !lastOK || first.BitLen() != last.BitLen() || first.Compare(last) > 0 {
			return nil, fmt.Errorf("stored IP interval is invalid")
		}
		intervals = append(intervals, addressInterval{first: first.Unmap(), last: last.Unmap()})
	}
	return intervals, rows.Err()
}

func hasFreeAddresses(free []addressInterval, count int) bool {
	remaining := big.NewInt(int64(count))
	for _, interval := range free {
		if remaining.Sub(remaining, addressIntervalSize(interval)).Sign() <= 0 {
			return true
		}
	}
	return false
}

func addressIntervalSize(interval addressInterval) *big.Int {
	first, last := interval.first.As16(), interval.last.As16()
	var lower big.Int
	size := new(big.Int).SetBytes(last[:])
	size.Sub(size, lower.SetBytes(first[:]))
	return size.Add(size, big.NewInt(1))
}

func availableAddressRanges(ranges, blocked []addressInterval) []addressInterval {
	slices.SortFunc(blocked, func(left, right addressInterval) int {
		return left.first.Compare(right.first)
	})
	var free []addressInterval
	index := 0
	for _, allocation := range ranges {
		first := allocation.first
		for index < len(blocked) {
			interval := blocked[index]
			if interval.last.Compare(first) < 0 {
				index++
				continue
			}
			if interval.first.Compare(allocation.last) > 0 {
				break
			}
			if first.Compare(interval.first) < 0 {
				free = append(free, addressInterval{first: first, last: interval.first.Prev()})
			}
			if interval.last.Compare(allocation.last) >= 0 {
				first = netip.Addr{}
				break
			}
			first = interval.last.Next()
			index++
		}
		if first.IsValid() {
			free = append(free, addressInterval{first: first, last: allocation.last})
		}
	}
	return free
}
