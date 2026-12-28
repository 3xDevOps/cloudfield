package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
)

// ownRefusedRetry is how long a machine of one team waits after its server
// refused it: the server that is starting refuses for seconds.
const ownRefusedRetry = 5 * time.Second

// ownHardFreeze is how long after its server last answered a machine of one
// team freezes that server's VMs whatever runs on them.
const ownHardFreeze = 4 * time.Minute

// hostOwnServe runs the sessions of the one server this machine joined. The
// machine keeps its link to that server, is enrolled over it, and then
// serves as any session worker does, with that server as its whole fleet.
// It follows the server's release: once that is installed it returns nil,
// and its unit starts it again on the new binary with the VMs left as they
// are.
func hostOwnServe(ctx context.Context, dir string, freezer *hostfreeze.Freezer) (err error) {
	notes, err := openOwnNotes(dir)
	if err != nil {
		return err
	}
	_, _, memory, err := hostMachine(dir)
	if err != nil {
		return err
	}
	serving, stop := context.WithCancel(ctx)
	link := &hostlink.Fleet{}
	var (
		beside  sync.WaitGroup
		linkErr error
	)
	defer func() {
		stop()
		beside.Wait()
		err = errors.Join(err, linkErr)
	}()
	beside.Go(func() {
		if linkErr = hostlink.Serve(serving, dir, 0, hostlink.ServeOptions{Fleet: link, SaveMemory: memory}); linkErr != nil {
			stop()
		}
	})
	joined := enrolHost(serving, dir, link, notes)
	if joined == nil {
		return nil
	}
	parts, err := ownParts(dir, joined, link)
	if err != nil {
		return err
	}
	files := newOwnVMFiles()
	parts.Fetched = files.fetched
	install := installServerRelease(selfupdate.DefaultChecker().BaseURL(), notes.state.Joined)
	beside.Go(func() { files.keep(serving) })
	beside.Go(func() { followServer(serving, dir, notes, joined.Settings, install, stop) })
	opts := fleetOptions(dir)
	opts.Dialer, opts.Preparing = link, files.preparing
	opts.Machine.KVM = func() error {
		if kvmErr := serversetup.CheckKVM(kvmDevice); kvmErr != nil {
			return kvmErr
		}
		return files.ready()
	}
	return hostWorkerServe(serving, dir, opts, freezer, parts)
}

// ownParts is workerParts for a machine whose every session is its own
// team's: the team's share is the whole machine, whichever team the server
// is, so no line is drawn between teams. What refuses a start is the
// machine's own measured room (hostvm's admission); the floors here are
// low enough never to refuse one before that does.
func ownParts(dir string, joined *fleetlink.Joined, link fleetlink.Dialer) (workerParts, error) {
	measured := scheduler.MeasureMachine(0, dir, 0, 0)
	if measured.MemoryError != "" || measured.DiskError != "" {
		return workerParts{}, fmt.Errorf("host serve: measure this machine: %s", strings.TrimSpace(measured.MemoryError+" "+measured.DiskError))
	}
	const revision = "own"
	settings := teamslice.Settings{
		SlotFloorMilliCores: 10, FloorOversell: 1000,
		SlotMemBytes: int64(measured.StartMemoryBytes), MemFloorMinBytes: int64(measured.MemoryFloorBytes),
		SandboxProtectedBytes: 1, DiskPlaceStop: 1000,
	}
	endpoint := joined.Endpoint
	endpoint.Dialer = link
	certificate, err := ownCertificate(dir)
	if err != nil {
		return workerParts{}, err
	}
	inventory, err := endpoint.InventoryAs(certificate)
	if err != nil {
		return workerParts{}, err
	}
	var images []string
	if joined.Settings.SessionImage != "" {
		images = append(images, joined.Settings.SessionImage)
	}
	return workerParts{
		Slices: &settings, Images: images,
		Basis: func() (fleetsession.Basis, error) {
			cores, _ := scheduler.HostCores()
			usage, usageErr := disk.Filesystem(dir)
			if usageErr != nil {
				return fleetsession.Basis{}, usageErr
			}
			return fleetsession.Basis{Revision: revision, Settings: settings, Machine: teamslice.Machine{
				PhysicalCores: int64(cores), MemoryBytes: int64(measured.MemoryTotalBytes),
				DiskBytes: int64(usage.TotalBytes), DiskUsedBytes: int64(usage.TotalBytes - usage.FreeBytes),
			}}, nil
		},
		Share: func(teamkey.Key) (fleetsession.Share, bool, error) {
			// More sessions than any machine holds, in thousandths.
			return fleetsession.Share{PartMilli: 1 << 40, Revision: revision}, true, nil
		},
		Project: countSessionsOnce,
		Addresses: func() ([]netip.Addr, error) {
			server, addrErr := primaryAddrs(context.Background(), dir)
			if addrErr != nil {
				return nil, addrErr
			}
			own, addrErr := machineAddrs()
			return append(server, own...), addrErr
		},
		Inventory: inventory,
		StateName: hostproto.StateDir, StateTarget: hostproto.StateTarget,
		Own: true, BrowserImage: browserImageOf(joined.Settings),
	}, nil
}

