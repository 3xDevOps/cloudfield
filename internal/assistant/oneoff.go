package assistant

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// oneOffLogKeep is how long a one-off's item log is kept.
	oneOffLogKeep = 30 * 24 * time.Hour
	// oneOffTeardown is the most of a one-off's deadline kept for stopping
	// it, so that a prompt waiting behind it starts by its ends_by.
	oneOffTeardown = 30 * time.Second
	// handOnTries bounds sending the prompt that waited for a one-off.
	handOnTries = 5
	// callbackGrace bounds waiting, at a one-off's end, for the write of a
	// prompt the agent already read, and for a Started still running when
	// the one-off is stopped.
	callbackGrace = time.Second
)

// OneOffKind names what a one-off is for.
type OneOffKind string

const OneOffWake OneOffKind = "wake"

// OneOffSpec is one agent session the server starts with no person present.
type OneOffSpec struct {
	Kind OneOffKind
	// Ref names the one-off for its caller, such as a wake id, and names
	// its item log.
	Ref    string
	Origin Origin
	// Prompt is server-written; untrusted text in it is already under its
	// heading.
	Prompt string
	// Instructions are written as CLAUDE.md and AGENTS.md, alone in the
	// instructions directory.
	Instructions string
	// Methods are the only Cloudfield methods offered and answered; there is
	// at least one.
	Methods  []string
	Deadline time.Duration
	// Started, when set, is called once with the adapter's exec identity,
	// after its exec is created and before it starts. An error from it
	// stops the one-off before the exec starts, and RunOneOff returns it.
	Started func(execIdentity string) error
	// Sent, when set, is called once just before the prompt is written to
	// the agent. An error from it stops the one-off with nothing written,
	// and RunOneOff returns it.
	Sent func() error
}

// OneOffEnd says how a started one-off ended.
type OneOffEnd string

const (
	OneOffDone       OneOffEnd = "done"
	OneOffDeadline   OneOffEnd = "deadline"
	OneOffCancelled  OneOffEnd = "cancelled"
	OneOffUsageLimit OneOffEnd = "usage_limit"
	OneOffFailed     OneOffEnd = "failed"
)

type OneOffResult struct {
	Agent string
	Ended OneOffEnd
	// Error is the agent's or runtime's real error.
	Error     string
	Reply     string
	Spend     acphost.Spend
	StartedAt time.Time
	EndedAt   time.Time
	// Unsent says the session refused the prompt before writing any of it.
	Unsent bool
}

