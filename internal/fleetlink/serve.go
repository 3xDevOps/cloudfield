package fleetlink

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostprobe"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// A worker reports when it starts, at each change of state and every
// reportInterval. After the service denies it, it waits deniedInterval. A
// round trip inside the limit is measured again every rttInterval.
var (
	reportInterval = 15 * time.Second
	deniedInterval = 5 * time.Minute
	rttInterval    = 5 * time.Minute
)

// Check takes one signed document of this worker's operator and cell with
// the keys that may have signed it now. It checks the envelope under
// those keys, applies it durably, and answers a document it has already
// applied as it did the first time.
type Check func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error

// Options is what Serve reads of the machine it runs on.
type Options struct {
	Machine Machine
	// Dialer, when set, is Endpoint.Dialer of the service this machine
	// joined.
	Dialer Dialer
	// VMs counts the session VMs on this machine.
	VMs func(ctx context.Context) (int, error)
	// Released is nil when this machine can show that every VM it was
	// given left because its controller released it. Until then a drain
	// with no VM left is not over.
	Released func() error
	// ApplyPolicy takes each limits and settings document, with the limits
	// keys in force. ApplyAssignment takes each serve order, with the
	// identity keys. RemoveTeam takes each machine order to remove a team,
	// once a placement key's signature on it held and it names this
	// worker, with the placement keys. A reply is acknowledged only when
	// every one of them returned nil; a document with no Check is not
	// applied.
	ApplyPolicy     Check
	ApplyAssignment Check
	RemoveTeam      Check
	// RetireHeldVM, when set, takes each machine order to retire one VM
	// this machine holds (RetireHeldVMOrder), under the conditions of
	// RemoveTeam. It checks the order's dates and everything the order
	// claims of the team, the VM and the controller: this package checks
	// only that the order is whole and names this worker. With none, such
	// an order is refused and nothing of it is kept.
	RetireHeldVM Check
	// ReportHeld sends a fresh observation just before a worker report.
	// A failed observation must not stop the report or acknowledge an order.
	ReportHeld func(context.Context, HeldWorker) error
	// ApplyDenyList, when set, takes each deny list newer than the one
	// this worker holds, once the worker checked it and wrote it to disk,
	// with the identity keys. It takes the list held again at each start.
	// No reply is acknowledged until it returned nil for the list held.
	ApplyDenyList Check
	// StaleLimits, when set, names the teams this worker serves under
	// limits that are out of date. They go into each report and change
	// nothing else.
	StaleLimits func(now time.Time) []string
	// Preparing, when set, is why this machine does not hold its settings'
	// session image yet, and nil once it does. Until then a machine that
	// passed every check is still testing.
	Preparing func() error
	// Capacity is the machine's CPU count, memory and data disk.
	Capacity func() (cores int, memoryBytes, diskBytes uint64)
	// Observer enables a separate subscription for resource readings.
	// A nil Observer leaves the subscription off.
	Observer Observer
	// Keys, when set, holds the identity and placement keys this Serve
	// trusts for as long as it runs.
	Keys *LiveKeys
	// LocalReady, when set, is told whether this machine may take a new
	// session VM, and is not told before that changes: false until this
	// Serve signs a ready report, on the build and the drain mark it read
	// for that report, and false again once a check fails, a drain is
	// seen or Serve returns. No answer from the fleet service changes it,
	// but an HTTP 403 does, and a reply this machine stopped at before
	// its orders or with a drain order it could not mark: from either it
	// is false until this machine reads a reply to the end, also in a
	// Serve started in between. A drain that begins between two reports
	// is Admit's to refuse.
	LocalReady func(ready bool)
	// DenyListPending, when set, is told whether a link may be opened
	// under the deny list this worker holds, and is not told before that
	// changes: true before Keys holds any key, before a reply that
	// carries another list than the one held does anything, and when
	// Serve returns. It is false only once the list held is on disk and
	// ApplyDenyList returned nil for it, or no list is held.
	//
	// It says only whether a link may be opened now. True is not a newer
	// list: Serve returning is none, and a service that cannot be reached
	// changes nothing here. What an open link may do while a list is
	// applied is ApplyDenyList's to hold.
	//
	// Serve calls both from its own goroutine and waits for each.
	DenyListPending func(pending bool)
}

