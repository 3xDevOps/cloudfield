package helper

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// Each slot's network namespace reaches the VM's over a link of its own,
// numbered from 198.18.0.0/16, the range kept for tests between networks,
// which no network a session reaches should use. The VM forwards a slot's
// packets out under the address its start names, or under the VM's own
// where it names none, and forwards none from one slot to another.
var slotNetwork = netip.MustParsePrefix("198.18.0.0/16")

// slotAddresses are the VM's and the slot's ends of slot index's link.
func slotAddresses(index int) (host, peer netip.Prefix) {
	base := slotNetwork.Addr().As4()
	base[2] = byte(index)
	base[3] = 1
	host = netip.PrefixFrom(netip.AddrFrom4(base), 30)
	base[3] = 2
	return host, netip.PrefixFrom(netip.AddrFrom4(base), 30)
}

func slotLink(index int) string { return "helper" + strconv.Itoa(index) }

// slotPeer names the slot's end of its link.
const slotPeer = "eth0"

var (
	slotRulesMu sync.Mutex
	// slotSources holds, per slot linked since the boot, the address its
	// packets leave the VM under; the zero one is the VM's own. An entry
	// outlives its link, which no rule then matches.
	slotSources = map[int]netip.Addr{}
)

// linkSlot makes slot index's link, with its far end in the network
// namespace of the process pid, and lets the VM forward for it under
// source, or under its own address for the zero one. The rules stand
// before the link does, so nothing leaves by it under another address.
func linkSlot(index, pid int, source netip.Addr) error {
	unlinkSlot(index)
	if err := setSlotSource(index, source); err != nil {
		return fmt.Errorf("set the forwarding rules: %w", err)
	}
	host, _ := slotAddresses(index)
	name := slotLink(index)
	veth := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: name}, PeerName: slotPeer, PeerNamespace: netlink.NsPid(pid)}
	if err := netlink.LinkAdd(veth); err != nil {
		return fmt.Errorf("add the link %s: %w", name, err)
	}
	link, err := netlink.LinkByName(name)
	if err != nil {
		return err
	}
	address := &net.IPNet{IP: host.Addr().AsSlice(), Mask: net.CIDRMask(host.Bits(), 32)}
	if err = netlink.AddrAdd(link, &netlink.Addr{IPNet: address}); err != nil {
		return fmt.Errorf("address %s: %w", name, err)
	}
	if err = netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("bring up %s: %w", name, err)
	}
	return nil
}

func setSlotSource(index int, source netip.Addr) error {
	slotRulesMu.Lock()
	defer slotRulesMu.Unlock()
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0); err != nil {
		return fmt.Errorf("let the VM forward: %w", err)
	}
	sources := maps.Clone(slotSources)
	sources[index] = source
	if err := writeSlotRules(sources); err != nil {
		return err
	}
	slotSources = sources
	return nil
}

// unlinkSlot removes slot index's link, which also goes when the slot's
// network namespace does.
func unlinkSlot(index int) {
	if link, err := netlink.LinkByName(slotLink(index)); err == nil {
		_ = netlink.LinkDel(link)
	}
}

// writeSlotRules replaces the nftables table of the slots in one step.
func writeSlotRules(sources map[int]netip.Addr) error {
	conn, err := nftables.New()
	if err != nil {
		return err
	}
	table := conn.AddTable(&nftables.Table{Family: nftables.TableFamilyIPv4, Name: "cloudfield_helpers"})
	conn.FlushTable(table)
	forward := conn.AddChain(&nftables.Chain{
		Name: "forward", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityFilter,
	})
	out := conn.AddChain(&nftables.Chain{
		Name: "postrouting", Table: table, Type: nftables.ChainTypeNAT,
		Hooknum: nftables.ChainHookPostrouting, Priority: nftables.ChainPriorityNATSource,
	})
	drop, leave := slotRules(sources)
	conn.AddRule(&nftables.Rule{Table: table, Chain: forward, Exprs: drop})
	for _, exprs := range leave {
		conn.AddRule(&nftables.Rule{Table: table, Chain: out, Exprs: exprs})
	}
	if err = conn.Flush(); err != nil {
		return errors.Join(err, conn.CloseLasting())
	}
	return conn.CloseLasting()
}

// slotRules are the rules for the slots in sources: drop is the forward
// rule that drops what one slot sends another, and leave holds one
// postrouting rule per slot, by the device its packets enter the VM by,
// lowest slot first: under the slot's own address where it has one, else
// under the address of the device the packet leaves by. A packet from a
// device no rule names leaves under no address of the VM.
func slotRules(sources map[int]netip.Addr) (drop []expr.Any, leave [][]expr.Any) {
	network := slotNetwork.Masked().Addr().AsSlice()
	mask := net.CIDRMask(slotNetwork.Bits(), 32)
	// in matches an IPv4 address at offset of the IP header against the
	// slots' range.
	in := func(offset uint32) []expr.Any {
		return []expr.Any{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: 4},
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4, Mask: mask, Xor: []byte{0, 0, 0, 0}},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: network},
		}
	}
	const source, destination = 12, 16
	drop = append(append(in(source), in(destination)...), &expr.Verdict{Kind: expr.VerdictDrop})
	for _, index := range slices.Sorted(maps.Keys(sources)) {
		device := make([]byte, unix.IFNAMSIZ)
		copy(device, slotLink(index))
		rule := []expr.Any{
			&expr.Meta{Key: expr.MetaKeyIIFNAME, Register: 1},
			&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: device},
		}
		if address := sources[index]; address.IsValid() {
			rule = append(rule,
				&expr.Immediate{Register: 1, Data: address.AsSlice()},
				&expr.NAT{Type: expr.NATTypeSourceNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1},
			)
		} else {
			rule = append(rule, &expr.Masq{})
		}
		leave = append(leave, rule)
	}
	return drop, leave
}
