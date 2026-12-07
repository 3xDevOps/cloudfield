package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:    "wait",
		short:   "wait until a session, or the first of several, finishes, needs you or ends its turn (exit 0 finished, 1 failed, 3 needs you, 4 parked until a message, 5 its wait broke, 124 timed out)",
		usage:   "cloudfield wait <session-id> [<session-id>...] [--timeout <duration>] [--json]",
		example: "cloudfield wait run-d6ay38tj8j --timeout 30m --json",
		flags:   true,
		run:     runWait,
	})
}

const (
	waitFinished = 0
	waitFailed   = 1
	waitNeedsYou = 3
	waitWaiting  = 4
	waitBroken   = 5
	waitTimedOut = 124
)

// waitPoll is how often aether wait reads the run when it has no event
// stream; with one, a status event wakes it and waitRecheck catches what
// arrives without one, such as a teammate's question.
const (
	waitPoll    = 5 * time.Second
	waitRecheck = 30 * time.Second
)

// waitOutputGrace is how long past --timeout the last calls, which build
// the output, may take before the connection is cut.
const waitOutputGrace = 15 * time.Second

func parseWaitArgs(args []string) ([]string, time.Duration, bool, error) {
	fs := newFlagSet("wait")
	timeout := fs.Duration("timeout", 0, "give up after this long and exit 124, e.g. 30m (default: no limit)")
	asJSON := fs.Bool("json", false, "print the session as cloudfield sessions <session-id> --json does")
	var runIDs []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, 0, false, fmt.Errorf(named("%w\nusage: cloudfield wait <session-id> [<session-id>...] [--timeout <duration>] [--json]"), err)
		}
		if fs.NArg() == 0 {
			break
		}
		if id := fs.Arg(0); !slices.Contains(runIDs, id) {
			runIDs = append(runIDs, id)
		}
		args = fs.Args()[1:]
	}
	if len(runIDs) == 0 || slices.Contains(runIDs, "") {
		return nil, 0, false, errors.New(named("usage: cloudfield wait <session-id> [<session-id>...] [--timeout <duration>] [--json]"))
	}
	return runIDs, *timeout, *asJSON, nil
}

// A subscription names one session at most, so several take every
// session's status and signalLines keeps theirs.
func waitSubscription(runIDs []string) protocol.SubscribeRequest {
	req := protocol.SubscribeRequest{Types: []string{string(events.TypeRunStatus)}}
	if len(runIDs) == 1 {
		req.RunID = runIDs[0]
	}
	return req
}