type worker struct {
	dataDir string
	joined  *Joined
	key     ed25519.PrivateKey
	client  *http.Client
	opts    Options

	rtt       time.Duration
	rttPassed time.Time
	denied    bool
	// acceptedAt is when the fleet service last took a report.
	acceptedAt time.Time
	// denyListOwed is true while Options.ApplyDenyList has not taken the
	// deny list this worker holds.
	denyListOwed bool
	// denyListUnsaved is true from a write that did not put the deny list
	// this worker holds on disk until one that does.
	denyListUnsaved bool
	// ready and pending are what Options.LocalReady and
	// Options.DenyListPending were last told.
	ready, pending bool
	// unfinished is true while a reply is applied, and after one that
	// stopped before its orders or held a drain order, in its dates, that
	// could not be marked.
	unfinished bool
}

func (w *worker) setReady(ready bool) {
	if w.ready != ready && w.opts.LocalReady != nil {
		w.opts.LocalReady(ready)
	}
	w.ready = ready
}

func (w *worker) setPending(pending bool) {
	if w.pending != pending && w.opts.DenyListPending != nil {
		w.opts.DenyListPending(pending)
	}
	w.pending = pending
}

// settleDenyList lets links open again when the deny list this worker
// holds is on disk and what takes deny lists took it.
func (w *worker) settleDenyList() {
	if w.joined.DenyListEnvelope == "" || (!w.denyListUnsaved && !w.denyListOwed && w.opts.ApplyDenyList != nil) {
		w.setPending(false)
	}
}

// Serve tests this machine, reports it to the fleet service it joined and
// takes the service's orders, until ctx ends.
func Serve(ctx context.Context, dataDir string, opts Options) error {
	// One process at a time takes orders: what an order id is tied to is
	// read once and written from memory.
	lock, err := os.OpenFile(lockPath(dataDir), os.O_CREATE|os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: no %s", ErrNotJoined, joinedPath(dataDir))
	}
	if err != nil {
		return err
	}
	defer lock.Close() //nolint:errcheck // held for the lock only
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another process serves this machine to its fleet and holds %s: %w", lockPath(dataDir), err)
	}
	joined, err := ReadJoined(dataDir)
	if err != nil {
		return err
	}
	joined.Dialer = opts.Dialer
	client, err := joined.Client()
	if err != nil {
		return err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return err
	}
	w := &worker{dataDir: dataDir, joined: joined, key: key, client: client, opts: opts}
	if last, statusErr := ReadStatus(dataDir); statusErr == nil {
		w.acceptedAt = last.AcceptedAt
	}
	w.setPending(true)
	if opts.Keys != nil {
		opts.Keys.hold(&joined.trust)
		defer opts.Keys.held.Store(nil)
	}
	defer w.setPending(true)
	defer w.setReady(false)
	w.denyListOwed = opts.ApplyDenyList != nil && joined.DenyListEnvelope != ""
	if err = w.applyDenyList(ctx, time.Now()); err != nil {
		slog.Warn("fleet deny list: not applied at start", "error", err)
	}
	w.settleDenyList()
	if opts.Observer != nil {
		// Stop the reader before another process can take the fleet lock.
		streamCtx, cancel := context.WithCancel(ctx)
		var reader sync.WaitGroup
		reader.Go(func() {
			if err := ServeResources(streamCtx, dataDir, opts.Observer); err != nil {
				slog.Warn("fleet resources: could not subscribe", "error", err)
			}
		})
		defer func() {
			cancel()
			reader.Wait()
		}()
	}
	state := Status{State: fleet.StateTesting}
	for ctx.Err() == nil {
		started := time.Now()
		drainStarted, err := w.report(ctx, &state)
		if err != nil {
			return err
		}
		next := w.assess(ctx)
		// A denied worker waits before it reports anything, a change of
		// state included.
		if w.denied || (!drainStarted && next.State == state.State && next.Reason == state.Reason && next.OrderID == state.OrderID) {
			if !w.waitForReport(ctx, started) {
				return nil
			}
			// A report says what is true when it is signed: a drain may
			// have begun or ended, or a check failed, during the wait.
			next = w.assess(ctx)
		}
		state = next
	}
	return nil
}

