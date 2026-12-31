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

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/fleetsession"
	"github.com/cloudfield-ai/cloudfield/internal/hostfreeze"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/teamend"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/server"
	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workerdisks"
	"github.com/cloudfield-ai/cloudfield/internal/workerinventory"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
	"github.com/cloudfield-ai/cloudfield/internal/workerstart"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
)

// workerParts supplies the session path for a shared or single-team worker.
type workerParts struct {
	shared *sharedStartup
	// Slices is the operator's values for this machine's team slices.
	Slices *teamslice.Settings
	// Basis is the machine's figures and their revision, Share the part of
	// the machine verified for a team against a revision of them, and
	// Project how a team's sessions count for a placement and for its
	// weight. The machine's accounts are kept with them: a team with no
	// share, or one of another revision, is held to nothing and gets no VM.
	// A finished agent can still hold a reservation until its controller
	// releases it. Project must distinguish that hold from an awake session.
	Basis   func() (fleetsession.Basis, error)
	Share   func(team teamkey.Key) (fleetsession.Share, bool, error)
	Project fleetsession.Projection
	// Addresses is every address no VM of this machine may reach, whole
	// and from what the fleet verified: each machine of the cell, and each
	// service and controller of every team, those being retired too. The
	// orders this machine holds do not name them all, so a machine with
	// no such set lets no VM run.
	Addresses func() ([]netip.Addr, error)
	// Inventory carries this machine's inventory to the fleet service.
	Inventory interface {
		workerinventory.Exchange
		HeldSnapshot(context.Context, fleetlink.HeldWorker, func(context.Context) ([]fleetlink.HeldRecord, error)) error
	}
	// StateName and StateTarget are the one directory every session's
	// state disk holds: the name a controller gives it, and where it
	// appears in the VM.
	StateName, StateTarget string
	// Own is set on a machine that belongs to one team: its fleet service
	// is that team's server, which is asked again soon after it refused.
	Own bool
	// FrozenRelease enables release against a parked image on a shared worker.
	FrozenRelease bool
	// ProgramTarget enables staged environments on a shared worker.
	// Only the worker sets the mount point in the guest.
	ProgramTarget string
	// SandboxImage enables isolated member editors and Assistants on a shared worker.
	SandboxImage string
	// BrowserImage is vm.Config's. Without it no session here has a browser.
	BrowserImage string
	// Images are fetched and built ahead of the first session that asks for
	// one, which would otherwise wait for it.
	Images []string
	// Fetched, when set, is told why one of Images is not here yet, and nil
	// once all are.
	Fetched func(error)
}