// countSessionsOnce counts each session of a team once: one that starts is
// in flight at the floors and not yet on the machine, and one that sleeps
// weighs nothing. One whose agent finished by itself holds its floor until
// the main server ends it, and has that room until then.
func countSessionsOnce(team teamslice.Team, use wakepool.TeamUse) (admission, weight teamslice.Team, err error) {
	if team.Awake > use.Awake {
		return admission, weight, fmt.Errorf("%d sessions are awake and only %d hold a floor", team.Awake, use.Awake)
	}
	admission, weight = team, team
	admission.Awake = use.Awake + use.InFlight
	weight.Paused, weight.Stopped = 0, 0
	return admission, weight, nil
}

func machineLink(l net.Interface) bool {
	return l.Flags&net.FlagLoopback == 0 && !strings.HasPrefix(l.Name, "cfdvm") && l.Name != "cfd-vmproxy"
}

// machineAddrs is this machine's own addresses, without the ones it gives
// the VMs' network, which they need.
func machineAddrs() ([]netip.Addr, error) {
	links, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list this machine's addresses: %w", err)
	}
	var addrs []netip.Addr
	for _, l := range links {
		if !machineLink(l) {
			continue
		}
		held, addrErr := l.Addrs()
		if addrErr != nil {
			return nil, fmt.Errorf("list the addresses of %s: %w", l.Name, addrErr)
		}
		for _, a := range held {
			if p, parseErr := netip.ParsePrefix(a.String()); parseErr == nil {
				addrs = append(addrs, p.Addr().Unmap().WithZone(""))
			}
		}
	}
	return addrs, nil
}

// ownCertificate is a TLS certificate of this machine's own key, which the
// exchanges of inventory and held status show. The server knows the machine
// by the link they come on.
func ownCertificate(dir string) (tls.Certificate, error) {
	key, err := fleetlink.Key(dir)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<33, 0)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("make this machine's TLS certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// heldSessions names the sessions whose disks or VMs are on a machine that
// joined a server.
func heldSessions(dir string) ([]string, error) {
	claims, err := workerdisks.New(dir, nil, hostproto.StateDir, hostproto.StateTarget).Claims()
	if err != nil {
		return nil, err
	}
	var held []string
	for _, c := range claims {
		held = append(held, c.Run)
	}
	vms, err := filepath.Glob(filepath.Join(dir, "teams", "*", "vm", "run-*"))
	if err != nil {
		return nil, err
	}
	for _, path := range vms {
		held = append(held, filepath.Base(path))
	}
	slices.Sort(held)
	return slices.Compact(held), nil
}

// sessionCgroup holds every session VM of a joined machine and nothing
// else: a joined machine runs no server.
var sessionCgroup = filepath.Join("/sys/fs/cgroup", runtime.SessionSlice)

// stoppedVMs counts the running session VMs under group that are held where
// they are.
func stoppedVMs(group string) (int, error) {
	units, err := filepath.Glob(filepath.Join(group, "cloudfield-t.slice", "*", "cloudfield-vm-*.service", "cgroup.events"))
	if err != nil {
		return 0, err
	}
	stopped := 0
	for _, path := range units {
		events, readErr := os.ReadFile(path)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			return 0, readErr
		}
		if strings.Contains(string(events), "frozen 1") {
			stopped++
		}
	}
	return stopped, nil
}

