package helper

import (
	"bytes"
	"errors"
	"net/netip"
	"testing"

	"github.com/google/nftables/expr"
)

// A helper keeps the address its start named: a boot reads it from the
// record, and a repeat that names another one or none is refused, as is a
// start that names another helper's address or no IPv4 address. A helper
// started without one keeps the VM's, whatever a repeat names.
func TestAHelperKeepsTheAddressItsStartNamed(t *testing.T) {
	ctx, records := t.Context(), t.TempDir()
	table, err := newSlots(records, nil, slotCheckouts, (&countedSlots{}).system())
	if err != nil {
		t.Fatal(err)
	}
	start := func(run, address string) error {
		req := helperStart(run, "one")
		req.Address = address
		return table.start(ctx, req)
	}
	for range 2 {
		if err = start("a", "10.201.0.7"); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct{ run, address string }{
		"a repeat with another address": {"a", "10.201.0.8"},
		"a repeat with no address":      {"a", ""},
		"another helper's address":      {"b", "10.201.0.7"},
		"an IPv6 address":               {"b", "fd00::1"},
		"a name":                        {"b", "helper"},
	} {
		if err = start(c.run, c.address); !errors.Is(err, errInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err = start("c", ""); err != nil {
		t.Fatal(err)
	}
	if err = start("c", "10.201.0.9"); err != nil {
		t.Errorf("a repeat that names an address for a helper started without one: %v", err)
	}
	if table, err = newSlots(records, nil, slotCheckouts, (&countedSlots{}).system()); err != nil {
		t.Fatal(err)
	}
	if a, c := table.byRun["a"].rec.Source, table.byRun["c"].rec.Source; a != netip.MustParseAddr("10.201.0.7") || c.IsValid() {
		t.Errorf("after a boot a sends from %s and c from %s; want 10.201.0.7 and the VM's own", a, c)
	}
}

// A slot with an address of its own leaves the VM under that address and
// under no other: the one rule that names its device rewrites the source
// to it, and no rule sends a packet out under the VM's address without
// naming the device it came by. A slot without one leaves under the VM's.
func TestAnAddressedSlotLeavesOnlyUnderItsAddress(t *testing.T) {
	own := netip.MustParseAddr("10.201.0.7")
	_, leave := slotRules(map[int]netip.Addr{3: own, 1: {}})
	if len(leave) != 2 {
		t.Fatalf("%d rules for two slots, want one each", len(leave))
	}
	for i, slot := range []struct {
		device string
		source netip.Addr
	}{{"helper1", netip.Addr{}}, {"helper3", own}} {
		rule := leave[i]
		meta, isMeta := rule[0].(*expr.Meta)
		cmp, isCmp := rule[1].(*expr.Cmp)
		if !isMeta || !isCmp || meta.Key != expr.MetaKeyIIFNAME || cmp.Op != expr.CmpOpEq || string(bytes.TrimRight(cmp.Data, "\x00")) != slot.device {
			t.Fatalf("rule %d does not begin with the device %s: %#v, %#v", i, slot.device, rule[0], rule[1])
		}
		var masquerades, rewrites int
		var to []byte
		for _, part := range rule[2:] {
			switch p := part.(type) {
			case *expr.Masq:
				masquerades++
			case *expr.Immediate:
				to = p.Data
			case *expr.NAT:
				if p.Type == expr.NATTypeSourceNAT {
					rewrites++
				}
			}
		}
		if slot.source.IsValid() {
			if masquerades != 0 || rewrites != 1 || !bytes.Equal(to, slot.source.AsSlice()) {
				t.Errorf("%s: %d masquerades, %d rewrites to %v; want only a rewrite to %s", slot.device, masquerades, rewrites, to, slot.source)
			}
		} else if masquerades != 1 || rewrites != 0 {
			t.Errorf("%s: %d masquerades, %d rewrites; want only a masquerade", slot.device, masquerades, rewrites)
		}
	}
}
