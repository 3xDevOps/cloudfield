// Package workerstart is the order in which a machine that makes session
// VMs lets them run again at a start, and the addresses it keeps them off.
package workerstart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// Controller is one team's controller, at the address an order names.
type Controller struct {
	Team    teamkey.Key
	Address string
}

// Apart is the addresses no VM of this machine reaches: the fleet
// service's and those of each controller this machine dialed. set takes
// the whole of them, one call at a time ((*vm.TeamTaps).SetAddresses).
// None is given up: no connection that ended, name that stopped
// resolving, order that is gone or stop of this process retires an
// address, and nothing here says that one is retired. They are written
// down at path before set is given them, so a start has them again.
type Apart struct {
	path    string
	set     func(ctx context.Context, addrs []netip.Addr) error
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)

	mu sync.Mutex
	// known is what is written down, in order.
	known []netip.Addr
	// taken says set took known in this process and no call failed since.
	taken bool
}

// OpenApart reads the addresses a start before this one wrote down at
// path. A machine that wrote none has none, and what cannot be read is an
// error: an address kept from the VMs is not forgotten.
func OpenApart(path string, set func(context.Context, []netip.Addr) error, resolve func(context.Context, string) ([]netip.Addr, error)) (*Apart, error) {
	k := &Apart{path: path, set: set, resolve: resolve}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return k, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &k.known)
	}
	if err == nil && slices.ContainsFunc(k.known, func(a netip.Addr) bool { return !a.IsValid() }) {
		err = errors.New("an entry is no address")
	}
	if err != nil {
		return nil, fmt.Errorf("host serve: the addresses this machine keeps its VMs off: %w", err)
	}
	return k, nil
}

// Cover has set take addrs with all that is written down, unless it took
// exactly that in this process and no call failed since.
func (k *Apart) Cover(ctx context.Context, addrs []netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	all := slices.Concat(k.known, addrs)
	slices.SortFunc(all, func(x, y netip.Addr) int { return x.Compare(y) })
	all = slices.Compact(all)
	if k.taken && slices.Equal(all, k.known) {
		return nil
	}
	if !slices.Equal(all, k.known) {
		raw, err := json.Marshal(all)
		if err == nil {
			err = selfupdate.WriteFileAtomic(k.path, raw)
		}
		if err != nil {
			return fmt.Errorf("write down the addresses the VMs are kept off: %w", err)
		}
		k.known = all
	}
	k.taken = false
	if err := k.set(ctx, all); err != nil {
		return err
	}
	k.taken = true
	return nil
}

// Thaw lets the machine's VMs run again at a start, in the one
// order that leaves none running unprotected: each team's VMs are held,
// then all are kept off the fleet service and the controllers, then the
// egress proxy starts, and only then is the group above them let run. A
// step that fails leaves the group frozen and the steps after it undone.
func Thaw(ctx context.Context, hold, cover, prepare, lift func(context.Context) error) error {
	if err := hold(ctx); err != nil {
		return fmt.Errorf("host serve: hold the VMs this machine already has: %w", err)
	}
	if err := cover(ctx); err != nil {
		return err
	}
	if err := prepare(ctx); err != nil {
		return fmt.Errorf("host serve: start the egress proxy: %w", err)
	}
	if err := lift(ctx); err != nil {
		return fmt.Errorf("host serve: let the teams' slices run under their own holds: %w", err)
	}
	return nil
}

// AddressAttempt binds one verified delivery to its installation. Lift
// confirms the installed set against the independent head before calling
// the supplied function. Abandon is safe after Lift.
type AddressAttempt interface {
	Addresses() []netip.Addr
	Lift(context.Context, func(context.Context) error) error
	Abandon()
}

type TakeAddresses func(context.Context, []netip.Addr) (AddressAttempt, error)

// ThawVerified takes a new delivery under hold. Only this attempt can
// authorize lifting the hold, even when another publication arrives.
func (k *Apart) ThawVerified(ctx context.Context, hold func(context.Context) error, take TakeAddresses,
	service []netip.Addr, controllers func() []Controller, prepare, lift func(context.Context) error) error {
	var attempt AddressAttempt
	defer func() {
		if attempt != nil {
			attempt.Abandon()
		}
	}()
	return Thaw(ctx, hold, func(ctx context.Context) error {
		k.mu.Lock()
		retained := slices.Clone(k.known)
		k.mu.Unlock()
		a, err := take(ctx, retained)
		if err != nil {
			return fmt.Errorf("host serve: take the protected addresses: %w", err)
		}
		if a == nil {
			return errors.New("host serve: missing verified addresses")
		}
		attempt = a
		return k.Starting(ctx, func() ([]netip.Addr, error) { return a.Addresses(), nil }, service, controllers())
	}, prepare, func(ctx context.Context) error {
		return attempt.Lift(ctx, lift)
	})
}

// Starting keeps the VMs off every address of whole, which is the set
// the fleet verified, off the fleet service and off the controller of
// every order this machine holds, in one call, before any VM runs. A set
// that cannot be read or is empty, and one controller that cannot be
// resolved, fail it with nothing set.
func (k *Apart) Starting(ctx context.Context, whole func() ([]netip.Addr, error), service []netip.Addr, controllers []Controller) error {
	all, err := whole()
	if err == nil && (len(all) == 0 || slices.ContainsFunc(all, func(a netip.Addr) bool { return !a.IsValid() })) {
		err = errors.New("it is empty or names what is no address")
	}
	if err != nil {
		return fmt.Errorf("host serve: the addresses this machine's VMs must not reach: %w", err)
	}
	all = slices.Concat(all, service)
	for _, target := range controllers {
		host, _, splitErr := net.SplitHostPort(target.Address)
		if splitErr != nil {
			return fmt.Errorf("host serve: the address of team %s's controller: %w", target.Team, splitErr)
		}
		found, resolveErr := k.resolve(ctx, host)
		if resolveErr != nil || len(found) == 0 {
			return fmt.Errorf("host serve: resolve team %s's controller, which the VMs must not reach: %w", target.Team, errors.Join(resolveErr, errors.New("it has no address")))
		}
		all = append(all, found...)
	}
	if err = k.Cover(ctx, all); err != nil {
		return fmt.Errorf("host serve: keep the VMs off the fleet service and the controllers: %w", err)
	}
	return nil
}

// Dialing keeps the VMs off the controller c before this machine dials
// it, and returns the one address to dial, which is among those the VMs
// are kept off: the name is not resolved again.
func (k *Apart) Dialing(ctx context.Context, c Controller) (string, error) {
	host, port, err := net.SplitHostPort(c.Address)
	if err != nil {
		return "", fmt.Errorf("host serve: the address of team %s's controller: %w", c.Team, err)
	}
	found, err := k.resolve(ctx, host)
	if err != nil || len(found) == 0 {
		return "", fmt.Errorf("host serve: resolve team %s's controller, which the VMs must not reach: %w", c.Team, errors.Join(err, errors.New("it has no address")))
	}
	if err = k.Cover(ctx, found); err != nil {
		return "", fmt.Errorf("host serve: keep the VMs off team %s's controller: %w", c.Team, err)
	}
	return net.JoinHostPort(found[0].Unmap().String(), port), nil
}