// endSessionVMs ends every session VM at once, a frozen one too, and
// returns once none is left.
func endSessionVMs(ctx context.Context) error {
	err := os.WriteFile(filepath.Join(sessionCgroup, "cgroup.kill"), []byte("1"), 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("end the session VMs: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		events, readErr := os.ReadFile(filepath.Join(sessionCgroup, "cgroup.events"))
		if errors.Is(readErr, fs.ErrNotExist) || readErr == nil && strings.Contains(string(events), "populated 0") {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("end the session VMs: %w", readErr)
		}
		select {
		case <-ctx.Done():
			return errors.New("the session VMs did not end within 30 seconds; nothing was deleted")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// discardSessions deletes the sessions kept on a machine its server
// removed. ask is nil where the person already agreed.
func discardSessions(ctx context.Context, w io.Writer, dir string, ask func(string) (bool, error)) error {
	link, err := hostlink.ReadLink(dir)
	if err != nil {
		return err
	}
	if err = hostlink.RefuseServerDataDir(dir); err != nil {
		return err
	}
	removed, err := hostlink.Removed(ctx, dir)
	if err != nil {
		return fmt.Errorf("the main machine at %s cannot be asked whether it removed this machine, so nothing was deleted: %w", link.Primary, err)
	}
	if !removed {
		return fmt.Errorf("the main machine at %s still lists this machine, so nothing was deleted: remove the machine there first", link.Primary)
	}
	held, err := heldSessions(dir)
	if err != nil {
		return err
	}
	copies, err := vmimage.SavedBases(imagesDir(dir))
	if err != nil {
		return err
	}
	if len(held) == 0 {
		if copies > 0 {
			if err = stopHostService(ctx); err != nil {
				return err
			}
			if err = discardEnvironments(dir); err != nil {
				return fmt.Errorf("delete the copies of saved environments: %w", err)
			}
			_, _ = fmt.Fprintf(w, "this machine holds no session; deleted %s\n", countOfCopies(copies))
			return nil
		}
		_, _ = fmt.Fprintln(w, "this machine holds no session")
		return nil
	}
	_, _ = fmt.Fprintf(w, "this machine holds %s of the main machine at %s, which removed it:\n", countOf(len(held), "session"), link.Primary)
	for _, id := range held {
		_, _ = fmt.Fprintln(w, "  "+id)
	}
	_, _ = fmt.Fprintln(w, "work in them that was not saved to the main machine is lost for good")
	if ask != nil {
		if yes, askErr := ask("delete them? [y/N] "); askErr != nil {
			return askErr
		} else if !yes {
			return errors.New("nothing was deleted")
		}
	}
	// On a machine that runs a server too, the slice holds that server's
	// sessions.
	if _, err = hostfreeze.New(dir); err != nil {
		return fmt.Errorf("nothing was deleted: %w", err)
	}
	if err = stopHostService(ctx); err != nil {
		return err
	}
	if err = endSessionVMs(ctx); err != nil {
		return err
	}
	if err = os.RemoveAll(filepath.Join(dir, "teams")); err != nil {
		return fmt.Errorf("delete the sessions: %w", err)
	}
	if err = discardEnvironments(dir); err != nil {
		return fmt.Errorf("the sessions are deleted, but not the copies of saved environments: %w", err)
	}
	_, _ = fmt.Fprintf(w, "deleted %s; this machine can join a server again\n", countOf(len(held), "session"))
	return nil
}