func (w *worker) waitForReport(ctx context.Context, started time.Time) bool {
	// Count the held snapshot and reply against this interval. A denial
	// starts its own full wait, even on a single host's link.
	wait := reportInterval - time.Since(started)
	if w.denied {
		wait = reportInterval
		if w.opts.Dialer == nil {
			wait = deniedInterval
		}
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return ctx.Err() == nil
	}
}

// WithCensusTimeout limits a local VM count to one reporting interval.
func WithCensusTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, reportInterval)
}

func (w *worker) countVMs(ctx context.Context) (int, error) {
	ctx, cancel := WithCensusTimeout(ctx)
	defer cancel()
	n, err := w.opts.VMs(ctx)
	if err == nil {
		err = ctx.Err()
	}
	return n, err
}

// draining is the state of a machine that is marked as draining, and nil
// for one that is not. It reads this machine's own files only.
func (w *worker) draining(ctx context.Context) *Status {
	drain, err := ReadDrain(w.dataDir)
	if err == nil && drain == nil {
		return nil
	}
	// Counted after the mark is read: a VM let start before the drain
	// began is counted, and none is let start after.
	vms, countErr := w.countVMs(ctx)
	if err != nil {
		// A mark that cannot be read may be a drain: take no new work.
		return &Status{State: fleet.StateDraining, Reason: fleet.ReasonSessionsActive, VMs: vms,
			Failures: []Failure{{Code: fleet.ReasonSessionsActive, Detail: fmt.Sprintf("cannot tell whether this machine is draining: %v", err)}}}
	}
	s := &Status{State: fleet.StateDraining, Reason: fleet.ReasonSessionsActive, VMs: vms, OrderID: drain.OrderID}
	switch {
	case countErr != nil:
		s.Failures = []Failure{{Code: fleet.ReasonSessionsActive, Detail: fmt.Sprintf("cannot count this machine's session VMs: %v", countErr)}}
	case vms > 0:
	default:
		if err = w.opts.Released(); err != nil {
			s.Reason = fleet.ReasonReceiptMissing
			s.Failures = []Failure{{Code: fleet.ReasonReceiptMissing, Detail: err.Error()}}
			break
		}
		s.State, s.Reason = fleet.StateDrained, ""
	}
	return s
}

// assess is the state this machine is in now: draining once it is marked,
// and otherwise ready or refused by its self-test.
func (w *worker) assess(ctx context.Context) Status {
	if s := w.draining(ctx); s != nil {
		return *s
	}
	vms, countErr := w.countVMs(ctx)
	_, failures := w.opts.Machine.Local(w.joined.Settings)
	if countErr != nil {
		failures = append(failures, Failure{Code: fleet.ReasonKVM, Detail: fmt.Sprintf("cannot count this machine's session VMs: %v", countErr)})
	}
	if len(failures) == 0 && time.Since(w.rttPassed) >= rttInterval {
		rtt, failure := w.opts.Machine.RoundTrip(ctx, w.joined.Settings)
		w.rtt = rtt
		if failure != nil {
			failures = append(failures, *failure)
		} else {
			w.rttPassed = time.Now()
		}
	}
	s := Status{State: fleet.StateReady, Failures: failures, MaxRTTMicros: w.rtt.Microseconds(), VMs: vms}
	if len(failures) > 0 {
		s.State, s.Reason = fleet.StateRefused, failures[0].Code
	} else if w.opts.Preparing != nil {
		if err := w.opts.Preparing(); err != nil {
			s.State, s.Reason = fleet.StateTesting, fleet.ReasonSessionImage
			s.Failures = []Failure{{Code: fleet.ReasonSessionImage, Detail: err.Error()}}
		}
	}
	return s
}

