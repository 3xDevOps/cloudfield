package scheduler

import (
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The first word a size change answers with.
const (
	SizeAccepted     = "accepted"
	SizeAlready      = "already"
	SizeNotAllowed   = "not_allowed"
	SizeNoRoom       = "no_room"
	SizeTooSoon      = "too_soon"
	SizeSetupRunning = "setup_running"
	SizeCannotResume = "cannot_resume"
	SizeRunning      = "running"
)

const (
	// sizeChangeGap is how long a session keeps a size before it may
	// change again, unless a process was killed for memory since.
	sizeChangeGap = 10 * time.Minute
	// sizeAgentChangesADay bounds the restarts an agent's asks cause.
	sizeAgentChangesADay = 6
)

// sizeAsk holds the facts to judge before asking for approval and again
// before stopping the VM. Recent operations are oldest first.
type sizeAsk struct {
	now          time.Time
	sizes        []protocol.RunSize
	current      string
	want         string
	byAgent      bool
	terminalWait bool
	sharedVM     bool
	setupRunning bool
	cannotResume string
	recent       []*store.SizeOp
	lastKill     time.Time
	free         int64
	// hold is the host memory a sandbox with a memory limit may hold, the
	// limit itself when nil. room says what holds the machine's memory, in
	// totals that name nobody.
	hold func(int64) int64
	room string
}

const sizeSharedVM = "a subsession shares this VM; try again after it ends to avoid stopping it"

// sizeVerdict is the answer to a sizeAsk. Until is when a too_soon ends.
type sizeVerdict struct {
	Outcome string
	Detail  string
	Until   time.Time
}

func sizeRank(sizes []protocol.RunSize, name string) int {
	for i, s := range sizes {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// judgeSize answers a. Its error is an ask that names no size of the
// server.
func judgeSize(a sizeAsk) (sizeVerdict, error) {
	from, to := sizeRank(a.sizes, a.current), sizeRank(a.sizes, a.want)
	if to < 0 || from < 0 {
		names := make([]string, len(a.sizes))
		for i, s := range a.sizes {
			names[i] = s.Name
		}
		return sizeVerdict{}, fmt.Errorf("this server has no size %q; its sizes are %s", a.want, strings.Join(names, ", "))
	}
	var last *store.SizeOp
	var deferred time.Time
	restarts := 0
	for _, op := range a.recent {
		if !op.State.Ended() {
			if op.ToSize == a.want {
				return sizeVerdict{Outcome: SizeAlready, Detail: "a restart at " + a.want + " is already accepted"}, nil
			}
			return sizeVerdict{Outcome: SizeTooSoon, Detail: "a restart at " + op.ToSize + " is accepted and has not happened yet"}, nil
		}
		if op.State == store.SizeOpDropped {
			if op.DeferredUntil != nil && a.now.Before(*op.DeferredUntil) && op.DeferredUntil.After(deferred) {
				deferred = *op.DeferredUntil
			}
			continue
		}
		last = op
		if op.ByAgent && a.now.Sub(*op.EndedAt) < 24*time.Hour {
			restarts++
		}
	}
	switch {
	case from == to:
		return sizeVerdict{Outcome: SizeAlready, Detail: "the session has the size " + a.want}, nil
	case a.terminalWait:
		return sizeVerdict{Outcome: SizeRunning, Detail: "the session waits on a terminal whose command still runs; a restart would stop it"}, nil
	case a.sharedVM:
		return sizeVerdict{Outcome: SizeRunning, Detail: sizeSharedVM}, nil
	case a.setupRunning:
		return sizeVerdict{Outcome: SizeSetupRunning, Detail: "the setup script still runs; ask again when it ends"}, nil
	case a.cannotResume != "":
		return sizeVerdict{Outcome: SizeCannotResume, Detail: a.cannotResume}, nil
	}
	if !deferred.IsZero() {
		return sizeVerdict{Outcome: SizeTooSoon, Until: deferred,
			Detail: "a person did not allow a size change for now; ask again at " + deferred.UTC().Format(time.RFC3339)}, nil
	}
	if last != nil {
		until := last.EndedAt.Add(sizeChangeGap)
		killedSince := to > from && a.lastKill.After(*last.EndedAt)
		if a.now.Before(until) && !killedSince {
			return sizeVerdict{Outcome: SizeTooSoon, Until: until,
				Detail: "the session changed size at " + last.EndedAt.UTC().Format(time.RFC3339) + "; it may change again at " + until.UTC().Format(time.RFC3339)}, nil
		}
	}
	if a.byAgent && restarts >= sizeAgentChangesADay {
		return sizeVerdict{Outcome: SizeNotAllowed, Detail: fmt.Sprintf("an agent's asks restart a session at most %d times a day; ask a person", sizeAgentChangesADay)}, nil
	}
	hold := a.hold
	if hold == nil {
		hold = func(limit int64) int64 { return limit }
	}
	if need := hold(a.sizes[to].MemoryBytes) - hold(a.sizes[from].MemoryBytes); need > a.free {
		fits := ""
		for i := to - 1; i > from; i-- {
			if hold(a.sizes[i].MemoryBytes)-hold(a.sizes[from].MemoryBytes) <= a.free {
				fits = a.sizes[i].Name
				break
			}
		}
		detail := "this machine has no room for " + a.want + " right now.\nA sandbox of " + a.want + " may hold " + formatGiB(uint64(need)) + " more than one of " + a.current + ".\n"
		if a.room != "" {
			detail += a.room + "\n"
		}
		if fits != "" {
			detail += fits + " fits."
		} else {
			detail += "No larger size fits."
		}
		return sizeVerdict{Outcome: SizeNoRoom, Detail: detail}, nil
	}
	return sizeVerdict{Outcome: SizeAccepted}, nil
}

// sizeStep is what recovery does to a session's sandbox for an operation a
// server restart left open.
type sizeStep int

const (
	sizeStepNone sizeStep = iota
	sizeStepStartNew
	sizeStepStartOld
)

// recoverSizeOp is how an operation a restart left open goes on: the state
// to record, then the step to take. runningMemory is the memory limit of
// the session's running sandbox, zero when it is stopped. Every path ends
// the operation in at most three restarts: a start at the new size is tried
// again only from stopping, a start at the old size once, and an operation
// found reverting with its sandbox stopped ends undone, as the sandbox
// starts at the old size at the session's next use.
func recoverSizeOp(op *store.SizeOp, runningMemory int64) (next store.SizeOpState, step sizeStep, detail string) {
	running := runningMemory > 0
	switch {
	case op.State == store.SizeOpPending, op.State == store.SizeOpStopping && running:
		return store.SizeOpDropped, sizeStepNone, "the server restarted before the session's sandbox stopped; nothing changed"
	case op.State == store.SizeOpStopping:
		return store.SizeOpStarting, sizeStepStartNew, ""
	case op.State == store.SizeOpStarting && runningMemory == op.ToMemory:
		return store.SizeOpDone, sizeStepNone, ""
	case op.State == store.SizeOpStarting && !running:
		return store.SizeOpReverting, sizeStepStartOld, "the server restarted while the sandbox started at " + op.ToSize + "; starting it at " + op.FromSize
	case op.State == store.SizeOpReverting && !running:
		return store.SizeOpUndone, sizeStepNone, "the session keeps the size " + op.FromSize + " and its sandbox starts at the session's next use"
	}
	return store.SizeOpUndone, sizeStepNone, "the session keeps the size " + op.FromSize
}