var (
	ErrOneOffBusy = errors.New("assistant: the Assistant is busy with your conversation; the one-off waits for its turn to end")

	errWakeOff        = errors.New("assistant: turns the Assistant starts on its own are switched off on this server")
	errNoMethods      = errors.New("assistant: a one-off offers at least one method")
	errOneOffStopped  = errors.New("assistant: the member stopped the one-off")
	errOneOffDeadline = errors.New("assistant: the one-off reached its deadline")
	oneOffRef         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// NoOneOffError means the agent runs no one-off session in this release.
type NoOneOffError struct{ Agent string }

func (e *NoOneOffError) Error() string {
	name := e.Agent
	if profile, ok := harness.Lookup(e.Agent); ok && profile.DisplayName != "" {
		name = profile.DisplayName
	}
	return fmt.Sprintf("assistant: %s cannot yet run turns the Assistant starts on its own, so it prepares nothing while you are away", name)
}

// runningOneOff is the member's one-off while it runs.
type runningOneOff struct {
	status protocol.AssistantOneOff
	stop   context.CancelCauseFunc
}

// oneOffBinding is what a call on a one-off's tool socket came from.
type oneOffBinding struct {
	Kind   OneOffKind
	Ref    string
	Origin Origin
}

type oneOffKey struct{}

// boundOneOff returns the one-off a call arrived for, from the context its
// tool socket serves calls with.
func boundOneOff(ctx context.Context) (oneOffBinding, bool) {
	b, ok := ctx.Value(oneOffKey{}).(oneOffBinding)
	return b, ok
}

// RunOneOff runs spec in member's Assistant sandbox under the turn-end stop.
// An error means it did not start, or that Started or Sent failed; the
// result says how a started one ended. It runs alone: anything else the
// member's Assistant does makes it return ErrOneOffBusy.
func (s *Service) RunOneOff(ctx context.Context, id domain.MemberID, spec OneOffSpec) (OneOffResult, error) {
	switch {
	case spec.Kind != OneOffWake:
		return OneOffResult{}, fmt.Errorf("assistant: no one-off of kind %q", spec.Kind)
	case !s.cfg.Wake:
		return OneOffResult{}, errWakeOff
	case !oneOffRef.MatchString(spec.Ref):
		return OneOffResult{}, fmt.Errorf("assistant: one-off ref %q is not a name", spec.Ref)
	case len(spec.Methods) == 0:
		return OneOffResult{}, errNoMethods
	}
	if err := s.refuseOff(ctx, id); err != nil {
		return OneOffResult{}, err
	}
	m := s.member(id)
	if !m.queue.TryLock() {
		return OneOffResult{}, ErrOneOffBusy
	}
	if !m.op.TryLock() {
		m.queue.Unlock()
		return OneOffResult{}, ErrOneOffBusy
	}
	res, ran, sent, err := s.oneOffLocked(ctx, m, spec)
	m.op.Unlock()
	m.queue.Unlock()
	if ran {
		s.spawn(func() { s.sendWaiting(m) })
	}
	if sent != nil {
		if sentErr := <-sent; sentErr != nil {
			return OneOffResult{}, sentErr
		}
	}
	return res, err
}

// sendWaiting sends the prompt that waited for a one-off. With no
// conversation running nothing else sends it, so a failed read is tried
// again.
func (s *Service) sendWaiting(m *member) {
	wait := time.Second
	for try := 1; ; try++ {
		err := s.advance(s.ctx, m, "")
		if err == nil || s.ctx.Err() != nil {
			return
		}
		if try == handOnTries {
			slog.Warn("assistant: send the prompt that waited for a one-off", "member", m.id, "error", err)
			return
		}
		select {
		case <-time.After(wait):
		case <-s.ctx.Done():
			return
		}
		wait *= 2
	}
}

// oneOffLocked is RunOneOff with m.queue and m.op held. ran says the
// one-off was published, so prompts may have queued behind it. sent, when
// not nil, gives the result of a Sent still running.
func (s *Service) oneOffLocked(ctx context.Context, m *member, spec OneOffSpec) (res OneOffResult, ran bool, sent <-chan error, err error) {
	switch {
	case s.ctx.Err() != nil:
		return OneOffResult{}, false, nil, ErrClosed
	case m.removing:
		return OneOffResult{}, false, nil, ErrRemoving
	}
	teardown := min(oneOffTeardown, spec.Deadline/10)
	run, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	run, cancelDeadline := context.WithTimeoutCause(run, spec.Deadline-teardown, errOneOffDeadline)
	defer cancelDeadline()
	defer context.AfterFunc(s.ctx, func() { stop(ErrClosed) })()
	startedAt := time.Now()
	m.mu.Lock()
	busy := m.sideBlocks != 0 || m.running != "" || m.starting || m.installing
	if !busy {
		m.oneOff = &runningOneOff{stop: stop,
			status: protocol.AssistantOneOff{Kind: string(spec.Kind), StartedAt: startedAt, EndsBy: startedAt.Add(spec.Deadline)}}
	}
	m.mu.Unlock()
	if busy {
		return OneOffResult{}, false, nil, ErrOneOffBusy
	}
	m.notify()
	defer func() {
		m.mu.Lock()
		m.oneOff = nil
		m.mu.Unlock()
		m.notify()
	}()
	agent, err := s.admitOneOff(run, m)
	if err != nil {
		if run.Err() != nil {
			err = context.Cause(run)
		}
		return OneOffResult{}, true, nil, err
	}
	res, sent, err = s.oneOff(run, m, agent, spec, teardown)
	res.Agent, res.StartedAt, res.EndedAt = agent, startedAt, time.Now()
	return res, true, sent, err
}

// admitOneOff refuses the one-off, now published, for a waiting prompt, a
// live turn, the Assistant switched off or a conversation of another agent,
// then stops the conversation's idle adapter and returns the agent to run.
// From publication on, a prompt waits behind the one-off, and Off, a
// sign-in or the member's removal stops it.
func (s *Service) admitOneOff(run context.Context, m *member) (string, error) {
	if err := s.refuseOff(run, m.id); err != nil {
		return "", err
	}
	if err := s.refuseWaiting(run, m); err != nil {
		return "", err
	}
	m.mu.Lock()
	live := m.liveLocked()
	m.mu.Unlock()
	if live != nil && working(live.acp.State()) {
		return "", ErrOneOffBusy
	}
	row, err := s.stored(run, m.id)
	if err != nil {
		return "", err
	}
	agents, err := s.agents(run, m.id)
	if err != nil {
		return "", err
	}
	agent, err := resolve(agents, "", row.Agent)
	switch {
	case err != nil:
		return "", err
	case agent == "":
		return "", ErrNoAgent
	case agent != "claude":
		return "", &NoOneOffError{Agent: agent}
	}
	stopCtx, cancel := context.WithTimeout(run, startTimeout)
	if live != nil {
		err = s.stop(stopCtx, m)
	} else {
		err = s.stopStale(stopCtx, m, row)
	}
	cancel()
	if err != nil {
		return "", err
	}
	// A prompt sent while the agents were read goes first.
	if err = s.refuseWaiting(run, m); err != nil {
		return "", err
	}
	return agent, run.Err()
}

// refuseWaiting returns ErrOneOffBusy while a person's prompt waits or runs.
func (s *Service) refuseWaiting(ctx context.Context, m *member) error {
	waiting, err := s.cfg.Store.AssistantQueue(ctx, m.id, protocol.AssistantQueueQueued, protocol.AssistantQueueRunning)
	if err != nil {
		return fmt.Errorf("assistant: read the queue: %w", err)
	}
	if len(waiting) != 0 {
		return ErrOneOffBusy
	}
	return nil
}

// oneOff starts the one-off's adapter in a fresh container, sends its
// prompt and waits for its turn to end or run to be done. Once its exec
// exists, the end stops the adapter, closes its socket, removes the
// container and deletes its session, within teardown.
func (s *Service) oneOff(run context.Context, m *member, agent string, spec OneOffSpec, teardown time.Duration) (result OneOffResult, sentResult <-chan error, err error) {
	launch, err := s.cfg.Host.AssistantAdapter(agent)
	if err != nil {
		return OneOffResult{}, nil, fmt.Errorf("assistant: %w", err)
	}
	// The last one-off's container may still write the session it recorded.
	if _, statErr := os.Stat(oneOffSessionPath(s.cfg.Dir, m.id)); statErr == nil {
		if err = s.cfg.Host.StopAssistantContainers(run, m.id); err != nil {
			return OneOffResult{}, nil, fmt.Errorf("assistant: remove the last one-off's container: %w", err)
		}
	}
	if err = s.removeOneOffSession(m.id); err != nil {
		return OneOffResult{}, nil, err
	}
	if err = s.writeOneOffInstructions(m.id, spec.Instructions); err != nil {
		return OneOffResult{}, nil, err
	}
	logPath, err := s.oneOffLog(m.id, spec)
	if err != nil {
		return OneOffResult{}, nil, err
	}
	ln, err := s.listen(m.id, scheduler.AssistantOneOffSocket)
	if err != nil {
		return OneOffResult{}, nil, err
	}
	serveCtx, endServe := context.WithCancel(context.WithValue(run, oneOffKey{}, oneOffBinding{Kind: spec.Kind, Ref: spec.Ref, Origin: spec.Origin}))
	srv := s.toolServer(m)
	srv.Offered = slices.Clone(spec.Methods)
	if spec.Origin.Door == protocol.AssistantDoorWake {
		// A turn the Assistant started on its own gets nothing
		// assistant-actions adds.
		srv.Wake, srv.Actions, srv.Note = true, false, s.wakeNote(spec.Origin)
		s.levelTools(srv, contextlevel.Ref{Member: m.id, Kind: contextlevel.KindWake, Wake: spec.Ref})
	}
	served := make(chan struct{})
	s.wg.Go(func() {
		defer close(served)
		if serveErr := srv.Serve(serveCtx, ln); serveErr != nil {
			slog.Warn("assistant: one-off tool socket stopped", "member", m.id, "error", serveErr)
		}
	})
	defer func() {
		endServe()
		<-served
	}()

	var (
		exec       runtime.ManagedExec
		sess       *acphost.Session
		owned      bool
		startedErr error
	)
	// Stopping the adapter and removing the container each get half the
	// teardown, and a quarter second however short the deadline.
	step := max(teardown/2, 250*time.Millisecond)
	stopAdapter := sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), step)
		defer cancel()
		defer func() { _ = exec.Detach() }()
		if _, stopErr := exec.Stop(ctx, min(stopGrace, step/2)); stopErr != nil && !errors.Is(stopErr, runtime.ErrNotFound) {
			slog.Warn("assistant: stop the one-off's adapter; removing its container stops it", "member", m.id, "error", stopErr)
		}
	})
	defer func() {
		if !owned {
			return
		}
		if sess != nil {
			_ = sess.Close()
		}
		if exec != nil {
			stopAdapter()
		}
		endServe()
		cleanup, cancel := context.WithTimeout(context.Background(), step)
		defer cancel()
		if stopErr := s.cfg.Host.StopAssistantContainers(cleanup, m.id); stopErr != nil {
			// The container may still write the session, so it stays
			// recorded for the next one-off or StopOneOffExec to delete.
			if result.Ended == OneOffDone {
				result.Ended = OneOffFailed
			}
			result.Error = strings.TrimPrefix(result.Error+"; ", "; ") + "remove the one-off's container: " + stopErr.Error()
			return
		}
		// Left recorded on failure: the next one-off or StopOneOffExec
		// deletes it.
		if removeErr := s.removeOneOffSession(m.id); removeErr != nil {
			slog.Warn("assistant: delete the one-off's session", "member", m.id, "error", removeErr)
		}
		if measureErr := s.cfg.Host.MeasureAssistantDisk(m.id); measureErr != nil {
			slog.Warn("assistant: measure the Assistant's files after a one-off ended; the next start measures them", "member", m.id, "error", measureErr)
		}
		s.spawn(func() {
			ctx, cancel := context.WithTimeout(s.ctx, startTimeout)
			defer cancel()
			if prepareErr := s.prepare(ctx, m.id); prepareErr != nil && s.ctx.Err() == nil {
				slog.Warn("assistant: prepare a container for the next start; it creates its own", "member", m.id, "error", prepareErr)
			}
		})
	}()
	start, cancel := context.WithTimeout(run, startTimeout)
	defer cancel()
	exec, err = s.cfg.Host.StartAssistantExec(start, m.id, agent, "", runtime.ExecSpec{
		Argv: launch.Argv, CreationKey: oneOffKeyPrefix(m.id) + rand.Text(),
		Env: append([]string{"CLOUDFIELD_ASSISTANT=1", "NO_BROWSER=1"}, launch.Env...),
		Created: func(identity runtime.ExecIdentity) error {
			owned = true
			// A prompt sent while the adapter was made ready goes first.
			if busyErr := s.refuseWaiting(run, m); busyErr != nil {
				return busyErr
			}
			if spec.Started == nil {
				return nil
			}
			encoded, encodeErr := json.Marshal(identity)
			if encodeErr != nil {
				return fmt.Errorf("assistant: encode the adapter's identity: %w", encodeErr)
			}
			// A Started that outlasts the stop by callbackGrace no longer
			// holds the one-off; the command never starts.
			started := make(chan error, 1)
			go func() { started <- spec.Started(string(encoded)) }()
			select {
			case startedErr = <-started:
			case <-run.Done():
				select {
				case startedErr = <-started:
				case <-time.After(callbackGrace):
					return context.Cause(run)
				}
			}
			return startedErr
		},
	}, func() {})
	if err != nil {
		// A failed Started is reported however the one-off ended.
		if owned && startedErr == nil && run.Err() != nil {
			return ended(run), nil, nil
		}
		return OneOffResult{}, nil, fmt.Errorf("assistant: start %s: %w", launch.Argv[0], err)
	}
	// Read before the stop is armed: stopping detaches the exec, which
	// drops its attachment.
	att := exec.Attachment()
	defer context.AfterFunc(run, stopAdapter)()
	// From here the one-off started: a failure is how it ended.
	failed := func(err error) OneOffResult {
		if run.Err() != nil {
			return ended(run)
		}
		return OneOffResult{Ended: OneOffFailed, Error: err.Error()}
	}
	stderr := &tail{max: stderrTail}
	go func() { _, _ = io.Copy(stderr, att.Stderr()) }()
	idle := make(chan acphost.TurnState, 16)
	written := make(chan promptWrite, 1)
	var spendMu sync.Mutex
	var spend acphost.Spend
	profile, _ := harness.Lookup(agent)
	cfg := acphost.Config{
		DurableHistory: s.cfg.DurableHistory,
		LogPath:        logPath,
		Cwd:            scheduler.AssistantCwd,
		MCPServers: []acp.McpServer{{Stdio: &acp.McpServerStdio{
			Name: "cloudfield", Command: coordtransport.BinaryPath, Env: []acp.EnvVariable{},
			Args: []string{"mcp", "--assistant", "--socket", path.Join(coordtransport.AssistantMountDir, scheduler.AssistantOneOffSocket), "--methods", strings.Join(spec.Methods, ",")},
		}}},
		Logger: slog.Default().With("assistant", m.id, "one_off", spec.Ref),
		OnState: func(st acphost.TurnState) {
			if !st.Working && st.Tasks == 0 {
				select {
				case idle <- st:
				default:
				}
			}
		},
		OnSpend: func(sp acphost.Spend) {
			spendMu.Lock()
			spend = sp
			spendMu.Unlock()
		},
		OnPromptWritten: func(turn int64, err error) {
			select {
			case written <- promptWrite{turn, err}:
			default:
			}
		},
		HiddenSubagents: profile.Capabilities.HiddenSubagents,
		ClaudeOptions:   launch.ClaudeOptions,
		DenyTools:       scheduler.AssistantDeniedTools,
		DenyReason:      "the Assistant has no timers of its own",
	}
	if sess, err = scheduler.StartAssistantSession(start, s.cfg.Host, m.id, agent, att.Stdout(), att.Stdin(), cfg); err != nil {
		sess = nil
		return failed(fmt.Errorf("assistant: open the %s one-off session%s: %w", agent, stderr.suffix(), err)), nil, nil
	}
	if err = s.markOneOffSession(m.id, agent, sess.SessionID()); err != nil {
		return failed(err), nil, nil
	}
	if sess.State().Mode != launch.Mode {
		if err = sess.SetMode(start, launch.Mode); err != nil {
			return failed(fmt.Errorf("assistant: set the %q mode: %w", launch.Mode, err)), nil, nil
		}
	}
	// Sent decides before the prompt is written: its refusal writes nothing.
	// A one-off that ends while Sent decides writes nothing and leaves its
	// result to the caller.
	if spec.Sent != nil {
		sent := make(chan error, 1)
		go func() { sent <- spec.Sent() }()
		select {
		case sentErr := <-sent:
			if sentErr != nil {
				return OneOffResult{}, nil, sentErr
			}
		case <-run.Done():
			return ended(run), sent, nil
		}
	}
	prompted := make(chan error, 1)
	go func() {
		_, promptErr := sess.Prompt(run, []acp.ContentBlock{acp.TextBlock(spec.Prompt)}, false, nil)
		prompted <- promptErr
	}()
	wrote := (<-chan promptWrite)(written)
	var turn int64
	// take handles the write's result: the turns that end from then on
	// belong to the prompt.
	take := func(w promptWrite) (OneOffResult, bool) {
		wrote = nil
		if w.err != nil {
			return failed(fmt.Errorf("assistant: write the one-off's prompt: %w", w.err)), true
		}
		turn = w.turn
		return OneOffResult{}, false
	}
	var res OneOffResult
	for over := false; !over; {
		// The write's result goes first: a prompt written as the one-off
		// ends still names its turn.
		select {
		case w := <-wrote:
			res, over = take(w)
			continue
		default:
		}
		select {
		case w := <-wrote:
			res, over = take(w)
		case promptErr := <-prompted:
			prompted = nil
			if promptErr == nil || run.Err() != nil {
				continue
			}
			over = true
			if message, ok := acphost.UsageLimit(promptErr); ok {
				res = OneOffResult{Ended: OneOffUsageLimit, Error: message}
			} else {
				res = failed(fmt.Errorf("assistant: send the one-off's prompt%s: %w", stderr.suffix(), promptErr))
				res.Unsent = errors.Is(promptErr, acphost.ErrPromptUnsent)
			}
		case st := <-idle:
			if wrote != nil || st.Turn < turn {
				continue
			}
			over = true
			res.Ended, res.Error = idleEnd(st)
			if run.Err() != nil {
				res = ended(run)
			}
		case <-run.Done():
			over, res = true, ended(run)
		case <-sess.Done():
			over = true
			res = OneOffResult{Ended: OneOffFailed, Error: "the adapter exited" + stderr.suffix()}
			if prompted != nil {
				select {
				case promptErr := <-prompted:
					res.Unsent = errors.Is(promptErr, acphost.ErrPromptUnsent)
				case <-time.After(callbackGrace):
				}
			}
			// The stop at the end of run ends the adapter too.
			if run.Err() != nil {
				res = ended(run)
			}
		}
	}
	// A prompt the agent took before the one-off ended still names its
	// turn: the write returns at once after the agent read it.
	if wrote != nil {
		select {
		case w := <-wrote:
			take(w)
		default:
			if run.Err() == nil {
				select {
				case w := <-wrote:
					take(w)
				case <-time.After(callbackGrace):
				}
			}
		}
	}
	page, err := sess.Log().History(math.MaxInt64, protocol.ACPHistoryMaxLimit)
	switch {
	case err == nil:
		_, res.Reply, _ = turnText(page.Items, turn)
	case res.Ended == OneOffDone:
		res.Ended, res.Error = OneOffFailed, "read the reply: "+err.Error()
	}
	spendMu.Lock()
	res.Spend = spend
	spendMu.Unlock()
	return res, nil, nil
}