func runWait(args []string) error {
	runIDs, timeout, asJSON, err := parseWaitArgs(args)
	if err != nil {
		return err
	}
	var deadline <-chan time.Time
	end := time.Now().Add(timeout)
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	cfg, err := cli.Load()
	if err != nil {
		return err
	}
	conn, err := cli.Dial(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var cutOff atomic.Bool
	if timeout > 0 {
		// A call has no deadline of its own: a server that stops answering
		// is cut off by closing the connection.
		cut := time.AfterFunc(time.Until(end)+waitOutputGrace, func() {
			cutOff.Store(true)
			_ = conn.Close()
		})
		defer cut.Stop()
	}
	c, err := conn.Control()
	if err != nil {
		return timedOutAfterCut(err, cutOff.Load(), timeout, runIDs)
	}
	defer func() { _ = c.Close() }()
	changed, every := make(chan struct{}, 1), waitPoll
	stream, err := conn.EventsStream(waitSubscription(runIDs))
	if err == nil {
		defer func() { _ = stream.Close() }()
		go signalLines(stream, runIDs, changed)
		every = waitRecheck
	}
	err = waitRun(c, os.Stdout, os.Stderr, runIDs, asJSON, changed, every, deadline, timeout)
	return timedOutAfterCut(err, cutOff.Load(), timeout, runIDs)
}

func sessionsNamed(runIDs []string) string {
	if len(runIDs) == 1 {
		return "session " + runIDs[0]
	}
	return "sessions " + strings.Join(runIDs, ", ")
}

func timedOutAfterCut(err error, cut bool, timeout time.Duration, runIDs []string) error {
	var status *exitStatusError
	if err == nil || !cut || errors.As(err, &status) {
		return err
	}
	return &exitStatusError{code: waitTimedOut, err: fmt.Errorf("timed out after %s waiting for %s: the server stopped answering: %w", timeout, sessionsNamed(runIDs), err)}
}

func signalLines(stream io.Reader, runIDs []string, changed chan<- struct{}) {
	defer close(changed)
	r := bufio.NewReaderSize(stream, 64<<10)
	for {
		line, err := protocol.ReadLine(r)
		if err != nil {
			return
		}
		var ev protocol.Event
		if json.Unmarshal(line, &ev) != nil || !slices.Contains(runIDs, ev.RunID) {
			continue
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	}
}

type waitedRun struct {
	run   protocol.Run
	items []protocol.AttentionItem
}

func waitRun(c *protocol.Client, w, stderr io.Writer, runIDs []string, asJSON bool, changed <-chan struct{}, every time.Duration, deadline <-chan time.Time, timeout time.Duration) error {
	tick := time.NewTicker(every)
	defer tick.Stop()
	doubt := map[string]string{}
	for {
		var (
			waited []waitedRun
			code   int
			done   bool
		)
		attention := map[string][]protocol.AttentionItem{}
		for _, id := range runIDs {
			r, err := getRun(c, id)
			if err != nil {
				return err
			}
			// A wait Aether cannot vouch for keeps waiting, said once on stderr.
			// The source's error text can change on every read, so it does not
			// make the doubt new.
			if r.Wait != nil && (r.Wait.Kind == domain.WaitSourceUnknown || r.Wait.Kind == domain.WaitFault) {
				if key := string(r.Wait.Kind) + "|" + r.Wait.Detail; key != doubt[id] {
					doubt[id] = key
					_, _ = fmt.Fprintf(stderr, "session %s still waits, but %s\n", r.ID, printable(r.Wait.Text(time.Now())))
				}
			}
			items, listed := attention[r.WorkspaceID]
			if !listed {
				if items, err = attentionItems(c, r.WorkspaceID); err != nil {
					return err
				}
				attention[r.WorkspaceID] = items
			}
			if code, done = waitOutcome(r, items); done {
				waited = []waitedRun{{r, items}}
				break
			}
			waited = append(waited, waitedRun{r, items})
		}
		timedOut := false
		if !done {
			select {
			case _, open := <-changed:
				if !open {
					changed = nil
					tick.Reset(waitPoll)
				}
				continue
			case <-tick.C:
				continue
			case <-deadline:
				code, timedOut = waitTimedOut, true
			}
		}
		// Stdout holds one JSON document at most, so a timeout on several
		// sessions prints none.
		if !asJSON || len(waited) == 1 {
			for _, s := range waited {
				v, err := runViewOf(c, s.run, s.items)
				if err != nil {
					return err
				}
				if err := printWaited(w, v, s.run, s.items, code, asJSON); err != nil {
					return err
				}
			}
		}
		r := waited[0].run
		switch {
		case timedOut:
			return &exitStatusError{code: code, err: fmt.Errorf("timed out after %s waiting for %s", timeout, sessionsNamed(runIDs))}
		case code == waitFailed:
			return &exitStatusError{code: code, err: fmt.Errorf("session %s failed", r.ID)}
		case code == waitNeedsYou:
			return &exitStatusError{code: code, err: fmt.Errorf("session %s needs you", r.ID)}
		case code == waitWaiting:
			return &exitStatusError{code: code, err: fmt.Errorf("session %s is parked and waits for a message", r.ID)}
		case code == waitBroken:
			if r.Warning != "" {
				return &exitStatusError{code: code, err: fmt.Errorf("session %s will not wake on its own: %s (warning: %s)", r.ID, printable(r.Reason), printable(r.Warning))}
			}
			return &exitStatusError{code: code, err: fmt.Errorf("session %s will not wake on its own: %s", r.ID, printable(r.Reason))}
		}
		return nil
	}
}

// A paused run waits for its resume. A run needs you when the Needs you list
// holds one of its requests for you, or by the rule aether sessions --needs-you
// shares; one parked with nothing pending waits for a message, which is not a
// request for a person. Waiting on agents, CI or a process keeps the wait going. A wait
// whose condition resolved but whose wake never reached the agent, or whose
// source went unread for an hour, is broken, as is a run whose unread mail
// started no turn.
func waitOutcome(r protocol.Run, items []protocol.AttentionItem) (int, bool) {
	status := domain.RunStatus(r.Status)
	switch {
	case status == domain.RunFailed || status == domain.RunInterrupted:
		return waitFailed, true
	case status.Terminal():
		return waitFinished, true
	case !status.Live() || r.Paused:
		return 0, false
	case r.Activity == string(domain.ActivityNeedsYou) && r.Cause == string(events.CauseWaitFault):
		return waitBroken, true
	}
	for _, it := range items {
		// An ended item beside a session read as live a moment ago says it
		// has since ended: the next read gives its outcome.
		if it.RunID == r.ID && it.Kind != protocol.AttentionKindReady && it.Kind != protocol.AttentionKindFailed && it.Kind != protocol.AttentionKindEnded {
			return waitNeedsYou, true
		}
	}
	switch activity := domain.RunActivity(r.Activity); {
	case activity == domain.ActivityFinished:
		return waitFinished, true
	case activity == domain.ActivityFailed:
		return waitFailed, true
	case needsYou(r):
		return waitNeedsYou, true
	case activity == domain.ActivityWaiting, activity == domain.ActivityIdle, activity == domain.ActivityAnswered:
		return waitWaiting, true
	}
	return 0, false
}

func printWaited(w io.Writer, v runView, r protocol.Run, items []protocol.AttentionItem, code int, asJSON bool) error {
	if asJSON {
		return writeJSON(w, v)
	}
	if _, err := fmt.Fprintln(w, statusLine(v)); err != nil {
		return err
	}
	switch code {
	case waitWaiting, waitBroken:
		_, err := fmt.Fprintf(w, named("  cloudfield message %s \"<reply>\"\n"), r.ID)
		return err
	case waitNeedsYou:
		for _, it := range items {
			if it.RunID == r.ID {
				return printNeeds(w, r.ID, items, r.NeedsYouSince != nil)
			}
		}
		_, err := fmt.Fprintf(w, named("  it waits on another member; cloudfield sessions %s shows its state\n"), r.ID)
		return err
	}
	return nil
}
