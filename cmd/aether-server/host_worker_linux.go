package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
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
	"github.com/3xDevOps/cloudfield/internal/hostlink"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linkwire"
	"github.com/3xDevOps/cloudfield/internal/hostlink/teamend"
	"github.com/3xDevOps/cloudfield/internal/hoststage"
	"github.com/3xDevOps/cloudfield/internal/hostvm"
	"github.com/3xDevOps/cloudfield/internal/operator"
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

// workerParts is what a machine that makes session VMs needs and nothing
// on it supplies yet. Every one is required: a machine that lacks one
// serves no session.
type workerParts struct {
	// Slices is the operator's values for this machine's team slices.
	Slices *teamslice.Settings
	// Basis is the machine's figures and their revision, Share the part of
	// the machine verified for a team against a revision of them, and
	// Project how a team's sessions count for a placement and for its
	// weight. The machine's accounts are kept with them: a team with no
	// share, or one of another revision, is held to nothing and gets no VM.
	Basis   func() (fleetsession.Basis, error)
	Share   func(team teamkey.Key) (fleetsession.Share, bool, error)
	Project fleetsession.Projection
	// Inventory carries this machine's inventory to the fleet service.
	Inventory workerinventory.Exchange
	// StateName and StateTarget are the one directory every session's
	// state disk holds: the name a controller gives it, and where it
	// appears in the VM.
	StateName, StateTarget string
}

func (p workerParts) check() error {
	var missing []string
	if p.Slices == nil || p.Basis == nil || p.Share == nil || p.Project == nil {
		missing = append(missing, "the operator's values for a team's slice and its part of this machine")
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

// allotted puts a team's limits in force only while this machine's part of
// the team is known, and gives the slice enforcer the part it read then:
// a part that is missing is never read as a team with nothing.
type allotted struct {
	workercheck.Enforcer
	part func(teamkey.Key) (teamslice.Team, error)

	mu    sync.Mutex
	teams map[teamkey.Key]teamslice.Team
}

// use has a read the parts of teams with part from now on.
func (a *allotted) use(part func(teamkey.Key) (teamslice.Team, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.part = part
}

func (a *allotted) read(team teamkey.Key) error {
	a.mu.Lock()
	part := a.part
	a.mu.Unlock()
	if part == nil {
		return fmt.Errorf("team %s: this machine's accounts are not open", team)
	}
	t, err := part(team)
	if err != nil {
		return fmt.Errorf("team %s: this machine's part of the team is not known: %w", team, err)
	}
	if t.Key != team {
		return fmt.Errorf("team %s: the part read for it is of team %q", team, t.Key)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.teams[team] = t
	return nil
}

func (a *allotted) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	if err := a.read(team); err != nil {
		return err
	}
	return a.Enforcer.TeamLimits(ctx, team, l)
}

// CellSettings sets every slice again, so each team's part is read again
// first: one that is no longer known leaves the settings out of force.
func (a *allotted) CellSettings(ctx context.Context, s workercheck.Settings) error {
	a.mu.Lock()
	teams := slices.Sorted(maps.Keys(a.teams))
	a.mu.Unlock()
	for _, team := range teams {
		if err := a.read(team); err != nil {
			return err
		}
	}
	return a.Enforcer.CellSettings(ctx, s)
}

func (a *allotted) TeamRemoved(ctx context.Context, team teamkey.Key) error {
	if err := a.Enforcer.TeamRemoved(ctx, team); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.teams, team)
	return nil
}

// team is the part read when team's limits were last put in force.
func (a *allotted) team(team teamkey.Key) teamslice.Team {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.teams[team]
}

// workerLifecycle takes the settings no slice carries. Nothing on a worker
// unloads a VM or lets a controller sleep, so a document that sets either,
// to any value, is refused: taking it would say it is in force here.
func workerLifecycle(_ context.Context, s workercheck.Settings) error {
	var set []string
	if s.VMUnloadSeconds != nil {
		set = append(set, "vm_unload_seconds")
	}
	if s.ControllerSleep != nil {
		set = append(set, "controller_sleep")
	}
	if len(set) != 0 {
		return fmt.Errorf("the settings set %s, which nothing on this machine puts in force", strings.Join(set, " and "))
	}
	return nil
}

// workerExportBudgets bound an export's stream as the controller's end
// does.
var workerExportBudgets = linkwire.ExportBudgets{Header: 10 * time.Minute, Idle: time.Minute, Answer: 10 * time.Minute}

// workerConnect makes and serves one connection to a team's controller
// under the enrolment this machine has when it dials, so a certificate
// the fleet service renewed is the one presented.
func workerConnect(dir string, sessions *fleetsession.Sessions, kept *keptApart, streams teamend.Streams) fleetsession.Connect {
	return func(ctx context.Context, target workercheck.DialTarget, d *fleetsession.Dialed) error {
		key, joined, _, err := fleetlink.Enrolment(dir, time.Now())
		if err != nil {
			return err
		}
		// No link opens to an address the VMs can still reach.
		if target, err = kept.dialing(ctx, target); err != nil {
			return err
		}
		err = teamend.Serve(ctx, teamend.Conn{
			Target: target, Key: key, Certificate: joined.MachineCertificate, HostKey: d.HostKey,
			Open: func(certificate string, shut func()) (*workercheck.Link, error) {
				return d.Open(certificate, time.Now(), shut)
			},
			Closed: sessions.CloseLink,
			Guard: func(l *workercheck.Link) (hostlink.Guard, error) {
				guard, guardErr := sessions.Guard(l)
				if guardErr != nil {
					return nil, guardErr
				}
				return guard, nil
			},
			Streams: streams,
		})
		var refused *hostlink.Refused
		if errors.As(err, &refused) {
			return &fleetsession.Refused{Reason: refused.Reason}
		}
		return err
	}
}

// keptApart is the addresses no VM of this machine reaches: the fleet
// service's and those of each controller this process dialed. set takes
// the whole of them, one call at a time ((*vm.TeamTaps).SetAddresses).
// None is given up: a connection that ended retires no address, and
// nothing here says that one is retired.
type keptApart struct {
	set     func(ctx context.Context, addrs []netip.Addr) error
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)

	mu sync.Mutex
	// taken is the set the last call that succeeded took, in order.
	taken []netip.Addr
	// owed says a call failed since: the next one is made whatever it
	// would set.
	owed bool
}

// cover has set take addrs with all it took before, unless it took
// exactly that already and no call failed since.
func (k *keptApart) cover(ctx context.Context, addrs []netip.Addr) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	all := slices.Concat(k.taken, addrs)
	slices.SortFunc(all, func(x, y netip.Addr) int { return x.Compare(y) })
	all = slices.Compact(all)
	if !k.owed && k.taken != nil && slices.Equal(all, k.taken) {
		return nil
	}
	if err := k.set(ctx, all); err != nil {
		k.owed = true
		return err
	}
	k.taken, k.owed = all, false
	return nil
}