func (p workerParts) check() error {
	var missing []string
	if p.Slices == nil || p.Basis == nil || p.Share == nil || p.Project == nil {
		missing = append(missing, "the operator's values for a team's slice and its part of this machine")
	}
	if p.Addresses == nil {
		missing = append(missing, "the addresses its VMs must not reach")
	}
	if p.Inventory == nil {
		missing = append(missing, "where the fleet service takes its inventory")
	}
	if p.StateName == "" || !filepath.IsAbs(p.StateTarget) {
		missing = append(missing, "the directory a session's state disk holds")
	}
	if len(missing) != 0 {
		return fmt.Errorf("host serve: %s=1 makes this machine create session VMs, but it still needs %s. Unset it to test and report this machine only", workerSessionsEnv, strings.Join(missing, ", "))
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
func workerConnect(dir string, sessions *fleetsession.Sessions, kept *workerstart.Apart, streams teamend.Streams) fleetsession.Connect {
	return func(ctx context.Context, target workercheck.DialTarget, d *fleetsession.Dialed) error {
		key, joined, _, err := fleetlink.Enrolment(dir, time.Now())
		if err != nil {
			return err
		}
		// No link opens to an address the VMs can still reach.
		if target.Address, err = kept.Dialing(ctx, workerstart.Controller{Team: target.Team, Address: target.Address}); err != nil {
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
	var expected *fleetsession.Basis
	if parts.shared != nil {
		if !parts.shared.matches(joined) {
			return errors.New("host serve: shared worker enrolment changed during startup")
		}
		expected = &parts.shared.basis
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("host serve: find this binary for session VMs: %w", err)
	}
	ledger, measure, _, err := hostMachine(dir)
	if err != nil {
		return err
	}
	images, err := vmimage.Open(imagesDir(dir), server.DefaultVMKernel, nil, ledger)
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
		CheckoutDisks: disks, BrowserImage: parts.BrowserImage,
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
	apart, err := workerstart.OpenApart(filepath.Join(dir, "host", "kept-apart.json"),
		func(setting context.Context, addrs []netip.Addr) error {
			return taps.SetAddresses(setting, proxy, addrs)
		},
		func(resolving context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(resolving, "ip", host)
		})
	if err != nil {
		return err
	}
	if err = fleetlink.ClearStarting(dir); err != nil {
		return err
	}

	manager := teamslice.New(teamslice.Systemd{})
	// Neither a CPU quota nor a memory cap is set: nothing here guards a
	// cap. No entry of a removed team's folder has a receipt here, so all
	// of it is kept in the folder's quarantine.
	base := *parts.Slices
	enforcer := &allotted{teams: map[teamkey.Key]teamslice.Team{}}
	enforcer.Enforcer = &workercheck.SliceEnforcer{
		Manager: manager, DataDir: dir, Base: base, Team: enforcer.team,
		Receipt:   func(teamkey.Key, string) bool { return false },
		Lifecycle: workerLifecycle,
	}
	times := workercheck.DefaultFenceTimes
	if parts.Own {
		times.HardAfter = ownHardFreeze
	}
	fence, err := workercheck.NewFence(times, manager, taps)
	if err != nil {
		return err
	}
	opts.VMs = func(counting context.Context) (int, error) { return workerVMs(counting, dir, engine.ListForCensus) }
	opts.Released = func() error { return workerNeverHeld(dir) }
	if parts.Own {
		// The one server of the machine releases each VM itself, or
		// removes the machine: an empty one is drained.
		opts.Released = func() error { return nil }
	}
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
			Census: fleetsession.CensusOf(records, engine.ListForCensus, staged),
		})
		if openErr != nil {
			return openErr
		}
		accounts = opened
		enforcer.use(opened.Team)
		return nil
	}
	sessions, err := fleetsession.StartSettled(ctx, dir, enforcer, time.Now, loaded, opts, expected)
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
	// A start that cannot keep every VM off the fleet service and off
	// every controller this machine holds an order for, or kept a VM off
	// before, leaves the group frozen.
	prepared := false
	defer func() {
		if prepared {
			err = errors.Join(err, proxy.Close())
		}
	}()
	err = workerstart.Thaw(ctx, sessions.Recover,
		func(covering context.Context) error {
			held := sessions.HeldTargets()
			controllers := make([]workerstart.Controller, 0, len(held))
			for _, target := range held {
				controllers = append(controllers, workerstart.Controller{Team: target.Team, Address: target.Address})
			}
			return apart.Starting(covering, parts.Addresses, service, controllers)
		},
		func(preparing context.Context) error {
			_, prepareErr := proxy.Prepare(preparing)
			prepared = prepareErr == nil
			return prepareErr
		}, func(lifting context.Context) error {
			if parts.shared != nil {
				if checkErr := parts.checkSharedStart(lifting, dir, images, sessions); checkErr != nil {
					return checkErr
				}
			}
			return freezer.Lift(lifting)
		})
	if err != nil {
		sessions.Close()
		return err
	}
	teams := hostvm.NewTeams(engine, pushedEgress{pushed}, nil, measure, dir, sessions.Team,
		func(key string) (func(), error) { return fleetlink.Admit(dir, key) })
	defer func() { err = errors.Join(err, teams.Close()) }()
	defer sessions.Close()
	teams.BindDisks(disks)
	if !parts.Own && parts.SandboxImage != "" {
		if err = teams.BindWorkerSandboxes(parts.SandboxImage, disks.Draft); err != nil {
			return err
		}
	}
	if !parts.Own && parts.ProgramTarget != "" {
		if err = teams.BindWorkerEnvironment(parts.ProgramTarget, disks.Environment); err != nil {
			return err
		}
	}
	residents := sessions.Residents(teams)
	kept, err := workerrelease.OpenRemovals(filepath.Join(dir, "host", "releases"))
	if err != nil {
		return err
	}
	residents.BindRemovals(kept)
	residents.BindClaims(staged)
	if parts.Own {
		residents.BindAccounts(accounts)
		residents.DiscardUnstarted()
		teams.BindStateDirs()
		teams.BindEnvironments()
	} else {
		residents.BindSharedAccounts(accounts, base)
	}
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
	held := fleetsession.HeldParts{
		Frozen:           fence.Frozen,
		QuarantineVM:     teams.Quarantine,
		QuarantineMoved:  teams.QuarantineMoved,
		Untouched:        func(err error) bool { return errors.Is(err, hostvm.ErrQuarantineRefused) },
		QuarantineDisks:  disks.Quarantine,
		FinishQuarantine: teams.FinishQuarantine,
		Accounts:         accounts,
		AuditPath:        filepath.Join(dir, "host", "retired-held.jsonl"),
	}
	opts.RetireHeldVM, err = sessions.RetireHeldVM(held)
	if err != nil {
		return fmt.Errorf("host serve: prepare to retire held VMs: %w", err)
	}
	opts.ReportHeld = func(reporting context.Context, worker fleetlink.HeldWorker) error {
		return parts.Inventory.HeldSnapshot(reporting, worker, func(capture context.Context) ([]fleetlink.HeldRecord, error) {
			return sessions.HeldRecords(capture, teams, accounts)
		})
	}
	exporting, staging, err := workerScratch(dir)
	if err != nil {
		return err
	}
	exports, err := residents.Exports(disks, exporting)
	if err != nil {
		return err
	}
	if !parts.Own && parts.FrozenRelease {
		exports.BindFrozenRelease()
	}
	sender, err := sessions.Inventory(parts.Inventory)
	if err != nil {
		return err
	}
	opts.Observer, err = workerObserver(joined.WorkerID, dir, sessions, residents, engine, manager)
	if err != nil {
		return fmt.Errorf("host serve: worker measurements: %w", err)
	}
	stage := &teamend.Stage{
		Sessions: sessions, Disks: disks, Scratch: staging, Turn: residents.Staged, Blocks: parts.Own,
		Room: func(n uint64, what string) (func(), error) { return ledger.Book(disk.Growth, n, what) },
		Packs: func(team teamkey.Key) (*hoststage.Stager, error) {
			staged, stageErr := sharedhost.StageDir(dir, team)
			if stageErr != nil {
				return nil, stageErr
			}
			return &hoststage.Stager{Dir: staged}, nil
		},
	}
	if !parts.Own && parts.ProgramTarget != "" {
		stage.Environment = disks.StageEnvironment
	}
	if !parts.Own && parts.SandboxImage != "" {
		stage.Draft = disks.StageDraft
	}
	connect := workerConnect(dir, sessions, apart, teamend.Streams{
		Residents: residents,
		Stage:     stage,
		Export:    &teamend.Export{Source: exports, Budgets: workerExportBudgets, Blocks: parts.Own},
		Admitted:  residents.Admitted,
		Made:      residents.Made,
		Vsock:     engine.VsockPath,
	})

	refused, feed := fleetsession.RefusedRetry, freezer.Feed
	if parts.Own {
		refused, feed = ownRefusedRetry, freezer.FeedLifted
	}
	return serveWithWorkerFence(ctx, sessions.KeepFence, feed, func(serving context.Context) error {
		defer parts.startJobs(serving, engine,
			func(ctx context.Context) { copyEnvironments(ctx, dir, joined, images) },
			residents.EndAttempts,
			func(ctx context.Context) { sessions.KeepLinks(ctx, connect, refused) },
			func(ctx context.Context) { sendInventory(ctx, dir, sender) },
			func(ctx context.Context) { fetchImages(ctx, images, parts.Images, parts.Fetched) },
		)()
		link := sessions.Options(opts)
		link.DenyListPending = beforeWorkerLinks(link.DenyListPending, func() error {
			return sessions.FinishHeldVMs(serving, held, time.Now())
		})
		return fleetlink.Serve(serving, dir, link)
	})
}

func (parts workerParts) startJobs(ctx context.Context, engine *vm.Host, copyEnvs func(context.Context), jobs ...func(context.Context)) func() {
	background, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	// Remote controllers learn about agent exits from the worker's VM list.
	running.Go(func() { engine.WatchExits(background) })
	if parts.Own {
		running.Go(func() { copyEnvs(background) })
	}
	for _, job := range jobs {
		running.Go(func() { job(background) })
	}
	return func() {
		cancel()
		running.Wait()
	}
}

const workerResourcesEnv = "CLOUDFIELD_WORKER_RESOURCES"

func workerObserver(id, dir string, sessions *fleetsession.Sessions, residents *fleetsession.Residents, engine *vm.Host, manager *teamslice.Manager) (fleetlink.Observer, error) {
	if !workerSessions() || os.Getenv(workerResourcesEnv) != "1" {
		return nil, nil
	}
	store := fleetlink.VMStore(dir)
	return workersample.New(id, workersample.Sources{
		Inventory:     residents.SampleInventory(engine.SessionMeters),
		AssignedTeams: sessions.SampleTeams,
		Slice:         workersample.SliceOf(manager),
		Disk:          workersample.DiskOf(dir),
		Machine:       workersample.Machine("/proc", store),
		Reserve:       workersample.ReserveOf("/sys/fs/cgroup", dir, store),
	})
}

// The first settled deny list is the first point at which the fleet
// link holds the placement keys and controller links are still closed.
// Later list changes must not retry an interrupted quarantine.
func beforeWorkerLinks(pending func(bool), finish func() error) func(bool) {
	once := sync.OnceFunc(func() {
		if err := finish(); err != nil {
			slog.Warn("host serve: some held VM retirements remain unfinished", "error", err)
		}
	})
	return func(waiting bool) {
		if !waiting {
			once()
		}
		pending(waiting)
	}
}

// A failed feed starts a freeze of the parent group. Only startup can
// lift it again, so stop reporting and let the service restart.
func serveWithWorkerFence(ctx context.Context, keep func(context.Context, func()), feed func() error, serve func(context.Context) error) error {
	serving, stop := context.WithCancel(ctx)
	var running sync.WaitGroup
	var feedErr error
	running.Go(func() {
		keep(serving, func() {
			if serving.Err() != nil {
				return
			}
			if feedErr = feed(); feedErr != nil {
				stop()
			}
		})
	})
	err := serve(serving)
	stop()
	running.Wait()
	return errors.Join(err, feedErr)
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

// imageRetry is how long after a failure an image is asked for again.
const imageRetry = time.Minute

// fetchImages has the image store hold each of refs, one after another, and
// tells fetched how it goes.
func fetchImages(ctx context.Context, images *vmimage.Store, refs []string, fetched func(error)) {
	if fetched == nil {
		fetched = func(error) {}
	}
	for _, ref := range refs {
		for {
			_, err := images.BaseDisk(ctx, ref)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			slog.Warn("host serve: a session image is not here yet", "image", ref, "error", err)
			fetched(fmt.Errorf("fetch the session image %s: %w", ref, err))
			select {
			case <-ctx.Done():
				return
			case <-time.After(imageRetry):
			}
		}
	}
	fetched(nil)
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
