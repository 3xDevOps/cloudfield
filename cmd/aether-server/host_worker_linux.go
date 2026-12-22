package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/fleetsession"
	"github.com/3xDevOps/cloudfield/internal/hostfreeze"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/sharedhost"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workerdisks"
	"github.com/3xDevOps/cloudfield/internal/workerinventory"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

// workerParts is what a machine that makes session VMs needs from the
// parts that own them. Every one is required: a machine that lacks one
// serves no session.
type workerParts struct {
	// Enforcer holds each team on this machine to what the operator's
	// documents say.
	Enforcer workercheck.Enforcer
	// Fence freezes one team's VMs when this machine loses that team's
	// controller.
	Fence *workercheck.Fence
	// Transport is what makes and serves one connection to a team's
	// controller, over what this machine answers on it.
	Transport func(workerServices) fleetsession.Connect
	// Inventory carries this machine's inventory to the fleet service.
	Inventory workerinventory.Exchange
	// StateName and StateTarget are the one directory every session's
	// state disk holds: the name a controller gives it, and where it
	// appears in the VM.
	StateName, StateTarget string
}

func (p workerParts) check() error {
	var missing []string
	if p.Enforcer == nil {
		missing = append(missing, "what holds a team to its limits")
	}
	if p.Fence == nil {
		missing = append(missing, "what freezes a team that lost its controller")
	}
	if p.Transport == nil {
		missing = append(missing, "what carries a controller's calls")
	}
	if p.Inventory == nil {
		missing = append(missing, "where the fleet service takes its inventory")
	}
	if p.StateName == "" || !filepath.IsAbs(p.StateTarget) {
		missing = append(missing, "the directory a session's state disk holds")
	}
	if len(missing) != 0 {
		return fmt.Errorf("host serve: %s=1 has this machine make session VMs, and it lacks %s: unset it to test and report this machine only", workerSessionsEnv, strings.Join(missing, ", "))
	}
	return nil
}

// workerServices is what this machine answers on a connection to a team's
// controller once the connection's link is open. Each takes the team from
// that link and from nothing a call or a stream carries.
type workerServices struct {
	// Enrolment is the key this machine dials with and the machine
	// certificate it presents, as they are at now.
	Enrolment func(now time.Time) (key ed25519.PrivateKey, certificate string, err error)
	// Sessions opens and closes the connection's link, and Residents and
	// Exports answer the calls that come on it.
	Sessions  *fleetsession.Sessions
	Residents *fleetsession.Residents
	Exports   *fleetsession.Exports
	// Vsock is the host side of the vsock device of the VM the engine
	// knows as key, for Residents.Guests.
	Vsock func(key string) (string, error)
	// Disks is the machine's disks, which a replacement's disks are
	// staged into, Packs the stager of what a team staged for its
	// checkouts, and Scratch a directory on the disks' filesystem that
	// only this service reads, for a stage that is not kept yet.
	Disks   *workerdisks.Provider
	Packs   func(team teamkey.Key) (*hoststage.Stager, error)
	Scratch string
}

// inventoryEvery is how often a machine sends what it holds: as often as
// it reports itself.
const inventoryEvery = 15 * time.Second

