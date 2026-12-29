package vm

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// helperSubnet holds one address per helper beside a session with egress
// control: the helper's packets leave the VM under it, so the egress proxy
// tells them from the session's. It sits outside Docker's default address
// pools, as vmSubnet does. No link holds an address of it: each is a route
// to its VM's tap.
var helperSubnet = netip.MustParsePrefix("10.201.0.0/16")

// HelperAddress returns the address the packets of the helper run leave
// host's VM under, and routes it to that VM's tap: the caller names it in
// the helper's start. A repeat returns the same one. A VM without egress
// control gets the zero address, and its helpers leave under its own.
func (r *Runtime) HelperAddress(ctx context.Context, host, helper domain.RunID) (netip.Addr, error) {
	run := string(helper)
	e := r.vms
	unlock, err := e.lockCtx(ctx, string(host))
	if err != nil {
		return netip.Addr{}, err
	}
	defer unlock()
	rec, err := e.load(string(host))
	if err != nil {
		return netip.Addr{}, err
	}
	if !rec.Egress {
		return netip.Addr{}, nil
	}
	addr, held := rec.HelperAddr[run]
	if !held {
		if addr, err = e.allocateHelperAddr(rec, run); err != nil {
			return netip.Addr{}, err
		}
	}
	return addr, e.routeHelper(ctx, rec, addr)
}

// allocateHelperAddr records for run the next address after the one given
// last that no VM's record holds, so while this server runs an address a
// helper left names no other helper until the range came round. A server
// that starts goes on after the highest one still recorded, or from the
// first of the range when none is.
func (e *engine) allocateHelperAddr(rec *record, run string) (netip.Addr, error) {
	e.netMu.Lock()
	defer e.netMu.Unlock()
	// Every VM's directory is read, so a record that cannot be read stops
	// the allocation.
	keys, err := e.folders()
	if err != nil {
		return netip.Addr{}, err
	}
	used := map[netip.Addr]bool{}
	highest := helperSubnet.Addr()
	for _, key := range keys {
		other, loadErr := e.load(key)
		if errors.Is(loadErr, runtime.ErrNotFound) || errors.Is(loadErr, errRecordRefused) {
			// A directory without a record holds none, and a record this server
			// refuses names nobody to egressKey either.
			continue
		}
		if loadErr != nil {
			return netip.Addr{}, fmt.Errorf("vm runtime: read the helper addresses of VM %s: %w", key, loadErr)
		}
		for _, addr := range other.HelperAddr {
			used[addr] = true
			if highest.Less(addr) {
				highest = addr
			}
		}
	}
	next := e.helperAddr
	if !next.IsValid() {
		next = highest
	}
	for range 1 << (32 - helperSubnet.Bits()) {
		// The first and the last address of the range are left out.
		if next = next.Next(); !helperSubnet.Contains(next.Next()) {
			next = helperSubnet.Addr().Next()
		}
		if used[next] {
			continue
		}
		if rec.HelperAddr == nil {
			rec.HelperAddr = map[string]netip.Addr{}
		}
		rec.HelperAddr[run] = next
		if err = e.store(rec); err != nil {
			delete(rec.HelperAddr, run)
			return netip.Addr{}, err
		}
		e.helperAddr = next
		return next, nil
	}
	return netip.Addr{}, fmt.Errorf("vm runtime: every helper address in %s is in use", helperSubnet)
}

// routeHelper makes the host reach addr by rec's tap and accept it from
// there alone: the firewall drops a packet whose source its tap is not the
// route to.
func (e *engine) routeHelper(ctx context.Context, rec *record, addr netip.Addr) error {
	_, guestAddr := netAddrs(rec.Net)
	return e.run(ctx, "ip", "route", "replace", netip.PrefixFrom(addr, 32).String(), "via", guestAddr.String(), "dev", tapName(rec.Net, rec.Egress))
}

// routeHelpers routes the addresses of rec's helpers again once its VM
// runs: the tap of a boot or a restore is a new one, and the routes went
// with the last.
func (e *engine) routeHelpers(ctx context.Context, rec *record) error {
	for _, run := range slices.Sorted(maps.Keys(rec.HelperAddr)) {
		if err := e.routeHelper(ctx, rec, rec.HelperAddr[run]); err != nil {
			return err
		}
	}
	return nil
}

// forgetHelperAddr frees the address of the helper at place and removes
// its route. The route of a VM that does not run went with its tap.
func (e *engine) forgetHelperAddr(ctx context.Context, place execPlace) error {
	unlock, err := e.lockCtx(ctx, place.key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := e.load(place.key)
	if err != nil {
		return err
	}
	addr, held := rec.HelperAddr[place.helper.Run]
	if !held {
		return nil
	}
	delete(rec.HelperAddr, place.helper.Run)
	if err = e.store(rec); err != nil {
		return err
	}
	if up, runErr := e.running(ctx, place.key); runErr != nil || !up {
		return runErr
	}
	return e.run(ctx, "ip", "route", "del", netip.PrefixFrom(addr, 32).String(), "dev", tapName(rec.Net, rec.Egress))
}