// promptWrite is how the write of a one-off's prompt returned.
type promptWrite struct {
	turn int64
	err  error
}

// ended is the result of a one-off that run ended.
func ended(run context.Context) OneOffResult {
	switch cause := context.Cause(run); {
	case errors.Is(cause, errOneOffDeadline):
		return OneOffResult{Ended: OneOffDeadline}
	case errors.Is(cause, errOneOffStopped), errors.Is(cause, context.Canceled):
		return OneOffResult{Ended: OneOffCancelled}
	default:
		return OneOffResult{Ended: OneOffCancelled, Error: cause.Error()}
	}
}

// idleEnd is how the turn that went idle with st ended.
func idleEnd(st acphost.TurnState) (OneOffEnd, string) {
	if message, ok := acphost.UsageLimit(st.Failed); ok {
		return OneOffUsageLimit, message
	}
	switch {
	case st.Failed != nil:
		return OneOffFailed, st.Failed.Error()
	case st.Reason == "cancelled":
		return OneOffCancelled, "the agent stopped the turn"
	case st.Reason == "interrupted":
		return OneOffFailed, "the turn was interrupted before it finished"
	case st.Reason != "" && st.Reason != "end_turn":
		return OneOffFailed, "the agent stopped: " + st.Reason
	case st.Unrecorded != nil:
		return OneOffFailed, "record the reply: " + st.Unrecorded.Error()
	}
	return OneOffDone, ""
}