// hostWorkerServe is hostFleetServe for a machine that makes session VMs:
// it takes each team's orders from the fleet link, dials the controller of
// each team it is assigned and answers that controller's calls on the VMs
// it made for it. opts is what the machine reports of itself.
//
// The checks, with their inventory journal, are loaded before the fleet
// link hands on its first document. Every team with a VM here is held at
// the fence, and the machine's disks and its record of removals are
// bound, before the first connection is made. When
// ctx ends the fleet link stops first, then the connections and the
// inventory, and the session path closes before the VMs' records do.
func hostWorkerServe(ctx context.Context, dir string, opts fleetlink.Options, freezer *hostfreeze.Freezer, parts workerParts) (err error) {
	if err = parts.check(); err != nil {
		return err
	}
	// The unit's watchdog and its freeze service are what stop every VM
	// when this process stops or its fence no longer works.
	if freezer == nil || os.Getenv("WATCHDOG_USEC") == "" {
		return fmt.Errorf("host serve: a machine makes session VMs only under %s.service with its watchdog, which freezes them when this process stops", serversetup.HostServiceName)
	}
	if err = checkServiceWatchdogs(ctx, runSystemctl); err != nil {
		return err
	}
	if err = serversetup.CheckKVM(kvmDevice); err != nil {
		return fmt.Errorf("host serve: this machine makes no session VM: %w", err)
	}
	joined, err := fleetlink.ReadJoined(dir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("host serve: find this binary for session VMs: %w", err)
	}
	ledger, measure, _, err := hostMachine(dir)
	if err != nil {
		return err
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), server.DefaultVMKernel, nil, ledger)
	if err != nil {
		return fmt.Errorf("host serve: open the VM image store: %w", err)
	}
	teamRoot := filepath.Join(dir, "teams")
	if err = os.MkdirAll(teamRoot, 0o700); err != nil {
		return err
	}
	disks := workerdisks.New(dir, images, parts.StateName, parts.StateTarget)
	defer func() { err = errors.Join(err, disks.Close()) }()
	engine, err := vm.NewHost(vm.Config{
		DataDir: dir, Images: images, Monitor: []string{exe, vm.MonitorCommand}, Helper: exe,
		HostCheck:     func() error { return serversetup.CheckReflink(dir) },
		CheckoutDisks: disks,
		Teams: &vm.TeamLayout{
			Root: teamRoot,
			Slice: func(team teamkey.Key) string {
				slice, _ := teamslice.Name(team)
				return slice
			},
			Cgroup: func(cgroupRoot string, team teamkey.Key) string {
				path, _ := teamslice.Path(cgroupRoot, team)
				return path
			},
			SameFilesystem: disk.SameFilesystem,
		},
	})
	if err != nil {
		return err
	}
	service, err := fleetServiceAddrs(ctx, joined.URL)
	if err != nil {
		return err
	}
	if err = engine.StartNetwork(ctx, service); err != nil {
		return err
	}
	// Nothing here lets one team's VMs connect while another's stay
	// blocked, so none opens a connection.
	if err = engine.BlockNewConnections(ctx, true); err != nil {
		return err
	}
	pushed := egress.NewPushed()
	proxy := egress.New(engine, pushed, noTimeline{})
	proxy.Block(service)
	if _, err = proxy.Prepare(ctx); err != nil {
		return fmt.Errorf("host serve: start the egress proxy: %w", err)
	}
	defer func() { err = errors.Join(err, proxy.Close()) }()
	if err = fleetlink.ClearStarting(dir); err != nil {
		return err
	}

	sessions, err := fleetsession.StartServing(ctx, dir, joined, parts.Enforcer, time.Now)
	if err != nil {
		return err
	}
	sessions.BindFence(parts.Fence)
	// Every team with a VM here is held, in its own slice, while the
	// group above them is still frozen as host serve began. Only then is
	// the group let run: each team stays held until its own controller
	// thaws it.
	if err = sessions.Recover(ctx); err != nil {
		return fmt.Errorf("host serve: hold the VMs this machine already has: %w", err)
	}
	if err = freezer.Lift(ctx); err != nil {
		return fmt.Errorf("host serve: let the teams' slices run under their own holds: %w", err)
	}
	teams := hostvm.NewTeams(engine, pushedEgress{pushed}, nil, measure, dir, sessions.Team,
		func(key string) (func(), error) { return fleetlink.Admit(dir, key) })
	defer func() { err = errors.Join(err, teams.Close()) }()
	defer sessions.Close()
	teams.BindDisks(disks)
	residents := sessions.Residents(teams)
	kept, err := workerrelease.OpenRemovals(filepath.Join(dir, "host", "releases"))
	if err != nil {
		return err
	}
	residents.BindRemovals(kept)
	exporting, staging := filepath.Join(dir, "host", "exports"), filepath.Join(dir, "host", "stages")
	for _, scratch := range []string{exporting, staging} {
		if err = os.MkdirAll(scratch, 0o700); err != nil {
			return err
		}
	}
	exports, err := residents.Exports(disks, exporting)
	if err != nil {
		return err
	}
	sender, err := sessions.Inventory(parts.Inventory)
	if err != nil {
		return err
	}
	connect := parts.Transport(workerServices{
		Enrolment: func(now time.Time) (ed25519.PrivateKey, string, error) {
			key, held, _, enrolErr := fleetlink.Enrolment(dir, now)
			if enrolErr != nil {
				return nil, "", enrolErr
			}
			return key, held.MachineCertificate, nil
		},
		Sessions: sessions, Residents: residents, Exports: exports, Vsock: engine.VsockPath, Disks: disks,
		Packs: func(team teamkey.Key) (*hoststage.Stager, error) {
			staged, stageErr := sharedhost.StageDir(dir, team)
			if stageErr != nil {
				return nil, stageErr
			}
			return &hoststage.Stager{Dir: staged}, nil
		},
		Scratch: staging,
	})
	if connect == nil {
		return errors.New("host serve: what carries a controller's calls made no connection to keep")
	}

	opts.VMs = func(counting context.Context) (int, error) { return workerVMs(counting, dir, engine.List) }
	opts.Released = func() error { return workerNeverHeld(dir) }
	background, stop := context.WithCancel(ctx)
	var running sync.WaitGroup
	running.Go(func() { sessions.KeepLinks(background, connect) })
	running.Go(func() { sendInventory(background, dir, sender) })
	// Fed from the fence alone: when it stops moving, or fails, the
	// watchdog ends this process and the freeze service freezes the group.
	running.Go(func() {
		sessions.KeepFence(background, func() {
			if feedErr := freezer.Feed(); feedErr != nil {
				slog.Error("host serve: the watchdog is not fed, and the VMs are being frozen", "error", feedErr)
			}
		})
	})
	defer func() {
		stop()
		running.Wait()
	}()
	return fleetlink.Serve(ctx, dir, sessions.Options(opts))
}

