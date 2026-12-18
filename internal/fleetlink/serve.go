package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	fleet "github.com/3xDevOps/cloudfield/wire/fleet/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// A worker reports when it starts, at each change of state and every
// reportInterval. After the service denies it, it waits deniedInterval. A
// round trip inside the limit is measured again every rttInterval.
var (
	reportInterval = 15 * time.Second
	deniedInterval = 5 * time.Minute
	rttInterval    = 5 * time.Minute
)

// Options is what Serve reads of the machine it runs on.
type Options struct {
	Machine Machine
	// VMs counts the session VMs on this machine.
	VMs func(ctx context.Context) (int, error)
	// Released is nil when this machine can show that every VM it was
	// given left because its controller released it. Until then a drain
	// with no VM left is not over.
	Released func() error
	// ApplyPolicy takes a limits or settings document of this worker's
	// operator with the keys that may have signed it now. It checks the
	// envelope and applies it; an error, or no ApplyPolicy, leaves the
	// reply unacknowledged.
	ApplyPolicy func(ctx context.Context, operator, cellID, kind, envelope string, keys []ed25519.PublicKey, now time.Time) error
	// Capacity is the machine's CPU count, memory and data disk.
	Capacity func() (cores int, memoryBytes, diskBytes uint64)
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
}

// Serve tests this machine, reports it to the fleet service it joined and
// takes the service's orders, until ctx ends.
func Serve(ctx context.Context, dataDir string, opts Options) error {
	joined, err := ReadJoined(dataDir)
	if err != nil {
		return err
	}
	client, err := joined.Client()
	if err != nil {
		return err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return err
	}
	w := &worker{dataDir: dataDir, joined: joined, key: key, client: client, opts: opts}
	state := Status{State: fleet.StateTesting}
	for {
		drainStarted, err := w.report(ctx, &state)
		if err != nil {
			return err
		}
		next := w.assess(ctx)
		if drainStarted || next.State != state.State || next.Reason != state.Reason || next.OrderID != state.OrderID {
			state = next
			continue
		}
		state.Failures, state.MaxRTTMicros, state.VMs = next.Failures, next.MaxRTTMicros, next.VMs
		wait := reportInterval
		if w.denied {
			wait = deniedInterval
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// assess is the state this machine is in now: draining once it is marked,
// and otherwise ready or refused by its self-test.
func (w *worker) assess(ctx context.Context) Status {
	vms, countErr := w.opts.VMs(ctx)
	drain, err := ReadDrain(w.dataDir)
	if err != nil {
		// A mark that cannot be read may be a drain: take no new work.
		return Status{State: fleet.StateDraining, Reason: fleet.ReasonSessionsActive, VMs: vms,
			Failures: []Failure{{Code: fleet.ReasonSessionsActive, Detail: fmt.Sprintf("cannot tell whether this machine is draining: %v", err)}}}
	}
	if drain != nil {
		s := Status{State: fleet.StateDraining, Reason: fleet.ReasonSessionsActive, VMs: vms, OrderID: drain.OrderID}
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
	}
	return s
}

// report sends s and applies the reply. It says whether the reply started
// a drain, which is then reported at once. Only a failure to
// write this machine's own files is an error: a service that refuses or
// cannot be reached is tried again.
func (w *worker) report(ctx context.Context, s *Status) (drainStarted bool, err error) {
	j := w.joined
	// The sequence is written before it is used, so a restart never signs
	// one twice.
	j.Seq++
	if err = j.save(w.dataDir); err != nil {
		return false, err
	}
	build, _ := w.opts.Machine.Build()
	cores, memory, disk := w.opts.Capacity()
	token, err := seal(w.key, signed.WorkerReport, fleet.Report{
		Version: fleet.Version, WorkerID: j.WorkerID, MachineCertificate: j.MachineCertificate, Seq: j.Seq, IssuedAt: signed.At(time.Now()),
		State: s.State, Reason: s.Reason, Cores: cores, MemoryBytes: memory, DiskBytes: disk,
		MaxRTTMicros: s.MaxRTTMicros, BuildSHA256: build, VMs: s.VMs, OrderID: s.OrderID, AckSeq: j.AckSeq,
	})
	if err != nil {
		return false, err
	}
	var reply fleet.ReportReply
	postErr := j.post(ctx, w.client, fleet.ReportPath, fleet.ReportRequest{WorkerID: j.WorkerID, Report: token}, &reply)
	s.Accepted, s.Error, s.UpdatedAt = postErr == nil, "", time.Now().UTC()
	w.denied = false
	if postErr != nil {
		var refusal *Refusal
		w.denied = errors.As(postErr, &refusal) && refusal.Status == http.StatusForbidden
		s.Error = postErr.Error()
		slog.Warn("fleet report", "state", s.State, "error", postErr)
		return false, writeJSON(statusPath(w.dataDir), s)
	}
	drainStarted, applyErr := w.apply(ctx, reply, time.Now())
	if applyErr != nil {
		s.Error = applyErr.Error()
		slog.Warn("fleet report: the reply was not applied", "error", applyErr)
	} else {
		j.AckSeq = j.Seq
	}
	if err := j.save(w.dataDir); err != nil {
		return false, err
	}
	return drainStarted, writeJSON(statusPath(w.dataDir), s)
}

// apply takes what a reply carries: key certificates and floors first,
// since an order may be signed by a key the same reply certifies, then the
// deny list and a renewed machine certificate, then orders. It applies all
// it can and returns the first thing it could not, a document of a kind
// it does not read included: such a reply is never acknowledged.
func (w *worker) apply(ctx context.Context, reply fleet.ReportReply, now time.Time) (drainStarted bool, first error) {
	j := w.joined
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	for _, d := range reply.Documents {
		switch d.Kind {
		case signed.KeyCertificate:
			keep(j.addKeyCertificate(d.Envelope))
		case signed.Floor:
			keep(j.addFloor(d.Envelope))
		case signed.DenyList, signed.Limits, signed.Settings:
		default:
			keep(fmt.Errorf("the reply holds a document of kind %q, which this machine does not read", d.Kind))
		}
	}
	for _, d := range reply.Documents {
		switch d.Kind {
		case signed.DenyList:
			keep(j.addDenyList(d.Envelope, now))
		case signed.Limits, signed.Settings:
			keep(w.applyPolicy(ctx, d, now))
		}
	}
	if reply.MachineCertificate != "" {
		if _, err := j.machineCertificate(reply.MachineCertificate, w.key.Public().(ed25519.PublicKey), j.WorkerID, now); err != nil {
			keep(err)
		} else {
			j.MachineCertificate = reply.MachineCertificate
		}
	}
	for _, token := range reply.Orders {
		order, err := j.drainOrder(token, j.WorkerID, now)
		if err != nil {
			keep(err)
			continue
		}
		mark, err := ReadDrain(w.dataDir)
		if err != nil {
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
		started, err := orderDrain(w.dataDir, mark, Drain{Since: now.UTC().Truncate(time.Second), OrderID: order.OrderID, Deadline: order.Deadline.Time})
		if err != nil {
			keep(err)
			continue
		}
		drainStarted = drainStarted || started
	}
	return drainStarted, first
}

// applyPolicy hands a limits or settings document to Options.ApplyPolicy
// with the limits keys the root certifies for this worker now.
func (w *worker) applyPolicy(ctx context.Context, d fleet.Document, now time.Time) error {
	if w.opts.ApplyPolicy == nil {
		return fmt.Errorf("the reply holds a document of kind %q, which this machine does not read", d.Kind)
	}
	var keys []ed25519.PublicKey
	for _, c := range w.joined.keys(fleet.PurposeLimits, now) {
		key, err := decodeKey(c.PublicKey)
		if err != nil {
			return fmt.Errorf("a %s key certificate: %w", fleet.PurposeLimits, err)
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return fmt.Errorf("this machine holds no usable %s key for the %s", fleet.PurposeLimits, d.Kind)
	}
	return w.opts.ApplyPolicy(ctx, w.joined.Operator, w.joined.CellID, string(d.Kind), d.Envelope, keys, now)
}
