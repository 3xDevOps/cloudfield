package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	// appServerConnectTimeout outlasts the bridge's wait for a cold
	// app-server.
	appServerConnectTimeout = 90 * time.Second
	appServerReconnectDelay = time.Second
	appServerFailedReason   = "codex app-server unavailable: "
	appServerAskingReason   = "waiting for your answer in the terminal"
)

// heldCodexWait, from the agent's start, outlasts the app-server's wait to
// listen and the connect after it.
var heldCodexWait = 120 * time.Second

var (
	errAppServerPaused      = errors.New("the container is paused")
	ErrAppServerUnavailable = errors.New("scheduler: the session's Codex app-server is not connected")
)

// appServerDriver hosts a Standard Codex run. The primary PTY runs Codex's
// terminal attached to its app-server (codexapp.Launch), and a bridge exec
// beside it is the server's JSON-RPC client of that app-server: the run
// reports its turns through it and takes mail and messages as turns or
// steers. Without a client, the driver is the tui driver.
type appServerDriver struct {
	tuiDriver
	s *Scheduler

	mu     sync.Mutex
	closed bool
	runs   map[domain.RunID]*appServerRun
}

type appServerRun struct {
	// ready is closed once connecting settles; client is nil if it failed.
	ready    chan struct{}
	client   *codexapp.Client
	exec     runtime.ManagedExec
	stopping bool
	// ctx ends with the connection, so a report still waiting for a
	// provisioning run is dropped once a newer connection replaces it.
	ctx    context.Context
	cancel context.CancelFunc
	// pending are the statuses not yet reported, which one reporter at a
	// time hands on in order.
	pending   []threadStatus
	reporting bool
}

type threadStatus struct {
	thread string
	status codexapp.Status
}

func newAppServerDriver(s *Scheduler) *appServerDriver {
	return &appServerDriver{tuiDriver: tuiDriver{pty: s.cfg.PTY, s: s}, s: s, runs: make(map[domain.RunID]*appServerRun)}
}

func (d *appServerDriver) Start(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	if err := d.tuiDriver.Start(ctx, entry, att); err != nil {
		return err
	}
	d.connect(entry, nil)
	return nil
}

func (d *appServerDriver) Resume(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	return d.Start(ctx, entry, att)
}

func (d *appServerDriver) Stop(ctx context.Context, run domain.RunID) error {
	d.disconnect(run)
	return d.tuiDriver.Stop(ctx, run)
}

func (d *appServerDriver) disconnect(run domain.RunID) {
	d.mu.Lock()
	r := d.runs[run]
	delete(d.runs, run)
	d.mu.Unlock()
	if r != nil {
		d.close(r)
	}
}

// Deliver never types into the terminal: a message reaches Codex only
// through its app-server, and is refused while no connection has one main
// conversation to take it. A connected Codex with none yet, within the wait
// from the agent's start, holds it as one held for the agent.
func (d *appServerDriver) Deliver(ctx context.Context, run *domain.Run, member *domain.Member, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	d.s.mu.Lock()
	entry := d.s.runs[run.ID]
	d.s.mu.Unlock()
	if entry == nil {
		return "", fmt.Errorf("%w: the session has no live sandbox", ptyhost.ErrNoSession)
	}
	held := parkedPrompt{ctx: context.WithoutCancel(ctx), run: run, member: member, prompt: prompt, steer: steer, delivered: delivered}
	if d.s.park(held, func() bool { return d.s.agentNotRunning(run.ID) }) {
		return acphost.OutcomeQueued, nil
	}
	wait, cancel := context.WithTimeout(ctx, acpSteerTimeout)
	client := d.await(wait, entry)
	cancel()
	var write func(context.Context, string) error
	if client != nil {
		write = client.Send
	}
	// Codex loads the conversation it resumes after its start. The read that
	// holds the message is the one it is sent on.
	if client != nil && d.s.codexWaits(run.ID) {
		read, cancelRead := context.WithTimeout(ctx, acpSteerTimeout)
		thread, err := client.Conversation(read)
		cancelRead()
		if errors.Is(err, codexapp.ErrNoneLoaded) {
			d.s.park(held, func() bool { return true })
			d.s.unpark(run.ID)
			return acphost.OutcomeQueued, nil
		}
		write = func(ctx context.Context, text string) error {
			if err != nil {
				return err
			}
			return client.SendTo(ctx, thread, text)
		}
	}
	// The room delivers it under the session's control admission.
	return "", d.send(ctx, write, run, member, prompt)
}