// oneOffLog is where spec's item log goes, under the member's one-offs
// directory, from which logs older than oneOffLogKeep are removed.
func (s *Service) oneOffLog(id domain.MemberID, spec OneOffSpec) (string, error) {
	dir := filepath.Join(s.cfg.Dir, string(id), "one-offs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("assistant: create the one-off log directory: %w", err)
	}
	if err := pruneOneOffLogs(dir, time.Now()); err != nil {
		return "", err
	}
	return filepath.Join(dir, string(spec.Kind)+"-"+spec.Ref+".items.jsonl"), nil
}

// PruneOneOffLogs removes every member's one-off logs older than
// oneOffLogKeep at now.
func (s *Service) PruneOneOffLogs(now time.Time) error {
	dirs, err := filepath.Glob(filepath.Join(s.cfg.Dir, "*", "one-offs"))
	if err != nil {
		return fmt.Errorf("assistant: find the one-off logs: %w", err)
	}
	var errs []error
	for _, dir := range dirs {
		errs = append(errs, pruneOneOffLogs(dir, now))
	}
	return errors.Join(errs...)
}

func pruneOneOffLogs(dir string, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("assistant: read the one-off logs: %w", err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("assistant: read a one-off log: %w", err)
		}
		if now.Sub(info.ModTime()) <= oneOffLogKeep {
			continue
		}
		if err = os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("assistant: remove an old one-off log: %w", err)
		}
	}
	return nil
}