// fleetServiceAddrs resolves the fleet service at rawURL, which no VM may
// reach.
func fleetServiceAddrs(ctx context.Context, rawURL string) ([]netip.Addr, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("host serve: the fleet service's address %q names no host", rawURL)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return nil, fmt.Errorf("host serve: resolve the fleet service %s, which the VMs must not reach: %w", u.Hostname(), err)
	}
	return addrs, nil
}

// workerVMs counts the VMs the engine lists and those being made that it
// does not list yet, each once.
func workerVMs(ctx context.Context, dataDir string, list func(context.Context) ([]vm.VM, error)) (int, error) {
	// Read before the engine's list: a VM whose start ends between the
	// two reads is in one of them.
	keys, err := fleetlink.Starting(dataDir)
	if err != nil {
		return 0, err
	}
	vms, err := list(ctx)
	if err != nil {
		return 0, err
	}
	for _, v := range vms {
		if !slices.Contains(keys, v.Key) {
			keys = append(keys, v.Key)
		}
	}
	return len(keys), nil
}

// workerNeverHeld is neverHeldVMs for a machine that keeps each team's
// calls in the team's own folder: nil while no team has made a VM call
// here.
func workerNeverHeld(dataDir string) error {
	journals, err := filepath.Glob(filepath.Join(dataDir, "teams", "*", "host", "journal.jsonl"))
	if err != nil {
		return err
	}
	if len(journals) != 0 {
		return fmt.Errorf("this machine has taken VM calls for %d teams (%s), and this release cannot check that each VM's work was received before the VM left", len(journals), journals[0])
	}
	return nil
}

// sendInventory publishes what this machine holds every inventoryEvery,
// under the enrolment it has then, until ctx ends. A publish that failed
// leaves every event in the journal for the next.
func sendInventory(ctx context.Context, dataDir string, sender *workerinventory.Sender) {
	tick := time.NewTicker(inventoryEvery)
	defer tick.Stop()
	for {
		key, joined, certificate, err := fleetlink.Enrolment(dataDir, time.Now())
		if err == nil {
			err = sender.Publish(ctx, workerinventory.Enrolment{
				Enrolment: inventoryv1.Enrolment{
					Operator: joined.Operator, Cell: joined.CellID, Worker: joined.WorkerID,
					Certificate: inventoryv1.CertificateDigest(joined.MachineCertificate),
				},
				Key: key, NotAfter: certificate.NotAfter.Time,
			})
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("host serve: this machine's inventory is not sent", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
