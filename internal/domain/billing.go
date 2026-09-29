package domain

import (
	"fmt"
	"math/bits"
	"time"
)

// AddCalendarMonths derives every boundary from the original UTC anchor day,
// clamping only the target month so a February boundary never drifts March onward.
func AddCalendarMonths(anchor time.Time, months int64) time.Time {
	anchor = anchor.UTC()
	monthIndex := int64(anchor.Year())*12 + int64(anchor.Month()-1) + months
	year := int(monthIndex / 12)
	monthRemainder := monthIndex % 12
	if monthRemainder < 0 {
		year--
		monthRemainder += 12
	}
	month := time.Month(monthRemainder + 1)
	day := anchor.Day()
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month, day, anchor.Hour(), anchor.Minute(), anchor.Second(), anchor.Nanosecond(), time.UTC)
}

// UsagePeriodContaining returns the cadence interval containing at.
func UsagePeriodContaining(anchor time.Time, cycleMonths uint16, at time.Time) (time.Time, time.Time, error) {
	if anchor.IsZero() || cycleMonths == 0 || at.Before(anchor) {
		return time.Time{}, time.Time{}, fmt.Errorf("usage anchor, cadence, or target time is invalid")
	}
	anchor = anchor.UTC()
	at = at.UTC()
	monthDistance := int64(at.Year()-anchor.Year())*12 + int64(at.Month()-anchor.Month())
	period := monthDistance / int64(cycleMonths)
	start := AddCalendarMonths(anchor, period*int64(cycleMonths))
	if at.Before(start) {
		period--
		start = AddCalendarMonths(anchor, period*int64(cycleMonths))
	}
	end := AddCalendarMonths(anchor, (period+1)*int64(cycleMonths))
	return start, end, nil
}

// CalculateTrafficUsage applies the Host direction to a Plan-owned allowance.
func CalculateTrafficUsage(ingress, egress, included Bytes, direction TrafficDirection) (counted Bytes, overage Bytes, err error) {
	counted, err = CountedTraffic(ingress, egress, direction)
	if err != nil {
		return 0, 0, err
	}
	if included != 0 && counted > included {
		overage = counted - included
	}
	return counted, overage, nil
}

// CountedTraffic is the sole direction switch used by usage aggregation and quota enforcement.
func CountedTraffic(ingress Bytes, egress Bytes, direction TrafficDirection) (Bytes, error) {
	switch direction {
	case TrafficDirectionIngress:
		return ingress, nil
	case TrafficDirectionEgress:
		return egress, nil
	case TrafficDirectionBoth:
		sum, carry := bits.Add64(uint64(ingress), uint64(egress), 0)
		if carry != 0 {
			return 0, fmt.Errorf("counted traffic byte sum overflows uint64")
		}
		return Bytes(sum), nil
	default:
		return 0, fmt.Errorf("traffic direction is invalid")
	}
}