// send takes prompt's message and hands it to write, nil without a client.
func (d *appServerDriver) send(ctx context.Context, write func(context.Context, string) error, run *domain.Run, member *domain.Member, prompt domain.AgentPrompt) error {
	switch err := ctx.Err(); {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: timed out", codexapp.ErrNoConversation)
	case err != nil:
		return fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	if write == nil {
		return codexapp.ErrNoConversation
	}
	text, sent := prompt.TextWithAttachments(), time.Now().UTC()
	if err := d.s.take(prompt.MessageID); err != nil {
		return err
	}
	if err := write(ctx, text); err != nil {
		return err
	}
	d.s.confirm(prompt.MessageID)
	if err := d.s.answerReached(run.ID, sent); err != nil {
		slog.Warn("scheduler: a member's message reached the agent", "run", run.ID, "error", err)
	}
	return d.pty.Annotate(context.WithoutCancel(ctx), ptyhost.RunSession(run.ID), member.DisplayName, member.Color, text)
}

// awaitConversation waits until entry's connection has one main
// conversation, deadline passes or stop says the session shut.
func (d *appServerDriver) awaitConversation(entry *supervised, deadline time.Time, stop func() bool) {
	ctx, cancel := context.WithDeadline(d.s.superCtx, deadline)
	defer cancel()
	for !stop() {
		if client := d.await(ctx, entry); client != nil {
			if _, err := client.Conversation(ctx); err == nil {
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(appServerReconnectDelay):
		}
	}
}

// deliverHeld hands a person's message held for a Standard Codex session to
// its connection, under the session's control admission, and tells its
// sender what became of it, waiting for a connection until deadline. A
// write whose answer is lost may have reached Codex.
func (d *appServerDriver) deliverHeld(p parkedPrompt, deadline time.Time) {
	d.s.mu.Lock()
	entry := d.s.runs[p.run.ID]
	d.s.mu.Unlock()
	err := acphost.ErrClosed
	if entry != nil {
		if err = d.s.endRunWaits(p.ctx, p.run.ID, "a person sent a new prompt"); err != nil {
			err = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
		} else {
			err = d.s.admit(p.run.ID)(func() error {
				// Nothing is sent once the wait ends or the server stops.
				wait, cancel := context.WithDeadline(d.s.superCtx, deadline)
				defer cancel()
				var write func(context.Context, string) error
				if client := d.await(wait, entry); client != nil {
					write = client.Send
				}
				sendErr := d.send(wait, write, p.run, p.member, p.prompt)
				if sendErr != nil && !errors.Is(sendErr, domain.ErrPromptNotSent) && !errors.Is(sendErr, acphost.ErrNotTaken) {
					return fmt.Errorf("%w: %w", acphost.ErrPromptUnaccepted, sendErr)
				}
				return sendErr
			})
		}
	}
	if p.delivered != nil {
		p.delivered(err)
	}
}

// await is the run's live client, once the connection in progress settles,
// until ctx ends. A connection that settled without one is dialed again
// once; callers that find it so join that one attempt.
func (d *appServerDriver) await(ctx context.Context, entry *supervised) *codexapp.Client {
	redialed := false
	for {
		d.mu.Lock()
		r := d.runs[entry.runID]
		d.mu.Unlock()
		if r == nil {
			return nil
		}
		select {
		case <-r.ready:
		default:
			select {
			case <-r.ready:
			case <-ctx.Done():
				return nil
			}
		}
		if client := d.live(r); client != nil {
			return client
		}
		d.mu.Lock()
		current := d.runs[entry.runID] == r
		d.mu.Unlock()
		if current {
			if redialed {
				return nil
			}
			redialed = true
			d.connect(entry, r)
		}
	}
}

// wake hands mail or a report reminder to the run's terminal. A turn it
// starts is the server's, which does not answer a question the run shows.
// Mail joins a running turn. A reminder does not: a turn that started after
// the one it asks about reports its own end.
func (d *appServerDriver) wake(ctx context.Context, run domain.RunID, prompt string, reminder bool) error {
	client := d.connected(run)
	if client == nil {
		return ErrAppServerUnavailable
	}
	send := client.Send
	if reminder {
		send = client.StartTurn
	}
	d.serverTurn(run, true)
	err := send(ctx, prompt)
	if err != nil {
		d.serverTurn(run, false)
	}
	return err
}

func (d *appServerDriver) serverTurn(run domain.RunID, on bool) {
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	entry := d.s.runs[run]
	if entry == nil || entry.serverTurn == on {
		return
	}
	entry.serverTurn = on
	if err := d.s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: persist the run's mail turn", "run", run, "error", err)
	}
}

func (d *appServerDriver) live(r *appServerRun) *codexapp.Client {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.stopping || r.client == nil {
		return nil
	}
	select {
	case <-r.client.Done():
		return nil
	default:
		return r.client
	}
}

// connected is the run's live client once it follows a thread, which takes
// mail as a turn when idle and as a steer mid-turn.
func (d *appServerDriver) connected(run domain.RunID) *codexapp.Client {
	d.mu.Lock()
	r := d.runs[run]
	d.mu.Unlock()
	if r == nil {
		return nil
	}
	select {
	case <-r.ready:
	default:
		return nil
	}
	if client := d.live(r); client != nil && client.Thread() != "" {
		return client
	}
	return nil
}

// resumeAfterPause connects a run whose last attempt failed, as one does
// while its container is paused. A client that connected and then ended
// had its terminal exit.
func (d *appServerDriver) resumeAfterPause(entry *supervised) {
	d.mu.Lock()
	r := d.runs[entry.runID]
	d.mu.Unlock()
	if r != nil {
		select {
		case <-r.ready:
			d.mu.Lock()
			connected := r.client != nil
			d.mu.Unlock()
			if connected {
				return
			}
		default:
			return
		}
	}
	d.connect(entry, r)
}

// connect replaces the run's connection, or with replaces set, only that
// one if it is still the run's.
func (d *appServerDriver) connect(entry *supervised, replaces *appServerRun) {
	r := &appServerRun{ready: make(chan struct{})}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	d.mu.Lock()
	old := d.runs[entry.runID]
	if d.closed || replaces != nil && (old != replaces || replaces.stopping) {
		d.mu.Unlock()
		r.cancel()
		return
	}
	// Either a sender or the bridge watcher can win the redial. Only
	// the winner records the disconnect, once it knows if Codex exited.
	lost := replaces != nil && old.client != nil
	d.runs[entry.runID] = r
	d.mu.Unlock()
	if old != nil {
		d.close(old)
	}
	contain.Go("follow a Codex app-server", string(entry.runID), func() { d.serve(entry, r, lost) }, func(err error) {
		d.close(r)
		d.s.SessionUnhandled(entry.runID, "Codex app-server", err)
	})
}

func (d *appServerDriver) serve(entry *supervised, r *appServerRun, lost bool) {
	var client *codexapp.Client
	var exec runtime.ManagedExec
	// Contained apart: waiters on r.ready depend on what follows.
	err := contain.Call("connect to a Codex app-server", string(entry.runID), func() (err error) {
		client, exec, err = d.dial(entry, r)
		return err
	})
	d.mu.Lock()
	r.client, r.exec = client, exec
	stopping := r.stopping
	d.mu.Unlock()
	close(r.ready)
	d.s.mu.Lock()
	paused := entry.paused
	d.s.mu.Unlock()
	switch {
	case errors.Is(err, errAppServerPaused) || err != nil && paused:
		return
	case err != nil:
		if stopping {
			return
		}
		slog.Warn("scheduler: connect to the run's Codex app-server", "run", entry.runID, "error", err)
		// A terminal whose agent exited has no app-server, and the session
		// says the agent is not running.
		if runs, syncErr := d.s.syncTerminalNow(r.ctx, entry); syncErr == nil && !runs {
			return
		}
	case stopping:
		d.close(r)
		return
	}
	if lost {
		d.noteLost(entry, r)
	}
	if err != nil {
		d.report(entry, r, agentstatus.Report{State: agentstatus.Idle, Reason: appServerFailedReason + err.Error()})
		return
	}
	if c := d.s.coordinationSeam(); c != nil && c.enabled {
		c.svc.EnhancedSessionOpened(entry.runID)
	}
	<-client.Done()
	d.mu.Lock()
	stopping = r.stopping
	exec, r.exec = r.exec, nil
	d.mu.Unlock()
	if stopping {
		return
	}
	stopBridge(exec)
	// A lost attachment ends the client while the terminal goes on; once the
	// terminal exits, its app-server is gone and the new connect says so.
	time.Sleep(appServerReconnectDelay)
	d.connect(entry, r)
}

func (d *appServerDriver) noteLost(entry *supervised, r *appServerRun) {
	if entry.lockLifecycle(r.ctx) != nil {
		return
	}
	defer entry.lifecycleMu.Unlock()
	d.s.mu.Lock()
	live := d.s.runs[entry.runID] == entry && !entry.finalizing && entry.conversationErr == ""
	d.s.mu.Unlock()
	if live && r.ctx.Err() == nil {
		d.s.noteInterruption(r.ctx, entry.workspaceID, entry.runID, runtime.Failure{Reason: "The connection to the Codex app-server closed. The cause is unknown."})
	}
}

func (d *appServerDriver) dial(entry *supervised, r *appServerRun) (*codexapp.Client, runtime.ManagedExec, error) {
	d.s.mu.Lock()
	cid, paused, session, account, home := entry.containerID, entry.paused, entry.agentSessionID, entry.account, entry.home
	d.s.mu.Unlock()
	if paused {
		return nil, nil, errAppServerPaused
	}
	managed, ok := d.s.cfg.Runtime.(runtime.ManagedExecRuntime)
	if !ok {
		return nil, nil, fmt.Errorf("%w: the runtime cannot run a managed exec", runtime.ErrExecUnavailable)
	}
	ctx, cancel := context.WithTimeout(context.Background(), appServerConnectTimeout)
	defer cancel()
	if account.Login.Added() {
		run, err := d.s.cfg.Store.GetRun(ctx, entry.runID)
		if err != nil {
			return nil, nil, err
		}
		if err = d.s.checkMountedCodex(ctx, run, cid, home); err != nil {
			return nil, nil, err
		}
	}
	exec, err := managed.StartExecPipe(ctx, cid, runtime.ExecSpec{
		Argv: codexapp.BridgeCommand(d.s.containerServer(ctx, cid)), WorkingDir: d.s.cfg.WorktreeMount, CreationKey: "codex-" + rand.Text(),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("start the bridge: %w", err)
	}
	att := exec.Attachment()
	stderr := &tailBuffer{max: acpStderrTail}
	copied := copyStderr(string(entry.runID), stderr, att.Stderr())
	client, err := codexapp.Dial(ctx, att.Stdout(), att.Stdin(), codexapp.Config{
		Session:  session,
		OnStatus: func(thread string, status codexapp.Status) { d.status(entry, r, thread, status) },
	})
	if err != nil {
		stopBridge(exec)
		select {
		case <-copied:
		case <-time.After(time.Second):
		}
		if tail := strings.TrimSpace(stderr.String()); tail != "" {
			err = fmt.Errorf("%w: %s", err, tail)
		}
		return nil, nil, err
	}
	return client, exec, nil
}

func (d *appServerDriver) close(r *appServerRun) {
	d.mu.Lock()
	r.stopping = true
	client, exec := r.client, r.exec
	r.exec = nil
	d.mu.Unlock()
	r.cancel()
	if client != nil {
		_ = client.Close()
	}
	if exec != nil {
		stopBridge(exec)
	}
}

func stopBridge(exec runtime.ManagedExec) {
	ctx, cancel := context.WithTimeout(context.Background(), acpStopGrace+10*time.Second)
	defer cancel()
	if _, err := exec.Stop(ctx, acpStopGrace); err != nil {
		slog.Warn("scheduler: stop the Codex app-server bridge", "exec", exec.Identity().ExecID, "error", err)
	}
	_ = exec.Detach()
}

// status runs on the client's notification loop, so the report, which can
// wait for a provisioning run, runs beside it.
func (d *appServerDriver) status(entry *supervised, r *appServerRun, thread string, status codexapp.Status) {
	d.mu.Lock()
	r.pending = append(r.pending, threadStatus{thread, status})
	if r.reporting {
		d.mu.Unlock()
		return
	}
	r.reporting = true
	d.mu.Unlock()
	contain.Go("report a Codex agent's status", string(entry.runID), func() {
		// A status seen while dialing waits for serve to store the client
		// that reads its thread. A dial that fails stores none, and serve
		// reports that failure instead.
		<-r.ready
		for {
			d.mu.Lock()
			if len(r.pending) == 0 || r.stopping || r.client == nil {
				r.pending, r.reporting = nil, false
				d.mu.Unlock()
				return
			}
			thread, status, client := r.pending[0].thread, r.pending[0].status, r.client
			r.pending = r.pending[1:]
			d.mu.Unlock()
			report := agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle, SessionID: thread}
			switch status {
			case codexapp.Working:
				report = agentstatus.Report{State: agentstatus.Working, SessionID: thread}
			case codexapp.Asking:
				report.Reason = appServerAskingReason
			case codexapp.Failed:
				report.Reason = agentstatus.ReasonFailed
			case codexapp.Idle:
				d.s.mu.Lock()
				working := entry.agentReport.State == agentstatus.Working
				d.s.mu.Unlock()
				// A connection also reports the idle thread it finds, which
				// ends a turn only for a session recorded as working.
				if c := d.s.coordinationSeam(); working && c != nil && c.enabled {
					ctx, cancel := context.WithTimeout(r.ctx, acpSteerTimeout)
					message, interrupted, err := client.LastMessage(ctx, thread)
					if err != nil {
						slog.Warn("scheduler: read a Standard Codex session's last turn", "run", entry.runID, "error", err)
					}
					report.LastMessage, report.Interrupted = message, interrupted
					// Only a turn the agent answered is held: a !command and
					// /compact are completed turns too, with no agent message.
					reminded := false
					if message != "" {
						reminder, holdErr := d.s.HoldTurnEnd(ctx, entry.runID, message)
						if holdErr != nil {
							slog.Warn("scheduler: check the ending turn's report", "run", entry.runID, "error", holdErr)
						}
						if reminder != "" {
							remindErr := c.svc.RemindReport(ctx, entry.runID, reminder)
							if remindErr != nil {
								slog.Info("scheduler: the report reminder was not sent", "run", entry.runID, "error", remindErr)
							}
							reminded = remindErr == nil
						}
					}
					cancel()
					if reminded {
						// The reminder's turn reports its own end.
						continue
					}
				}
			}
			if status == codexapp.Idle || status == codexapp.Failed {
				d.serverTurn(entry.runID, false)
			}
			d.report(entry, r, report)
			// A turn start is where the hooks announced overlapping edits; a
			// turn end retries owed mail.
			if status == codexapp.Idle || status == codexapp.Working {
				if c := d.s.coordinationSeam(); c != nil && c.enabled {
					c.svc.WakeIdle(entry.runID)
				}
			}
		}
	}, func(err error) {
		d.mu.Lock()
		r.pending, r.reporting = nil, false
		d.mu.Unlock()
		d.s.SessionUnhandled(entry.runID, "agent status", err)
	})
}

// report follows conflict policy, as lifecycle reporting does, and only
// while r is the run's connection.
func (d *appServerDriver) report(entry *supervised, r *appServerRun, report agentstatus.Report) {
	d.s.mu.Lock()
	reporter := entry.reporter
	d.s.mu.Unlock()
	d.mu.Lock()
	stale := d.closed || r.stopping
	d.mu.Unlock()
	if stale || reporter != harness.ReporterFull {
		return
	}
	if err := d.s.ReportAgentState(r.ctx, entry.runID, report); err != nil {
		slog.Debug("scheduler: Codex app-server report not applied", "run", entry.runID, "error", err)
	}
}

// shutdown closes every client without reporting, as the end of the server
// process would; each bridge exits with its stdin. It closes them all at
// once, so guests that do not answer hold it up for one bound.
func (d *appServerDriver) shutdown() {
	d.mu.Lock()
	d.closed = true
	runs := make([]*appServerRun, 0, len(d.runs))
	for _, r := range d.runs {
		r.stopping = true
		r.cancel()
		runs = append(runs, r)
	}
	d.mu.Unlock()
	var wg sync.WaitGroup
	for _, r := range runs {
		d.mu.Lock()
		client := r.client
		d.mu.Unlock()
		if client != nil {
			wg.Go(func() { _ = client.Close() })
		}
	}
	wg.Wait()
}