// report sends s and applies the reply. It says whether the reply started
// a drain, which is then reported at once. Only a failure to
// write this machine's own files is an error: a service that refuses or
// cannot be reached is tried again. A reply that does not decode, or is
// longer than a reply may be, is a report the service took and a reply
// this machine did not apply.
func (w *worker) report(ctx context.Context, s *Status) (drainStarted bool, err error) {
	j := w.joined
	if s.State != fleet.StateReady {
		w.setReady(false)
	}
	// The sequence is written before it is used, so a restart never signs
	// one twice. So is that this report's outcome is not known: a start
	// that finds it so takes no new VM until a reply is read to the end.
	unsettled := j.Unsettled
	j.Unsettled = true
	j.Seq++
	if err = j.save(w.dataDir); err != nil {
		return false, err
	}
	// What was just written holds every key and floor this worker has,
	// and the deny list of the reply they came with: a list that reply
	// left owed is handed on before its keys are answered with. So is a
	// list no earlier write put on disk, with no reply to wait for.
	k := w.opts.Keys
	rekeyed := k != nil && !k.holds(&j.trust)
	if rekeyed || w.denyListUnsaved {
		w.denyListUnsaved = false
		if owed := w.applyDenyList(ctx, time.Now()); owed != nil {
			slog.Warn("fleet deny list: not applied once it was on disk", "error", owed)
		}
		if rekeyed {
			k.hold(&j.trust)
		}
		w.settleDenyList()
	}
	// The digest a report carries is read for it, and held to the fleet's
	// build as the self-test held its own read: a report never says ready
	// with a digest that did not pass.
	build, failure := w.opts.Machine.build(j.Settings)
	if failure != nil && s.State == fleet.StateReady {
		*s = Status{State: fleet.StateRefused, Reason: fleet.ReasonBuild, Failures: []Failure{*failure}, MaxRTTMicros: s.MaxRTTMicros, VMs: s.VMs}
		w.setReady(false)
	}
	cores, memory, disk := w.opts.Capacity()
	var stale []string
	if w.opts.StaleLimits != nil {
		stale = slices.Compact(slices.Sorted(slices.Values(w.opts.StaleLimits(time.Now()))))
	}
	if w.opts.ReportHeld != nil && j.AckSeq != 0 && !unsettled && !w.pending {
		worker := HeldWorker{Operator: j.Operator, CellID: j.CellID, WorkerID: j.WorkerID, MachineCertificate: j.MachineCertificate}
		if captureErr := w.opts.ReportHeld(ctx, worker); captureErr != nil {
			slog.Warn("fleet report: held status unavailable", "error", captureErr)
		}
	}
	// The drain is read last, after every check that takes time, and
	// with nothing between it and the signature but the signing: a
	// machine that began to drain during a check never signs that it is
	// ready. A drain that ended since is in the next report.
	if d := w.draining(ctx); d != nil {
		*s = *d
	}
	r := fleet.Report{
		Version: fleet.Version, WorkerID: j.WorkerID, MachineCertificate: j.MachineCertificate, Seq: j.Seq, IssuedAt: signed.At(time.Now()),
		State: s.State, Reason: s.Reason, Cores: cores, MemoryBytes: memory, DiskBytes: disk,
		MaxRTTMicros: s.MaxRTTMicros, BuildSHA256: build, VMs: s.VMs, OrderID: s.OrderID, AckSeq: j.AckSeq, StaleLimits: stale,
	}
	token, err := seal(w.key, signed.WorkerReport, r)
	// A report has a longest size. The teams that do not fit are left
	// out, and the report says that some were.
	for named := len(r.StaleLimits); err != nil && len(r.StaleLimits) > 0; {
		r.StaleLimits, r.StaleLimitsOverflow = r.StaleLimits[:len(r.StaleLimits)/2], true
		if token, err = seal(w.key, signed.WorkerReport, r); err == nil {
			slog.Warn("fleet report: not every team with stale limits fits a report", "teams", named, "reported", len(r.StaleLimits))
		}
	}
	if err != nil {
		return false, err
	}
	// Told after the signing, so nothing but the signing follows the read
	// of the drain mark, and before the service is asked: a service that
	// cannot be reached holds no VM back.
	ready := s.State == fleet.StateReady
	w.setReady(ready && !unsettled)
	var reply fleet.ReportReply
	postErr := j.post(ctx, w.client, fleet.ReportPath, fleet.ReportRequest{WorkerID: j.WorkerID, Report: token}, &reply, func(status int) {
		// A denial holds from its status on, whatever its body does.
		if status == http.StatusForbidden {
			w.setReady(false)
		}
	})
	var undecoded unread
	taken, sent := postErr == nil || errors.As(postErr, &undecoded), time.Now().UTC()
	if taken {
		w.acceptedAt = sent
	}
	s.Accepted, s.AcceptedAt, s.Error, s.Unapplied, s.UpdatedAt = taken, w.acceptedAt, "", "", sent
	w.denied = false
	if !taken {
		var refusal *Refusal
		w.denied = errors.As(postErr, &refusal) && refusal.Status == http.StatusForbidden
		// A denial is on disk already. Anything else that is not a reply
		// leaves this machine as it was before the report.
		if !w.denied {
			j.Unsettled = unsettled
			if err := j.save(w.dataDir); err != nil {
				return false, err
			}
		}
		s.Error = postErr.Error()
		slog.Warn("fleet report", "state", s.State, "error", postErr)
		return false, writeJSON(statusPath(w.dataDir), s)
	}
	// A reply that does not decode stopped before its orders.
	w.unfinished = true
	applyErr := postErr
	if postErr == nil {
		drainStarted, applyErr = w.apply(ctx, reply, time.Now())
	}
	// Told before the log and the write below, which may take time, and
	// brought back only once that write held.
	if w.unfinished {
		w.setReady(false)
	}
	j.Unsettled = w.unfinished
	if applyErr != nil {
		s.Unapplied = applyErr.Error()
		slog.Warn("fleet report: the reply was not applied", "error", applyErr)
	} else {
		j.AckSeq = j.Seq
	}
	if err := j.save(w.dataDir); err != nil {
		return false, err
	}
	if ready {
		// The service took the report, and that is on disk. Its reply may
		// have taken time or ordered a drain: the mark is read again.
		mark, markErr := ReadDrain(w.dataDir)
		w.setReady(mark == nil && markErr == nil && !j.Unsettled)
	}
	return drainStarted, writeJSON(statusPath(w.dataDir), s)
}

