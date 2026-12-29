package scheduler

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// sudoTimeout is how long a sudo command waits for a person; the message
// that withdraws it says so.
const sudoTimeout = 10 * time.Minute

// ErrSudoNotPending is a decision on a sudo request that no longer waits.
var ErrSudoNotPending = errors.New("no such sudo request waits: it was decided, its command's caller went away, or it timed out")

// sudoRestarted refuses a command whose session's sandbox stopped or was
// replaced after it asked.
const sudoRestarted = "the session's sandbox stopped since this command asked, so its request was withdrawn"

// sudoRequest is one sudo command waiting for a person. DecideSudo sends
// decision when it removes the request from its run's set, both under
// Scheduler.mu, so a request missing from the set has its decision sent.
type sudoRequest struct {
	input    domain.RunInputRequest
	opened   time.Time
	command  string
	decision chan sudoDecision
}

type sudoDecision struct {
	allow bool
	by    string
	// withdrawn refuses the command with this message instead.
	withdrawn string
}

func sudoRefused(message string) error {
	return &protocol.Error{Code: protocol.CodeDenied, Message: message}
}

// Sudo runs a Default run's sudo command once a person allows it, or at once
// while the workspace setup script runs, and reports its exit code. from is
// when the command's connection was accepted: one accepted before the
// sandbox last stopped or was replaced is refused. A refusal is a
// *protocol.Error whose message the shim prints after "sudo: ".
func (s *Scheduler) Sudo(ctx context.Context, id domain.RunID, from time.Time, p protocol.RunSudoParams, stdin []byte, stdout, stderr io.Writer) (int, error) {
	rt, ok := s.cfg.Runtime.(runtime.SudoRuntime)
	if !ok {
		return 0, errors.New("scheduler: this runtime cannot run a sudo command")
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("scheduler: read session %s: %w", id, err)
	}
	switch run.Permission {
	case domain.PermissionIsolated:
		return 0, sudoRefused("an isolated session cannot run commands as root")
	case domain.PermissionRoot:
		return 0, sudoRefused("a root session's sudo is the image's own, at /usr/bin/sudo")
	}
	s.mu.Lock()
	entry := s.runs[id]
	var cid runtime.ID
	if entry != nil && !entry.status.Terminal() {
		cid = entry.containerID
	}
	s.mu.Unlock()
	if cid == "" {
		return 0, fmt.Errorf("%w: session %s", ErrNoLiveEnvironment, id)
	}
	if !rt.SettingUp(cid) {
		if p.NonInteractive {
			return 0, sudoRefused("a person must allow this command; -n cannot wait for one")
		}
		if err = s.awaitSudo(ctx, entry, from, p); err != nil {
			return 0, err
		}
	}
	s.mu.Lock()
	stale := !from.After(entry.sandboxFrom)
	s.mu.Unlock()
	if stale {
		return 0, sudoRefused(sudoRestarted)
	}
	code, err := rt.ExecAttached(ctx, cid, runtime.AttachedExec{
		Argv: p.Argv, WorkingDir: p.Dir, User: cmp.Or(p.User, "0:0"),
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
	if err != nil {
		return 0, fmt.Errorf("scheduler: run the sudo command: %w", err)
	}
	return code, nil
}

// awaitSudo raises p as one of the run's pending requests and returns once a
// person allows it. from is when p's connection was accepted.
func (s *Scheduler) awaitSudo(ctx context.Context, entry *supervised, from time.Time, p protocol.RunSudoParams) error {
	quoted := make([]string, len(p.Argv))
	for i, arg := range p.Argv {
		quoted[i] = shellquote.Quote(arg)
	}
	as := "as " + shellquote.Quote(cmp.Or(p.User, "root")) + " in " + shellquote.Quote(p.Dir) + ": " + strings.Join(quoted, " ")
	req := &sudoRequest{
		input: domain.RunInputRequest{
			ID: domain.SudoRequestPrefix + strings.ToLower(rand.Text()), SessionID: domain.SudoSessionID,
			Kind: "permission", Title: "Run " + as,
		},
		command:  as,
		decision: make(chan sudoDecision, 1),
	}
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.status.Terminal() {
		s.mu.Unlock()
		return fmt.Errorf("%w: session %s", ErrNoLiveEnvironment, entry.runID)
	}
	if !from.After(entry.sandboxFrom) {
		s.mu.Unlock()
		return sudoRefused(sudoRestarted)
	}
	// Stamped where it joins the set, so the order and the ages agree.
	req.opened = time.Now().UTC()
	entry.sudo = append(entry.sudo, req)
	err := s.sudoChangedLocked(ctx, entry)
	s.mu.Unlock()
	if err != nil {
		s.withdrawSudo(ctx, entry, req)
		return fmt.Errorf("scheduler: show the sudo request: %w", err)
	}
	timer := time.NewTimer(s.sudoWait)
	defer timer.Stop()
	var d sudoDecision
	select {
	case d = <-req.decision:
	case <-ctx.Done():
		s.withdrawSudo(ctx, entry, req)
		return ctx.Err()
	case <-timer.C:
		var decided bool
		if d, decided = s.withdrawSudo(ctx, entry, req); !decided {
			return sudoRefused("nobody allowed this command within 10 minutes")
		}
	}
	if d.withdrawn != "" {
		return sudoRefused(d.withdrawn)
	}
	if !d.allow {
		return sudoRefused(d.by + " denied this command")
	}
	return nil
}

// withdrawSudo takes req back unless a decision took it first, and then
// reports that decision.
func (s *Scheduler) withdrawSudo(ctx context.Context, entry *supervised, req *sudoRequest) (sudoDecision, bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(entry.sudo, req)
	if i < 0 {
		return <-req.decision, true
	}
	entry.sudo = slices.Delete(entry.sudo, i, i+1)
	if err := s.sudoChangedLocked(ctx, entry); err != nil {
		slog.Warn("scheduler: publish a withdrawn sudo request", "run", entry.runID, "error", err)
	}
	return sudoDecision{}, false
}

// dropSudoLocked withdraws every sudo request of entry, whose sandbox's
// processes ended: a connection that outlived them no longer stands for
// whoever asked. A command from a connection accepted before now is
// refused. It reports whether it withdrew any. The caller holds s.mu.
func dropSudoLocked(entry *supervised, why string) bool {
	entry.sandboxFrom = time.Now()
	if len(entry.sudo) == 0 {
		return false
	}
	for _, req := range entry.sudo {
		req.decision <- sudoDecision{withdrawn: why}
	}
	entry.sudo = nil
	entry.inputPublishPending = true
	return true
}

// stopSandbox stops entry's sandbox cid, ending its processes. Only a stop
// that succeeded withdraws their sudo requests: after a failed one, the
// processes that asked can still be running.
func (s *Scheduler) stopSandbox(ctx context.Context, entry *supervised, cid runtime.ID) error {
	if err := s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil {
		return err
	}
	s.mu.Lock()
	s.sandboxStoppedLocked(ctx, entry)
	s.mu.Unlock()
	return nil
}

// sandboxStoppedLocked withdraws the sudo requests of entry, whose sandbox
// stopped, and publishes the emptied set. The caller holds s.mu.
func (s *Scheduler) sandboxStoppedLocked(ctx context.Context, entry *supervised) {
	if !dropSudoLocked(entry, sudoRestarted) {
		return
	}
	if err := s.sudoChangedLocked(ctx, entry); err != nil {
		slog.Warn("scheduler: publish the sudo requests a stopped sandbox withdrew", "run", entry.runID, "error", err)
	}
}

// DecideSudo answers run's sudo request for member; the first decision wins.
// A request of a session that is closing, closed or being stopped is refused
// and kept: a Relaunch that thaws its agent shows it again. Whether member
// may allow it is the caller's to check.
func (s *Scheduler) DecideSudo(ctx context.Context, run domain.RunID, request string, allow bool, member domain.MemberID) error {
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return fmt.Errorf("scheduler: read member %s: %w", member, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return ErrSudoNotPending
	}
	i := slices.IndexFunc(entry.sudo, func(r *sudoRequest) bool { return r.input.ID == request })
	if i < 0 {
		return ErrSudoNotPending
	}
	var ending string
	switch {
	case entry.status.Terminal():
		ending = "closed"
	case entry.end != nil:
		ending = "closing"
	case entry.stopping || entry.finalizing:
		ending = "being stopped"
	}
	if ending != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("session %s is %s, so its sudo request cannot be answered", run, ending)}
	}
	req := entry.sudo[i]
	entry.sudo = slices.Delete(entry.sudo, i, i+1)
	req.decision <- sudoDecision{allow: allow, by: m.DisplayName}
	verb := "denied"
	if allow {
		verb = "allowed"
	}
	s.publish(ctx, events.Event{WorkspaceID: entry.workspaceID, RunID: run, ActorID: member,
		Payload: events.TimelinePayload{Kind: events.TimelineNote, Message: verb + " sudo " + req.command, AgentNamed: true}})
	if err = s.sudoChangedLocked(ctx, entry); err != nil {
		return fmt.Errorf("scheduler: %s the sudo request, then could not publish the session's pending requests: %w", verb, err)
	}
	return nil
}

// sudoChangedLocked publishes the run's pending set and activity after its
// sudo requests changed. The caller must hold s.mu.
func (s *Scheduler) sudoChangedLocked(ctx context.Context, entry *supervised) error {
	if s.runs[entry.runID] != entry || entry.status.Terminal() {
		return nil
	}
	entry.inputPublishPending = true
	return errors.Join(s.refreshActivityLocked(ctx, entry), s.publishPendingInputLocked(ctx, entry))
}
