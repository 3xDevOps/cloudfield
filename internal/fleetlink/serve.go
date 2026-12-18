package fleetlink

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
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
	client, err := joined.client()
	if err != nil {
		return err
	}
	key, err := loadKey(dataDir)
	if err != nil {
		return err
	}
	w := &worker{dataDir: dataDir, joined: joined, key: key, client: client, opts: opts}
	state := Status{State: StateTesting}
	for {
		drainStarted, err := w.report(ctx, &state)
		if err != nil {
			return err
		}
		next := w.assess(ctx)
		if drainStarted || next.State != state.State || next.Reason != state.Reason {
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
	drain, err := ReadDrain(w.dataDir)
	if err != nil {
		// A mark that cannot be read may be a drain: take no new work.
		return Status{State: StateDraining, Reason: ReasonSessionsActive, Failures: []Failure{{Code: ReasonSessionsActive, Detail: fmt.Sprintf("cannot tell whether this machine is draining: %v", err)}}}
	}
	if drain != nil {
		vms, err := w.opts.VMs(ctx)
		switch {
		case err != nil:
			return Status{State: StateDraining, Reason: ReasonSessionsActive, Failures: []Failure{{Code: ReasonSessionsActive, Detail: fmt.Sprintf("cannot count this machine's session VMs: %v", err)}}}
		case vms > 0:
			return Status{State: StateDraining, Reason: ReasonSessionsActive, VMs: vms}
		}
		return Status{State: StateDrained}
	}
	_, failures := w.opts.Machine.Local(w.joined.Settings)
	if len(failures) == 0 && time.Since(w.rttPassed) >= rttInterval {
		rtt, failure := w.opts.Machine.RoundTrip(ctx, w.joined.Settings)
		w.rtt = rtt
		if failure != nil {
			failures = append(failures, *failure)
		} else {
			w.rttPassed = time.Now()
		}
	}
	s := Status{State: StateReady, Failures: failures, MaxRTTMicros: w.rtt.Microseconds()}
	if len(failures) > 0 {
		s.State, s.Reason = StateRefused, failures[0].Code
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
	if err := j.save(w.dataDir); err != nil {
		return false, err
	}
	build, _ := w.opts.Machine.Build()
	cores, memory, disk := w.opts.Capacity()
	token, err := sign(w.key, KindWorkerReport, Report{
		WorkerID: j.WorkerID, MachineCertificate: j.MachineCertificate, Seq: j.Seq, IssuedAt: At(time.Now()),
		State: s.State, Reason: s.Reason, Cores: cores, MemoryBytes: memory, DiskBytes: disk,
		MaxRTTMicros: s.MaxRTTMicros, BuildSHA256: build, AckSeq: j.AckSeq,
	})
	if err != nil {
		return false, err
	}
	var reply ReportReply
	postErr := j.post(ctx, w.client, ReportPath, ReportRequest{WorkerID: j.WorkerID, Report: token}, &reply)
	s.Accepted, s.Error, s.UpdatedAt = postErr == nil, "", time.Now().UTC()
	w.denied = false
	if postErr != nil {
		var refusal *Refusal
		w.denied = errors.As(postErr, &refusal) && refusal.Status == http.StatusForbidden
		s.Error = postErr.Error()
		slog.Warn("fleet report", "state", s.State, "error", postErr)
		return false, writeJSON(statusPath(w.dataDir), s)
	}
	drainStarted, applyErr := w.apply(reply, time.Now())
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
// since an order may be signed by a key the same reply certifies, then a
// renewed machine certificate, then orders. It applies all it can and
// returns the first thing it could not.
func (w *worker) apply(reply ReportReply, now time.Time) (drainStarted bool, first error) {
	j := w.joined
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	for _, d := range reply.Documents {
		switch d.Kind {
		case KindKeyCertificate:
			keep(j.addKeyCertificate(d.Token))
		case KindFloor:
			keep(j.addFloor(d.Token))
		}
	}
	if reply.MachineCertificate != "" {
		if _, err := j.machineCertificate(reply.MachineCertificate, w.key.Public().(ed25519.PublicKey), j.WorkerID, now); err != nil {
			keep(err)
		} else {
			j.MachineCertificate = reply.MachineCertificate
		}
	}
	for id, notAfter := range j.Orders {
		if now.After(notAfter.Add(clockSkew)) {
			delete(j.Orders, id)
		}
	}
	for _, token := range reply.Orders {
		order, err := j.drainOrder(token, j.WorkerID, now)
		if err != nil {
			keep(err)
			continue
		}
		if _, taken := j.Orders[order.OrderID]; taken {
			continue
		}
		if j.Orders == nil {
			j.Orders = map[string]time.Time{}
		}
		j.Orders[order.OrderID] = order.NotAfter.Time
		// The order is written down before it is acted on.
		if err := j.save(w.dataDir); err != nil {
			keep(err)
			continue
		}
		have, err := StartDrain(w.dataDir, Drain{Since: now.UTC().Truncate(time.Second), OrderID: order.OrderID, Deadline: order.Deadline.Time})
		if err != nil {
			keep(err)
			continue
		}
		drainStarted = drainStarted || have.OrderID == order.OrderID
	}
	return drainStarted, first
}