// apply takes what a reply carries, in an order that does not depend on
// the reply's: key certificates and floors first, since anything else may
// be signed by a key the same reply certifies; then the deny list,
// settings, assignments and limits; then a renewed machine certificate;
// then orders. It applies all it can and returns the first thing it could
// not, a document of a kind it does not read included: such a reply is
// never acknowledged.
func (w *worker) apply(ctx context.Context, reply fleet.ReportReply, now time.Time) (drainStarted bool, first error) {
	j := w.joined
	w.unfinished = true
	blocked := false
	keep := func(err error) {
		blocked = blocked || err != nil
		if first == nil {
			first = err
		}
	}
	if reply.Settings != nil {
		keep(j.takeSettings(*reply.Settings))
	}
	for _, d := range reply.Documents {
		switch d.Kind {
		case signed.KeyCertificate:
			keep(j.addKeyCertificate(d.Envelope))
		case signed.Floor:
			keep(j.addFloor(d.Envelope))
		case signed.DenyList, signed.Settings, signed.ServeOrder, signed.Limits:
		default:
			keep(fmt.Errorf("the reply holds a document of kind %q, which this machine does not read", d.Kind))
		}
	}
	for _, d := range reply.Documents {
		if d.Kind == signed.DenyList && (d.Envelope != j.DenyListEnvelope || j.DenyList == nil) {
			// Before this reply's keys are held: no link opens under them
			// and the list before this one.
			w.setPending(true)
		}
	}
	// A newer list is held before anything is written, so the write that
	// puts this reply's keys on disk puts its list there too: no start
	// finds the keys with the list before it.
	newer := false
	for _, d := range reply.Documents {
		if d.Kind != signed.DenyList {
			continue
		}
		fresh, err := j.addDenyList(d.Envelope, now)
		if err != nil {
			keep(err)
			continue
		}
		if fresh && w.opts.ApplyDenyList != nil {
			w.denyListOwed, newer = true, true
		}
	}
	// Options.Keys answers from what is on disk, and holds this reply's
	// keys and floors before a Check is handed them. A reply whose keys
	// cannot be written does nothing else, and no key is answered with
	// until a write holds.
	k := w.opts.Keys
	rekeyed := k != nil && !k.holds(&j.trust)
	if rekeyed || newer {
		// On disk before it is handed on, so a restart hands on this
		// list and not the one before it. A list that is not on disk
		// waits for the write before the next report.
		if err := j.save(w.dataDir); err != nil {
			w.denyListUnsaved = newer
			if rekeyed {
				k.held.Store(nil)
				keep(fmt.Errorf("keep the fleet's keys: %w", err))
				return false, first
			}
			keep(err)
		} else if rekeyed {
			k.hold(&j.trust)
		}
	}
	if !w.denyListUnsaved {
		keep(w.applyDenyList(ctx, now))
	}
	w.settleDenyList()
	for _, kind := range []signed.Kind{signed.Settings, signed.ServeOrder, signed.Limits} {
		for _, d := range reply.Documents {
			switch {
			case d.Kind != kind:
			case kind == signed.ServeOrder:
				keep(w.hand(ctx, w.opts.ApplyAssignment, fleet.PurposeIdentity, kind, d.Envelope, now))
			default:
				keep(w.hand(ctx, w.opts.ApplyPolicy, fleet.PurposeLimits, kind, d.Envelope, now))
			}
		}
	}
	if reply.MachineCertificate != "" {
		if _, err := j.machineCertificate(reply.MachineCertificate, w.key.Public().(ed25519.PublicKey), j.WorkerID, now); err != nil {
			keep(err)
		} else {
			j.MachineCertificate = reply.MachineCertificate
		}
	}
	// A drain that is owed ends LocalReady when it is known, before the
	// orders after it are read.
	owed := false
	owe := func() {
		owed = true
		w.setReady(false)
	}
	// Check the whole batch before binding any team order. Drains still
	// have to be handled even when another order cannot be applied.
	type entry struct {
		payload          []byte
		action, id, team string
		bindingErr       error
	}
	orders := make([]entry, len(reply.Orders))
	seen := make(map[string]string)
	for i, token := range reply.Orders {
		e := &orders[i]
		var err error
		e.payload, e.action, err = j.machineOrder(token, now)
		if err != nil {
			keep(err)
			continue
		}
		switch e.action {
		case ActionRetireHeldVM:
			var o RetireHeldVMOrder
			if err = decode(signed.MachineOrder, e.payload, &o); err == nil {
				err = o.check(&j.trust, j.WorkerID)
			}
			if err != nil || w.opts.RetireHeldVM == nil {
				keep(w.retire(ctx, e.payload, token, false, nil, now))
				e.action = ""
				continue
			}
			e.id, e.team = o.OrderID, o.TeamID
		case fleet.ActionRemoveTeam:
			e.id, err = j.removeTeamOrder(e.payload, j.WorkerID)
			if err == nil {
				var o fleet.RemoveTeamOrder
				err = decode(signed.MachineOrder, e.payload, &o)
				e.team = o.TeamID
			}
		case fleet.ActionDrain:
			var o fleet.MachineOrder
			o, err = j.drainOrder(e.payload, j.WorkerID)
			e.id = o.OrderID
		default:
			err = fmt.Errorf("the machine order asks for %q, which this machine does not do", e.action)
		}
		if err != nil {
			keep(err)
			e.action = ""
			continue
		}
		if len(orders) > 1 {
			digest := orderDigest(token)
			if have, ok := j.Orders[e.id]; ok {
				e.bindingErr = checkBinding(e.id, have, digest)
			} else if prior, known := seen[e.id]; known {
				e.bindingErr = checkBinding(e.id, prior, digest)
			} else {
				seen[e.id] = digest
			}
			keep(e.bindingErr)
		}
	}
	refused := make(map[string]bool)
	for i, e := range orders {
		token, payload, action := reply.Orders[i], e.payload, e.action
		if e.team != "" {
			keep(ctx.Err())
			apply := !blocked && !refused[e.team]
			var err error
			if action == ActionRetireHeldVM {
				err = w.retire(ctx, payload, token, apply, e.bindingErr, now)
			} else if apply {
				if err = w.bind(e.id, token); err != nil {
					keep(err)
					continue
				}
				err = w.hand(ctx, w.opts.RemoveTeam, fleet.PurposePlacement, signed.MachineOrder, token, now)
			}
			if err == nil {
				continue
			}
			if _, bound := j.Orders[e.id]; !bound || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				keep(err)
				continue
			}
			refused[e.team] = true
			if first == nil {
				first = err
			}
			continue
		}
		if action != fleet.ActionDrain {
			continue
		}
		order, err := j.drainOrder(payload, j.WorkerID)
		if err != nil {
			keep(err)
			continue
		}
		// An order that held and is in its dates is owed a drain when
		// this machine cannot record or mark it: not one whose id names
		// another signed order.
		current := checkWindow("machine order", order.IssuedAt.Time, order.NotAfter.Time, now) == nil
		if err = w.bind(order.OrderID, token); err != nil {
			if _, another := j.Orders[order.OrderID]; current && !another {
				owe()
			}
			keep(err)
			continue
		}
		mark, err := ReadDrain(w.dataDir)
		if err != nil {
			if current {
				owe()
			}
			keep(err)
			continue
		}
		// The service sends an order until the drain is over, so one this
		// machine already serves is not held to its dates again.
		if mark != nil && mark.OrderID == order.OrderID {
			continue
		}
		if err = checkWindow("machine order", order.IssuedAt.Time, order.NotAfter.Time, now); err != nil {
			keep(err)
			continue
		}
		// The mark is the record of the order: written whole or not at
		// all, so an order lost to a crash is taken when it comes again.
		started, err := orderDrain(w.dataDir, Drain{Since: now.UTC().Truncate(time.Second), OrderID: order.OrderID, Deadline: order.Deadline.Time})
		if err != nil {
			owe()
			keep(err)
			continue
		}
		if started {
			w.setReady(false)
		}
		drainStarted = drainStarted || started
	}
	w.unfinished = owed
	return drainStarted, first
}

