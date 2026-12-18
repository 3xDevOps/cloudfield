package helper

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/vishvananda/netlink"
)

// Each slot's network namespace reaches the VM's over a link of its own,
// numbered from 198.18.0.0/16, the range kept for tests between networks,
// which no network a session reaches should use. The VM forwards a slot's
// packets out under its own address, so the host sees one VM as before,
// and forwards none from one slot to another.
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
	slotRulesMu   sync.Mutex
	slotRulesDone bool
)

// linkSlot makes slot index's link, with its far end in the network
// namespace of the process pid, and lets the VM forward for it.
func linkSlot(index, pid int) error {
	unlinkSlot(index)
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
	slotRulesMu.Lock()
	defer slotRulesMu.Unlock()
	if slotRulesDone {
		return nil
	}
	if err = os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0); err != nil {
		return fmt.Errorf("let the VM forward: %w", err)
	}
	if err = slotRules(); err != nil {
		return fmt.Errorf("set the forwarding rules: %w", err)
	}
	slotRulesDone = true
	return nil
}

// unlinkSlot removes slot index's link, which also goes when the slot's
// network namespace does.
func unlinkSlot(index int) {
	if link, err := netlink.LinkByName(slotLink(index)); err == nil {
		_ = netlink.LinkDel(link)
	}
}

// slotRules writes the nftables table for every slot: packets from a slot
// to another slot are dropped, and packets from a slot to anywhere else
// leave under the address of the device they leave by.
func slotRules() error {
	conn, err := nftables.New()
	if err != nil {
		return err
	}
	table := conn.AddTable(&nftables.Table{Family: nftables.TableFamilyIPv4, Name: "cloudfield_helpers"})
	conn.FlushTable(table)
	network := slotNetwork.Masked().Addr().AsSlice()
	mask := net.CIDRMask(slotNetwork.Bits(), 32)
	// in matches an IPv4 address at offset of the IP header against the
	// slots' range.
	in := func(offset uint32, op expr.CmpOp) []expr.Any {
		return []expr.Any{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: offset, Len: 4},
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4, Mask: mask, Xor: []byte{0, 0, 0, 0}},
			&expr.Cmp{Op: op, Register: 1, Data: network},
		}
	}
	const source, destination = 12, 16
	forward := conn.AddChain(&nftables.Chain{
		Name: "forward", Table: table, Type: nftables.ChainTypeFilter,
		Hooknum: nftables.ChainHookForward, Priority: nftables.ChainPriorityFilter,
	})
	conn.AddRule(&nftables.Rule{Table: table, Chain: forward, Exprs: append(append(in(source, expr.CmpOpEq), in(destination, expr.CmpOpEq)...), &expr.Verdict{Kind: expr.VerdictDrop})})
	out := conn.AddChain(&nftables.Chain{
		Name: "postrouting", Table: table, Type: nftables.ChainTypeNAT,
		Hooknum: nftables.ChainHookPostrouting, Priority: nftables.ChainPriorityNATSource,
	})
	conn.AddRule(&nftables.Rule{Table: table, Chain: out, Exprs: append(append(in(source, expr.CmpOpEq), in(destination, expr.CmpOpNeq)...), &expr.Masq{})})
	if err = conn.Flush(); err != nil {
		return errors.Join(err, conn.CloseLasting())
	}
	return conn.CloseLasting()
}
