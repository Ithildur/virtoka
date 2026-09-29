// Package linkstats reads Linux interface counters at the fixed host-side
// accounting point used by the Node Meter.
package linkstats

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

// Snapshot is one rtnetlink IFLA_STATS64 observation in the root network
// namespace. RX/TX retain Linux host-interface direction; Provider mappers
// define how that direction maps to a Server.
type Snapshot struct {
	Name           string
	Index          uint32
	LinkMAC        string
	Kind           string
	MasterIndex    uint32
	MasterKind     string
	HardwareType   uint16
	Flags          uint32
	RXBytes        uint64
	TXBytes        uint64
	ObservedAt     time.Time
	MonotonicNanos uint64
}

// Probe verifies that the running kernel exposes 64-bit link counters.
func Probe() error {
	links, err := ReadAll()
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return fmt.Errorf("no network interface exposes link counters")
	}
	return nil
}

// ReadAll returns one coherent RTM_GETLINK dump keyed by ifindex. A collector
// tick calls this once regardless of the number of Server NICs.
func ReadAll() (map[uint32]Snapshot, error) {
	raw, err := syscall.NetlinkRIB(syscall.RTM_GETLINK, syscall.AF_UNSPEC)
	if err != nil {
		return nil, fmt.Errorf("read rtnetlink links: %w", err)
	}
	messages, err := syscall.ParseNetlinkMessage(raw)
	if err != nil {
		return nil, fmt.Errorf("parse rtnetlink links: %w", err)
	}
	snapshots := make(map[uint32]Snapshot, len(messages))
	for messageIndex := range messages {
		message := &messages[messageIndex]
		if message.Header.Type != syscall.RTM_NEWLINK || len(message.Data) < syscall.SizeofIfInfomsg {
			continue
		}
		link, err := parseLink(message.Data)
		if err != nil {
			return nil, err
		}
		snapshots[link.Index] = link
	}
	observedAt, monotonic, err := timestamp()
	if err != nil {
		return nil, err
	}
	for index, snapshot := range snapshots {
		if snapshot.MasterIndex != 0 {
			snapshot.MasterKind = snapshots[snapshot.MasterIndex].Kind
			if snapshot.MasterKind == "" {
				return nil, fmt.Errorf("interface master topology is unavailable")
			}
		}
		snapshot.ObservedAt = observedAt
		snapshot.MonotonicNanos = monotonic
		snapshots[index] = snapshot
	}
	return snapshots, nil
}

// Read obtains current counters and verifies the master without dumping unrelated links.
func Read(name string) (Snapshot, error) {
	if name == "" || len(name) >= unix.IFNAMSIZ || strings.IndexByte(name, 0) >= 0 {
		return Snapshot{}, fmt.Errorf("invalid interface name")
	}
	conn, err := netlink.Dial(unix.NETLINK_ROUTE, nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer conn.Close()
	get := func(index uint32, attrs []byte) (Snapshot, error) {
		header := make([]byte, unix.SizeofIfInfomsg)
		binary.NativeEndian.PutUint32(header[4:], index)
		messages, err := conn.Execute(netlink.Message{
			Header: netlink.Header{Type: unix.RTM_GETLINK, Flags: netlink.Request},
			Data:   append(header, attrs...),
		})
		if err != nil {
			return Snapshot{}, err
		}
		if len(messages) != 1 || messages[0].Header.Type != unix.RTM_NEWLINK || len(messages[0].Data) < unix.SizeofIfInfomsg {
			return Snapshot{}, fmt.Errorf("invalid RTM_GETLINK response")
		}
		return parseLink(messages[0].Data)
	}
	request := netlink.NewAttributeEncoder()
	request.String(unix.IFLA_IFNAME, name)
	attrs, err := request.Encode()
	if err != nil {
		return Snapshot{}, err
	}
	link, err := get(0, attrs)
	if err != nil {
		return Snapshot{}, err
	}
	link.ObservedAt, link.MonotonicNanos, err = timestamp()
	if err != nil || link.MasterIndex == 0 {
		return link, err
	}
	master, err := get(link.MasterIndex, nil)
	if err != nil {
		return Snapshot{}, err
	}
	link.MasterKind = master.Kind
	return link, nil
}

func timestamp() (time.Time, uint64, error) {
	var clock unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &clock); err != nil {
		return time.Time{}, 0, fmt.Errorf("read monotonic clock: %w", err)
	}
	if clock.Sec < 0 || clock.Nsec < 0 {
		return time.Time{}, 0, fmt.Errorf("monotonic clock is invalid")
	}
	observedAt := time.Now().UTC()
	monotonic := uint64(clock.Sec)*1_000_000_000 + uint64(clock.Nsec)
	return observedAt, monotonic, nil
}