// takeSettings replaces the settings the join gave this machine. They are
// not signed, so they move no machine into or out of the own profile, and
// one under any other profile takes none.
func (j *Joined) takeSettings(s fleet.Settings) error {
	if !j.own() || s.Profile != string(hostprobe.ProfileOwn) {
		return fmt.Errorf("the reply holds settings of profile %q, and this machine joined under profile %q, which takes none after the join", s.Profile, j.Settings.Profile)
	}
	j.Settings = s
	return nil
}

func (j *Joined) own() bool { return j.Settings.Profile == string(hostprobe.ProfileOwn) }

// applyDenyList hands the deny list this worker holds to
// Options.ApplyDenyList until that takes it: once after a start, and once
// for each newer list. No reply is acknowledged while it is owed.
func (w *worker) applyDenyList(ctx context.Context, now time.Time) error {
	if !w.denyListOwed {
		return nil
	}
	if err := w.hand(ctx, w.opts.ApplyDenyList, fleet.PurposeIdentity, signed.DenyList, w.joined.DenyListEnvelope, now); err != nil {
		return err
	}
	w.denyListOwed = false
	return nil
}

func orderDigest(envelope string) string {
	sum := sha256.Sum256([]byte(envelope))
	return hex.EncodeToString(sum[:])
}