// oneOffSessionPath records the session of the member's one-off until its
// files are deleted.
func oneOffSessionPath(dir string, id domain.MemberID) string {
	return filepath.Join(dir, string(id), "one-off-session.json")
}

type oneOffSession struct {
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
}

// markOneOffSession records the one-off's session before the agent can
// write it, so a server that stops before the end deletes it later.
func (s *Service) markOneOffSession(id domain.MemberID, agent, sessionID string) error {
	encoded, err := json.Marshal(oneOffSession{Agent: agent, SessionID: sessionID})
	if err != nil {
		return fmt.Errorf("assistant: encode the one-off's session: %w", err)
	}
	if err = os.WriteFile(oneOffSessionPath(s.cfg.Dir, id), encoded, 0o600); err != nil {
		return fmt.Errorf("assistant: record the one-off's session: %w", err)
	}
	return nil
}

// removeOneOffSession deletes the files of the member's recorded one-off
// session from their Assistant home, then the record. A record it cannot
// read is removed with its error.
func (s *Service) removeOneOffSession(id domain.MemberID) error {
	record := oneOffSessionPath(s.cfg.Dir, id)
	encoded, err := os.ReadFile(record)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("assistant: read the one-off's session: %w", err)
	}
	var rec oneOffSession
	if err = json.Unmarshal(encoded, &rec); err != nil {
		return errors.Join(fmt.Errorf("assistant: decode the one-off's session: %w", err), os.Remove(record))
	}
	profile, ok := harness.Lookup(rec.Agent)
	if !ok {
		return errors.Join(fmt.Errorf("assistant: the one-off's session names agent %q", rec.Agent), os.Remove(record))
	}
	home, err := os.OpenRoot(scheduler.AssistantHomeDir(s.cfg.Dir, id))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("assistant: open the Assistant's home: %w", err)
	default:
		err = memberhome.RemoveConversationIn(home, id, profile, rec.SessionID, time.Time{})
		_ = home.Close()
		if err != nil {
			return fmt.Errorf("assistant: delete the one-off's session: %w", err)
		}
	}
	if err = os.Remove(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("assistant: forget the one-off's session: %w", err)
	}
	return nil
}

