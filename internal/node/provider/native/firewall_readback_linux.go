package native

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/mdlayher/netlink"
	"golang.org/x/sys/unix"
)

func decodeFirewallVerdict(data []byte) (expr.Verdict, error) {
	decoder, err := netlink.NewAttributeDecoder(data)
	if err != nil {
		return expr.Verdict{}, err
	}
	decoder.ByteOrder = binary.BigEndian
	var verdict expr.Verdict
	for decoder.Next() {
		switch decoder.Type() {
		case unix.NFTA_VERDICT_CODE:
			verdict.Kind = expr.VerdictKind(decoder.Int32())
		case unix.NFTA_VERDICT_CHAIN:
			verdict.Chain = decoder.String()
		}
	}
	return verdict, decoder.Err()
}

func firewallDispatchMatches(actual nftables.SetElement, expected *expr.Verdict) bool {
	verdict, err := decodeFirewallVerdict(actual.Val)
	return err == nil && expected != nil && verdict == *expected
}

// firewallBinding uses the keyed netlink request because GetSetElements always
// dumps the entire map. The kernel returns ENOENT for an unbound target.
func firewallBinding(set *nftables.Set, key []byte) (*expr.Verdict, error) {
	attrs := netlink.NewAttributeEncoder()
	attrs.String(unix.NFTA_SET_ELEM_LIST_TABLE, set.Table.Name)
	attrs.String(unix.NFTA_SET_ELEM_LIST_SET, set.Name)
	attrs.Nested(unix.NFTA_SET_ELEM_LIST_ELEMENTS, func(list *netlink.AttributeEncoder) error {
		list.Nested(unix.NFTA_LIST_ELEM, func(element *netlink.AttributeEncoder) error {
			element.Nested(unix.NFTA_SET_ELEM_KEY, func(encoded *netlink.AttributeEncoder) error {
				encoded.Bytes(unix.NFTA_DATA_VALUE, key)
				return nil
			})
			return nil
		})
		return nil
	})
	data, err := attrs.Encode()
	if err != nil {
		return nil, err
	}
	connection, err := netlink.Dial(unix.NETLINK_NETFILTER, nil)
	if err != nil {
		return nil, err
	}
	defer connection.Close()
	reply, err := connection.Execute(netlink.Message{
		Header: netlink.Header{Type: unix.NFNL_SUBSYS_NFTABLES<<8 | unix.NFT_MSG_GETSETELEM, Flags: netlink.Request},
		Data:   append([]byte{byte(set.Table.Family), 0, 0, 0}, data...),
	})
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(reply) != 1 || len(reply[0].Data) < 4 ||
		reply[0].Header.Type != unix.NFNL_SUBSYS_NFTABLES<<8|unix.NFT_MSG_NEWSETELEM {
		return nil, fmt.Errorf("invalid nftables dispatch reply")
	}
	decoder, err := netlink.NewAttributeDecoder(reply[0].Data[4:])
	if err != nil {
		return nil, err
	}
	var verdict *expr.Verdict
	for decoder.Next() {
		if decoder.Type() != unix.NFTA_SET_ELEM_LIST_ELEMENTS {
			continue
		}
		decoder.Nested(func(list *netlink.AttributeDecoder) error {
			for list.Next() {
				list.Nested(func(element *netlink.AttributeDecoder) error {
					for element.Next() {
						if element.Type() != unix.NFTA_SET_ELEM_DATA {
							continue
						}
						element.Nested(func(data *netlink.AttributeDecoder) error {
							for data.Next() {
								if data.Type() == unix.NFTA_DATA_VERDICT {
									value, err := decodeFirewallVerdict(data.Bytes())
									verdict = &value
									return err
								}
							}
							return data.Err()
						})
					}
					return element.Err()
				})
			}
			return list.Err()
		})
	}
	if err := decoder.Err(); err != nil {
		return nil, err
	}
	if verdict == nil {
		return nil, fmt.Errorf("missing nftables dispatch verdict")
	}
	return verdict, nil
}

func nftChainRules(rules []nftRulePlan, chain string) []nftRulePlan {
	var selected []nftRulePlan
	for _, rule := range rules {
		if rule.chain.Name == chain {
			selected = append(selected, rule)
		}
	}
	return selected
}

// readFirewallScope checks only the requested NIC and its two shared dispatches.
func readFirewallScope(connection *nftables.Conn, plan nftPolicyPlan,
	policy domain.EffectiveNICPolicy) ([]*nftables.Rule, bool, error) {
	var installed []*nftables.Rule
	checked := make(map[string]bool)
	for _, rule := range plan.rules {
		chain := rule.chain
		if checked[chain.Name] {
			continue
		}
		checked[chain.Name] = true
		actual, err := connection.GetRules(plan.table, chain)
		if err != nil || !sameNFTRules(actual, nftChainRules(plan.rules, chain.Name)) {
			return nil, false, err
		}
		installed = append(installed, actual...)
	}
	for _, expected := range plan.sets {
		actual, err := connection.GetSetByName(plan.table, expected.set.Name)
		if err != nil {
			return nil, false, err
		}
		if !expected.set.IsMap {
			elements, err := connection.GetSetElements(actual)
			if err != nil || !equalNFTElements(elements, expected.elements) {
				return nil, false, err
			}
			continue
		}
		binding, err := firewallBinding(actual, nftIFName(policy.Target))
		if err != nil {
			return nil, false, err
		}
		if len(expected.elements) == 0 {
			chain := &nftables.Chain{Table: plan.table, Name: strings.TrimSuffix(expected.set.Name, "_dispatch") +
				"_" + domain.NativeNICTarget(policy.NICID)}
			rules, err := connection.GetRules(plan.table, chain)
			if binding != nil || err != nil || len(rules) != 0 {
				return nil, false, err
			}
		} else if binding == nil || *binding != *expected.elements[0].VerdictData {
			return nil, false, nil
		}
	}
	return installed, true, nil
}