// starting keeps the VMs off the fleet service and off the controller of
// every order this machine holds, in one call, before any VM runs. One
// controller that cannot be resolved fails it with nothing set.
func (k *keptApart) starting(ctx context.Context, service []netip.Addr, targets []workercheck.DialTarget) error {
	all := slices.Clone(service)
	for _, target := range targets {
		host, _, err := net.SplitHostPort(target.Address)
		if err != nil {
			return fmt.Errorf("host serve: the address of team %s's controller: %w", target.Team, err)
		}
		found, err := k.resolve(ctx, host)
		if err != nil || len(found) == 0 {
			return fmt.Errorf("host serve: resolve team %s's controller, which the VMs must not reach: %w", target.Team, errors.Join(err, errors.New("it has no address")))
		}
		all = append(all, found...)
	}
	if err := k.cover(ctx, all); err != nil {
		return fmt.Errorf("host serve: keep the VMs off the fleet service and the controllers: %w", err)
	}
	return nil
}

// dialing keeps the VMs off the controller at target before this machine
// dials it, and returns target with the one address to dial, which is
// among those the VMs are kept off: the name is not resolved again.
func (k *keptApart) dialing(ctx context.Context, target workercheck.DialTarget) (workercheck.DialTarget, error) {
	host, port, err := net.SplitHostPort(target.Address)
	if err != nil {
		return target, fmt.Errorf("host serve: the address of team %s's controller: %w", target.Team, err)
	}
	found, err := k.resolve(ctx, host)
	if err != nil || len(found) == 0 {
		return target, fmt.Errorf("host serve: resolve team %s's controller, which the VMs must not reach: %w", target.Team, errors.Join(err, errors.New("it has no address")))
	}
	if err = k.cover(ctx, found); err != nil {
		return target, fmt.Errorf("host serve: keep the VMs off team %s's controller: %w", target.Team, err)
	}
	target.Address = net.JoinHostPort(found[0].Unmap().String(), port)
	return target, nil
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
	pushed := egress.NewPushed()
	proxy := egress.New(engine, pushed, noTimeline{})
	taps, err := engine.TeamTaps()
	if err != nil {
		return err
	}
	apart := &keptApart{
		set: func(setting context.Context, addrs []netip.Addr) error {
			return taps.SetAddresses(setting, proxy, addrs)
		},
		resolve: func(resolving context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(resolving, "ip", host)
		},
	}
	if err = fleetlink.ClearStarting(dir); err != nil {
		return err
	}

	manager := teamslice.New(teamslice.Systemd{})
	// Neither a CPU quota nor a memory cap is set: nothing here guards a
	// cap. No entry of a removed team's folder has a receipt here, so all
	// of it is kept in the folder's quarantine.
	enforcer := &allotted{teams: map[teamkey.Key]teamslice.Team{}}
	enforcer.Enforcer = &workercheck.SliceEnforcer{
		Manager: manager, DataDir: dir, Base: *parts.Slices, Team: enforcer.team,
		Receipt:   func(teamkey.Key, string) bool { return false },
		Lifecycle: workerLifecycle,
	}
	fence, err := workercheck.NewFence(workercheck.DefaultFenceTimes, manager, taps)
	if err != nil {
		return err
	}
	opts.VMs = func(counting context.Context) (int, error) { return workerVMs(counting, dir, engine.List) }
	opts.Released = func() error { return workerNeverHeld(dir) }
	// A machine that cannot put in force what it stored settles first,
	// with the group still frozen: it serves its fleet link alone and
	// takes only limits and settings until they are in force.
	// The machine's accounts are opened over the records each start
	// loaded, before that start puts any team's limits in force: a team's
	// slice is weighed from them and from nothing else.
	staged := func() ([]fleetsession.Staged, error) {
		claims, claimErr := disks.Claims()
		if claimErr != nil {
			return nil, claimErr
		}
		sessions := make([]fleetsession.Staged, 0, len(claims))
		for _, c := range claims {
			sessions = append(sessions, fleetsession.Staged{Team: c.Team, Session: c.Run})
		}
		return sessions, nil
	}
	var accounts *fleetsession.Accounts
	loaded := func(records func() []workercheck.Resident) error {
		opened, openErr := fleetsession.OpenAccounts(fleetsession.AccountParts{
			Path: filepath.Join(dir, "host", "attempts.json"), Project: parts.Project, Basis: parts.Basis, Share: parts.Share,
			Census: fleetsession.CensusOf(records, engine.List, staged),
		})
		if openErr != nil {
			return openErr
		}
		accounts = opened
		enforcer.use(opened.Team)
		return nil
	}
	sessions, err := fleetsession.StartSettled(ctx, dir, enforcer, time.Now, loaded, opts)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	sessions.BindFence(fence)
	// Every team with a VM here is held, in its own slice, while the
	// group above them is still frozen as host serve began. Only then is
	// the group let run: each team stays held until its own controller
	// thaws it.
	if err = sessions.Recover(ctx); err != nil {
		return fmt.Errorf("host serve: hold the VMs this machine already has: %w", err)
	}
	// Still frozen: no VM runs before it is kept off the fleet service and
	// off every controller this machine holds an order for, and a start
	// that cannot do that leaves the group frozen.
	if err = apart.starting(ctx, service, sessions.HeldTargets()); err != nil {
		return err
	}
	if _, err = proxy.Prepare(ctx); err != nil {
		return fmt.Errorf("host serve: start the egress proxy: %w", err)
	}
	defer func() { err = errors.Join(err, proxy.Close()) }()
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
	residents.BindAccounts(accounts)
	residents.BindClaims(staged)
	// What a stop of this service left admitted and not known to be up is
	// settled from the VMs as they are, before any controller is served.
	if err = residents.SettleAccounts(ctx, engine.List); err != nil {
		return fmt.Errorf("host serve: settle what this machine's accounts left open: %w", err)
	}
	residents.BindStages(filepath.Join(dir, "host", "staged"), func(reading context.Context, b hostvm.Binding) error {
		if size, digest, alone := fleetsession.StateOnlyOf(reading); alone {
			return disks.StateStaged(b, size, digest)
		}
		_, boundErr := disks.Bound(reading, b)
		return boundErr
	})
	// The sockets of the VMs this machine already has listen again before
	// any link opens. One that cannot stops no other VM's.
	listeners := residents.Listeners(teamRoot)
	if reattachErr := listeners.Reattach(ctx); reattachErr != nil {
		slog.Warn("host serve: some VMs' sockets do not listen again", "error", reattachErr)
	}
	teams.BindStreams(listeners)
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
	connect := workerConnect(dir, sessions, apart, teamend.Streams{
		Residents: residents,
		Stage: &teamend.Stage{
			Sessions: sessions, Disks: disks, Scratch: staging, Turn: residents.Staged,
			Packs: func(team teamkey.Key) (*hoststage.Stager, error) {
				staged, stageErr := sharedhost.StageDir(dir, team)
				if stageErr != nil {
					return nil, stageErr
				}
				return &hoststage.Stager{Dir: staged}, nil
			},
		},
		Export:   &teamend.Export{Source: exports, Budgets: workerExportBudgets},
		Admitted: residents.Admitted,
		Vsock:    engine.VsockPath,
	})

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