func checkBinding(orderID, have, digest string) error {
	if have != digest {
		return fmt.Errorf("machine order %q came before as another signed order: that one has SHA-256 %s and this one %s", orderID, have, digest)
	}
	return nil
}

// bind ties orderID to the signed order that carries it, on disk, before
// the order does anything: an id names one signed order for as long as
// this machine is in the fleet, whatever the order asks for. The same
// order again is not an error. Another one under the same id is.
func (w *worker) bind(orderID, envelope string) error {
	digest := orderDigest(envelope)
	j := w.joined
	if have, ok := j.Orders[orderID]; ok {
		return checkBinding(orderID, have, digest)
	}
	if j.Orders == nil {
		j.Orders = map[string]string{}
	}
	j.Orders[orderID] = digest
	if err := j.save(w.dataDir); err != nil {
		delete(j.Orders, orderID)
		return fmt.Errorf("record machine order %q: %w", orderID, err)
	}
	return nil
}

// hand gives a signed document to the check that owns it, with the keys of
// purpose that are in force now. No check, or no key, is an error.
func (w *worker) hand(ctx context.Context, check Check, purpose string, kind signed.Kind, envelope string, now time.Time) error {
	if check == nil {
		return fmt.Errorf("the reply holds a document of kind %q, which this machine does not read", kind)
	}
	keys, err := w.joined.publicKeys(purpose, now)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("this machine holds no usable %s key for the %s", purpose, kind)
	}
	return check(ctx, w.joined.Operator, w.joined.CellID, string(kind), envelope, keys, now)
}
