package native

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

func readLinuxInterfaces() ([]nodeproto.NativeNetworkObservation, error) {
	handle, err := netlink.NewHandle(unix.NETLINK_ROUTE)
	if err != nil {
		return nil, fmt.Errorf("open interface inventory: %w", err)
	}
	defer handle.Close()
	links, err := handle.LinkList()
	if err != nil {
		return nil, fmt.Errorf("read interface inventory: %w", err)
	}
	addresses, err := handle.AddrList(nil, netlink.FAMILY_ALL)
	if err != nil {
		return nil, fmt.Errorf("read interface addresses: %w", err)
	}
	return linuxInterfaceObservations(links, addresses), nil
}

func linuxInterfaceObservations(links []netlink.Link, addresses []netlink.Addr) []nodeproto.NativeNetworkObservation {
	names := make(map[int]string, len(links))
	members := make(map[int][]string)
	for _, link := range links {
		attrs := link.Attrs()
		names[attrs.Index] = attrs.Name
		if attrs.MasterIndex != 0 {
			members[attrs.MasterIndex] = append(members[attrs.MasterIndex], attrs.Name)
		}
	}
	byInterface := make(map[int][]string)
	for _, address := range addresses {
		byInterface[address.LinkIndex] = append(byInterface[address.LinkIndex], address.IPNet.String())
	}
	interfaces := make([]nodeproto.NativeNetworkObservation, 0, len(links))
	for _, link := range links {
		attrs := link.Attrs()
		observed := nodeproto.NativeNetworkObservation{
			Name: attrs.Name, Kind: link.Type(),
			Active:  attrs.Flags&net.FlagUp != 0 && (attrs.OperState == netlink.OperUp || attrs.OperState == netlink.OperUnknown),
			Members: members[attrs.Index], Addresses: byInterface[attrs.Index],
		}
		if attrs.Flags&net.FlagLoopback != 0 {
			observed.Kind = "loopback"
		} else if observed.Kind == "device" {
			observed.Kind = "eth"
		}
		switch link := link.(type) {
		case *netlink.Bridge:
			observed.VLANAware = link.VlanFiltering != nil && *link.VlanFiltering
		case *netlink.Vlan:
			if parent, found := names[attrs.ParentIndex]; found {
				observed.Members = []string{parent}
			}
		}
		slices.Sort(observed.Members)
		slices.Sort(observed.Addresses)
		interfaces = append(interfaces, observed)
	}
	slices.SortFunc(interfaces, func(a, b nodeproto.NativeNetworkObservation) int { return strings.Compare(a.Name, b.Name) })
	return interfaces
}