// StopOneOffExec stops an adapter a one-off of an earlier server process
// started, removes the member's Assistant containers and deletes the
// one-off's session. With an empty identity it skips the adapter. The
// containers stay while anything else of the member's Assistant runs or is
// recorded: its start replaced the one-off's container. A failed step does
// not skip the others. While another operation of the member's Assistant
// runs it returns ErrOneOffBusy, and the caller tries again.
func (s *Service) StopOneOffExec(ctx context.Context, id domain.MemberID, execIdentity string) error {
	var errs []error
	if execIdentity != "" {
		var identity runtime.ExecIdentity
		if err := json.Unmarshal([]byte(execIdentity), &identity); err != nil {
			errs = append(errs, fmt.Errorf("assistant: decode the one-off's adapter: %w", err))
		} else if !strings.HasPrefix(identity.CreationKey, oneOffKeyPrefix(id)) {
			return fmt.Errorf("assistant: the recorded adapter %s is not member %s's one-off", identity.CreationKey, id)
		} else if err = s.cfg.Host.StopAssistantExec(ctx, identity); err != nil {
			errs = append(errs, fmt.Errorf("assistant: %w", err))
		}
	}
	m := s.member(id)
	if !m.op.TryLock() {
		return errors.Join(append(errs, ErrOneOffBusy)...)
	}
	defer m.op.Unlock()
	m.mu.Lock()
	kept := m.liveLocked() != nil
	m.mu.Unlock()
	row, err := s.cfg.Store.GetAssistantSession(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return errors.Join(append(errs, fmt.Errorf("assistant: read the recorded adapter: %w", err))...)
	case row.ExecIdentity != "":
		kept = true
	}
	if kept {
		return errors.Join(append(errs, s.removeOneOffSession(id))...)
	}
	if err = s.cfg.Host.StopAssistantContainers(ctx, id); err != nil {
		return errors.Join(append(errs, fmt.Errorf("assistant: remove the Assistant's containers: %w", err))...)
	}
	return errors.Join(append(errs, s.removeOneOffSession(id))...)
}

// oneOffKeyPrefix starts the creation key of each of the member's one-off
// adapters.
func oneOffKeyPrefix(id domain.MemberID) string {
	return "assistant-one-off-" + string(id) + "-"
}