func parseLink(data []byte) (Snapshot, error) {
	attrs, err := netlink.NewAttributeDecoder(data[unix.SizeofIfInfomsg:])
	if err != nil {
		return Snapshot{}, err
	}
	selected := Snapshot{
		HardwareType: binary.NativeEndian.Uint16(data[2:4]),
		Index:        binary.NativeEndian.Uint32(data[4:8]),
		Flags:        binary.NativeEndian.Uint32(data[8:12]),
	}
	var stats bool
	for attrs.Next() {
		switch attrs.Type() {
		case unix.IFLA_IFNAME:
			selected.Name = attrs.String()
		case unix.IFLA_ADDRESS:
			if mac := attrs.Bytes(); len(mac) == 6 {
				selected.LinkMAC = net.HardwareAddr(mac).String()
			}
		case unix.IFLA_MASTER:
			selected.MasterIndex = attrs.Uint32()
		case unix.IFLA_LINKINFO:
			attrs.Nested(func(info *netlink.AttributeDecoder) error {
				for info.Next() {
					if info.Type() == unix.IFLA_INFO_KIND {
						selected.Kind = info.String()
					}
				}
				return info.Err()
			})
		case unix.IFLA_STATS64:
			counters := attrs.Bytes()
			if len(counters) < 32 {
				return Snapshot{}, fmt.Errorf("interface stats64 payload is truncated")
			}
			// rtnl_link_stats64 starts with rx_packets, tx_packets, rx_bytes, tx_bytes.
			selected.RXBytes = binary.NativeEndian.Uint64(counters[16:24])
			selected.TXBytes = binary.NativeEndian.Uint64(counters[24:32])
			stats = true
		}
	}
	if err := attrs.Err(); err != nil {
		return Snapshot{}, fmt.Errorf("parse interface attributes: %w", err)
	}
	if !stats {
		return Snapshot{}, fmt.Errorf("interface does not expose 64-bit counters")
	}
	if selected.Name == "" {
		return Snapshot{}, fmt.Errorf("interface name is absent from rtnetlink response")
	}
	return selected, nil
}

// ReadByName indexes one kernel snapshot by the interface names reported by a provider.
func ReadByName() (map[string]Snapshot, error) {
	links, err := ReadAll()
	if err != nil {
		return nil, err
	}
	names := make(map[string]Snapshot, len(links))
	for _, link := range links {
		names[link.Name] = link
	}
	return names, nil
}

// ValidateMeterPoint admits only topology classes whose host-interface byte
// direction has a real traffic calibration test. It deliberately rejects OVS,
// macvtap, unbridged links, and unknown kernel link kinds.
func ValidateMeterPoint(snapshot Snapshot, calibrationID string) error {
	if snapshot.Index == 0 || snapshot.Name == "" || snapshot.HardwareType != unix.ARPHRD_ETHER ||
		snapshot.MasterIndex == 0 || snapshot.MasterKind != "bridge" {
		return fmt.Errorf("Meter interface topology is not calibrated")
	}
	switch calibrationID {
	case "pve_qemu_tap_bridge_v1", "native_qemu_tap_bridge_v1":
		if snapshot.Kind != "tun" || snapshot.Flags&unix.IFF_POINTOPOINT != 0 {
			return fmt.Errorf("Meter interface is not a calibrated TAP")
		}
	case "pve_lxc_veth_bridge_v1":
		if snapshot.Kind != "veth" {
			return fmt.Errorf("Meter interface is not a calibrated veth")
		}
	default:
		return fmt.Errorf("Meter calibration is unknown")
	}
	return nil
}
