package scheduler

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/codexapp"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const (
	// acpConnectTimeout bounds starting the adapter and opening its session:
	// a cold npm adapter takes seconds, a hung one must not hold a launch.
	acpConnectTimeout = time.Minute
	// acpReattachTimeout bounds a wake reaching the keeper of the agent its
	// VM was saved with, apart from acpConnectTimeout: a guest still loading
	// its memory after a restore, or short of CPU, takes its time to answer,
	// and the agent it holds is worth the wait.
	acpReattachTimeout = 2 * time.Minute
	// acpLoginTimeout bounds the store and home reads behind a turn's end.
	acpLoginTimeout = 10 * time.Second
	// acpRecoveryWait bounds how long a call waits for recovery.
	acpRecoveryWait = 30 * time.Second
	acpStopGrace    = 3 * time.Second
	acpStderrTail   = 4 << 10
	// acpSteerTimeout bounds a delivery, which runs under the run's
	// admission lock and may wait on the agent's answer to a steer.
	acpSteerTimeout = 15 * time.Second
	// acpLostAgain is how soon after the agent last lost the run's session
	// that losing it again stops the session instead of reopening it, so an
	// agent that drops every session is not reopened in a loop.
	acpLostAgain  = 5 * time.Minute
	oneShotResume = "Cloudfield's server restarted and interrupted your previous turn. Continue the task where you stopped."
)

// Claude Code stored its title within a second of the prompt in every
// traced session.
var acpTitleLookupDelay = 3 * time.Second

// ErrACPNotRunning rejects input for an enhanced run with no live session.
var ErrACPNotRunning = errors.New("scheduler: the Enhanced agent is not running")

// acpDriver hosts an enhanced run: the container's primary PTY is a login
// shell, and the agent's ACP server runs beside it under a keeper, a managed
// exec that owns the adapter's stdio and outlives this server process. The
// acphost session speaks ACP through an attachment to the keeper; a later
// server process attaches anew and adopts the session.
type acpDriver struct {
	s *Scheduler

	mu      sync.Mutex
	closed  bool
	runs    map[domain.RunID]*acpRun
	ops     map[domain.RunID]*opLock
	waiters map[domain.RunID]*waiter
	opening map[domain.RunID]*opening
	ahead   map[domain.RunID]*keeperAhead
	// behind holds the prompts that waited for a turn to end when a save
	// detached the run's session, until the session that adopts it takes
	// them or the run has no agent to take them.
	behind map[domain.RunID][]acphost.Queued
	// rebuilt holds how the checkouts of a session's new sandbox were made,
	// from the start of its driver there until a conversation opens.
	rebuilt   map[domain.RunID]gitengine.Reopened
	reminders sync.WaitGroup
}

// opLock and waiter entries live only while someone holds or waits on them.
type opLock struct {
	mu   sync.Mutex
	refs int
}

type waiter struct {
	ch   chan struct{}
	refs int
}

type acpRun struct {
	session *acphost.Session
	// exec is the keeper's, bridge the exec keeper attaches through, nil
	// when the runtime carries the attachment itself.
	exec     runtime.ManagedExec
	keeper   *acpkeeper.Client
	bridge   runtime.ManagedExec
	stderr   *tailBuffer
	err      error
	stopping bool
	ended    bool
	// instructions are the run instructions the first message or mail prompt
	// a taskless session accepts carries, for an agent with no system prompt
	// route, and pending what they need while they carry a launch's pack.
	instructions string
	pending      *pendingPack
	// sendingPack is a prompt that took instructions carrying a pack and
	// has not yet settled them: the agent may have the pack.
	sendingPack bool
	// claimed is closed once the prompt holding the instructions sends
	// them or gives them back; nil while no prompt holds them.
	claimed chan struct{}
	// A prompt transferred from a saved session already owns the first
	// message instructions until it gives them back.
	instructionResult <-chan bool
	// asked is the turn end askReport deferred while the reminder's turn
	// runs; that turn's end is not asked again.
	asked *askedTurn
	// held is a spare's agent: initialized, with no conversation until the
	// launch that claims the spare opens one.
	held bool
	// brief is what a conversation that took the place of the session's
	// earlier one is told of it, with the first prompt it accepts.
	brief string
}

func newACPDriver(s *Scheduler) *acpDriver {
	return &acpDriver{
		s:       s,
		runs:    make(map[domain.RunID]*acpRun),
		ops:     make(map[domain.RunID]*opLock),
		waiters: make(map[domain.RunID]*waiter),
		behind:  make(map[domain.RunID][]acphost.Queued),
		opening: make(map[domain.RunID]*opening),
		ahead:   make(map[domain.RunID]*keeperAhead),
		rebuilt: make(map[domain.RunID]gitengine.Reopened),
	}
}

// lockOp takes the run's op lock and returns its unlock.
func (d *acpDriver) lockOp(run domain.RunID) func() {
	d.mu.Lock()
	l := d.ops[run]
	if l == nil {
		l = new(opLock)
		d.ops[run] = l
	}
	l.refs++
	d.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		d.mu.Lock()
		defer d.mu.Unlock()
		if l.refs--; l.refs == 0 {
			delete(d.ops, run)
		}
	}
}

// usageLimited reports a prompt refused on the account's usage limit, which
// the session's turn-end callback hands to a move: ending a background run
// for it here would race that move.
func usageLimited(err error) bool {
	_, ok := acphost.UsageLimit(err)
	return ok
}

func (d *acpDriver) Resume(ctx context.Context, entry *supervised, att runtime.Attachment) error {
	if err := d.s.cfg.PTY.StartSession(ctx, ptyhost.RunSession(entry.runID), att); err != nil {
		return err
	}
	d.s.mu.Lock()
	waking := entry.waking != nil
	d.s.mu.Unlock()
	if waking {
		return d.openWoken(ctx, entry)
	}
	d.s.mu.Lock()
	swap := entry.accountSwap
	sending := swap != nil && swap.Sending
	owed := swap != nil && swap.Continuation != "" && !sending
	d.s.mu.Unlock()
	switch {
	case sending:
		// A previous server process may have sent the continuation, which
		// the agent may be working on: its conversation is taken up, never
		// replaced, and nothing is sent.
		d.connect(ctx, entry, openSent)
		d.s.clearAccountSwap(entry, swap)
		d.wakeIdle(entry.runID)
	case owed:
		d.connect(ctx, entry, openContinue)
		d.sendContinuation(entry, swap)
	default:
		// A spare the last server left holds no conversation to take up.
		// takeUpSpare takes up its waiting agent for a claim.
		if run, err := d.s.cfg.Store.GetRun(ctx, entry.runID); err == nil && run.Spare {
			return nil
		}
		d.connect(ctx, entry, openRestore)
	}
	return nil
}

// openWoken opens the agent's session of a sandbox a wake brought back with
// none, unless the wake's caller opens one itself.
func (d *acpDriver) openWoken(ctx context.Context, entry *supervised) error {
	if ctx.Value(shellWake{}) != nil {
		return nil
	}
	defer d.lockOp(entry.runID)()
	err := d.open(ctx, entry, openWake)
	// The sandbox woke. Its conversation waits for a person's choice,
	// which going back to sleep would only put behind another wake.
	if notRestored(err) {
		d.fail(entry, err)
		return nil
	}
	return err
}

func (d *acpDriver) Stop(ctx context.Context, run domain.RunID) error {
	err := d.stopAdapter(ctx, run)
	d.ended(run)
	return errors.Join(err, d.s.cfg.PTY.StopSession(ctx, ptyhost.RunSession(run)))
}

// ended reports the prompts kept for run unsent and asks nobody for its
// conversation any more: no session opens for it. A move to another account
// opens the same conversation again, so the prompts parked for it stay.
func (d *acpDriver) ended(run domain.RunID) {
	defer d.lockOp(run)()
	d.unsentBehind(run)
	d.s.mu.Lock()
	entry := d.s.runs[run]
	moving := entry != nil && entry.moving
	d.s.mu.Unlock()
	if !moving {
		for _, q := range d.s.unsentParked(run) {
			if q.member == nil {
				d.notice(run, "error", "Message not delivered: agent connection closed", q.prompt.Text)
			}
		}
	}
	if entry != nil {
		d.s.setConversationError(entry, "", false)
	}
}

// unsentBehind tells the senders of the prompts a save took off the run's
// queue that no agent took them. The caller holds the run's op lock.
func (d *acpDriver) unsentBehind(run domain.RunID) {
	d.mu.Lock()
	queued := d.behind[run]
	delete(d.behind, run)
	d.mu.Unlock()
	for _, q := range queued {
		q.Unsent()
		d.notice(run, "error", "Message not delivered: agent connection closed", q.Text())
	}
}

func (d *acpDriver) LastActivity(run domain.RunID) time.Time {
	if sess := d.session(run); sess != nil {
		return sess.State().LastProgress
	}
	return time.Time{}
}

func (d *acpDriver) Deliver(ctx context.Context, run *domain.Run, _ *domain.Member, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	if d.hold(ctx, run, prompt, steer, delivered) || d.park(ctx, run, prompt, steer, delivered) {
		return acphost.OutcomeQueued, nil
	}
	sess, err := d.live(ctx, run.ID)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ptyhost.ErrNoSession, err)
	}
	outcome, err := d.prompt(ctx, sess, run, prompt, steer, delivered)
	// A new conversation took the session's place before it had the prompt.
	if errors.Is(err, acphost.ErrPromptUnsent) && d.hold(ctx, run, prompt, steer, delivered) {
		return acphost.OutcomeQueued, nil
	}
	return outcome, err
}

func (d *acpDriver) prompt(ctx context.Context, sess *acphost.Session, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) (string, error) {
	deadline := time.Now().Add(acpSteerTimeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	blocks := make([]acp.ContentBlock, 0, len(prompt.Attachments)+1)
	if prompt.Text != "" || len(prompt.Attachments) == 0 {
		blocks = append(blocks, acp.TextBlock(prompt.Text))
	}
	if !sess.Info().PromptImages && slices.ContainsFunc(prompt.Attachments, func(reference string) bool {
		_, file := attachedFileName(reference)
		return !file
	}) {
		return "", acphost.ErrUnsupportedImage
	}
	for index, reference := range prompt.Attachments {
		if _, file := attachedFileName(reference); file {
			size, mimeType, statErr := d.s.StatAttachedFile(ctx, run.ID, reference)
			if statErr != nil {
				return "", fmt.Errorf("%w: scheduler: stat prompt file: %w", domain.ErrPromptNotSent, statErr)
			}
			// omp passes only the link name to the model, not the URI.
			block := acp.ResourceLinkBlock(reference, (&url.URL{Scheme: "file", Path: reference}).String())
			n := int(size)
			block.ResourceLink.MimeType, block.ResourceLink.Size = &mimeType, &n
			blocks = append(blocks, block)
			continue
		}
		data, mimeType, readErr := d.s.ReadImage(ctx, run.ID, reference)
		if readErr != nil {
			return "", fmt.Errorf("%w: scheduler: read prompt image: %w", domain.ErrPromptNotSent, readErr)
		}
		uri := "cloudfield://room/" + url.PathEscape(prompt.MessageID) + "/" + strconv.Itoa(index)
		block := acp.ImageBlock(base64.StdEncoding.EncodeToString(data), mimeType)
		block.Image.Uri = &uri
		blocks = append(blocks, block)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	// The caller leaving must not cut short a write that has begun: nobody
	// could then say whether the agent has the prompt.
	ctx, cancelWrite := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancelWrite()
	untitled := run.Task == "" && run.Title == ""
	sent := time.Now().UTC()
	instructions, settleInstructions := d.claimInstructions(run.ID, sess, false)
	brief, settleBrief := d.claimBrief(run.ID, sess)
	settle := func(err error) {
		settleInstructions(err)
		settleBrief(err)
	}
	release, err := d.ownInstructions(ctx, run.ID, instructions)
	if err != nil {
		settle(err)
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	defer release()
	if brief != "" {
		blocks = append(blocks, instructionsBlock(brief))
	}
	member := slices.Clip(blocks)
	// The waits the prompt leaves held, as they stand when it is sent.
	withHeld := func(ctx context.Context) []acp.ContentBlock {
		if line := d.s.heldLine(ctx, run.ID, prompt.Text); line != "" {
			return append(member, instructionsBlock(line))
		}
		return member
	}
	blocks = withHeld(ctx)
	rebuild := func(ctx context.Context, _ []acp.ContentBlock) ([]acp.ContentBlock, func()) {
		return withHeld(ctx), func() {}
	}
	if instructions.text != "" {
		ctx = acphost.WithInstructions(ctx, instructions.result)
		again := d.rebuildInstructions(run.ID, instructions, settleInstructions)
		rebuild = func(ctx context.Context, _ []acp.ContentBlock) ([]acp.ContentBlock, func()) {
			return again(ctx, withHeld(ctx))
		}
		blocks = append(blocks, instructions.block())
	}
	ctx = acphost.WithRebuild(ctx, rebuild)
	// A frozen agent cannot answer a steer.
	steer = steer && !d.s.StandsStill(run.ID)
	receipt, err := sess.Prompt(acphost.WithTag(ctx, prompt.MessageID), blocks, steer, func(queued bool, taken error) {
		settle(taken)
		if taken == nil {
			d.s.promptAccepted(run.ID)
			if answerErr := d.s.answerReached(run.ID, sent); answerErr != nil {
				slog.Warn("scheduler: a member's message reached the agent", "run", run.ID, "error", answerErr)
			}
			// A message sent before a success and queued behind the turn that
			// reported it is work for the next turn.
			if reopenErr := d.s.Reopen(run.ID, time.Now().UTC()); reopenErr != nil {
				slog.Warn("scheduler: a member's message reached the agent", "run", run.ID, "error", reopenErr)
			}
		}
		if untitled && taken == nil {
			d.s.setProvisionalRunTitle(run.ID, prompt.Text)
		}
		if queued && delivered != nil {
			delivered(taken)
		}
	})
	if err != nil && ctx.Err() == nil {
		// No turn took the prompt; one awaiting acceptance settles through
		// the callback.
		settle(err)
	}
	instructions.done()
	if err == nil {
		d.continued(sess, run.ID)
	}
	// A closing session refuses a prompt before any of it is written. One
	// that closes once it has the prompt may have handed it on, so that
	// error stays unclassified and the message uncertain.
	if errors.Is(err, acphost.ErrPromptUnsent) {
		err = fmt.Errorf("%w: %w", ptyhost.ErrSessionEnded, err)
	}
	return receipt.Outcome, err
}

// pendingPack is what undelivered first-message instructions need to be
// built again when they are sent: the route a pack they get records and
// the guide. While they carry a launch's or an open's pack, also the owner
// it was resolved for, its delivery, and what the switch off gives.
type pendingPack struct {
	owner    domain.MemberID
	delivery int64
	route    packRoute
	guide    coordhooks.Guide
	unpacked string
}

func (p *pendingPack) carries() bool {
	return p != nil && p.delivery != 0
}

// claimedInstructions are the run instructions one prompt took, with
// what they need while they carry a launch's pack.
type claimedInstructions struct {
	text    string
	pending *pendingPack
	sent    func()
	result  chan bool
}

func (c *claimedInstructions) block() acp.ContentBlock {
	b := instructionsBlock(c.text)
	if c.pending.carries() {
		return acphost.WithDelivery(b, c.pending.delivery)
	}
	return b
}

// done says the prompt that took c has handed it to the agent's session.
func (c *claimedInstructions) done() {
	if c.sent != nil {
		c.sent()
	}
}

// claimWait bounds how long a prompt waits for another prompt that took
// the instructions to send them or give them back.
const claimWait = 10 * time.Second

// claimInstructions takes the run instructions sess still owes for one
// prompt, onlyPacked only those that carry a pack. settle gives them
// back, as the prompt left them, when that prompt never reached the
// agent, and records a pack they carry as given when it did; only its
// first call counts. Instructions another prompt took and has neither
// sent nor given back are waited for, up to claimWait.
func (d *acpDriver) claimInstructions(run domain.RunID, sess *acphost.Session, onlyPacked bool) (*claimedInstructions, func(error)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runs[run]
	for limit := time.After(claimWait); r != nil && r.instructions == "" && r.claimed != nil; r = d.runs[run] {
		claimed := r.claimed
		d.mu.Unlock()
		select {
		case <-claimed:
		case <-limit:
		}
		d.mu.Lock()
		if claimed == r.claimed {
			break
		}
	}
	if r == nil || r.session != sess || r.instructions == "" || onlyPacked && !r.pending.carries() {
		return &claimedInstructions{}, func(error) {}
	}
	if r.instructionResult != nil {
		return &claimedInstructions{}, func(error) {}
	}
	c := &claimedInstructions{text: r.instructions, pending: r.pending, result: make(chan bool, 1)}
	carried := r.pending.carries()
	r.instructions, r.pending, r.sendingPack = "", nil, carried
	claimed := make(chan struct{})
	r.claimed = claimed
	c.sent = sync.OnceFunc(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if r.claimed == claimed {
			r.claimed = nil
		}
		close(claimed)
	})
	var once sync.Once
	return c, func(err error) {
		defer c.done()
		once.Do(func() {
			// The pack stays the prompt's until it is recorded given or
			// handed back, so a resume never finds it unsent in between.
			if err == nil && c.pending.carries() {
				if serr := d.s.cfg.Store.SettleKnowledgeFirstMessage(context.Background(), c.pending.delivery, true, ""); serr != nil {
					slog.Warn("scheduler: record the context pack given with the first message", "run", run, "error", serr)
				}
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			c.result <- err == nil
			if current := d.runs[run]; current != nil && current.instructionResult == c.result {
				current.settleTransferredInstructions()
			}
			if d.runs[run] != r {
				return
			}
			if carried {
				r.sendingPack = false
			}
			if err != nil && r.instructions == "" {
				r.instructions, r.pending = c.text, c.pending
			}
		})
	}
}

// A transferred prompt can settle before setRun publishes its new session
// or afterwards. Both paths check the result under the driver lock.
func (r *acpRun) settleTransferredInstructions() {
	select {
	case given := <-r.instructionResult:
		r.instructionResult = nil
		if given {
			r.instructions, r.pending = "", nil
		}
	default:
	}
}

// ownInstructions gives c for the owner the store has now, under the
// ownership a handoff takes, which the caller releases once the prompt
// carrying c is sent: a pack resolved for an earlier owner is resolved
// again for the new one, and so is one packWithdrawn finds no longer
// standing, and instructions that carry none get one once the switch is
// on. With the switch off c becomes what the switch off gives the owner
// now. A withdrawn pack is recorded as not given, for its reason.
// Its callers may hold the session's control, so it never waits for a
// handoff: it fails with errHandoffInProgress, and the caller gives c
// back for the delivery after the handoff.
func (d *acpDriver) ownInstructions(ctx context.Context, run domain.RunID, c *claimedInstructions) (func(), error) {
	if c.pending == nil {
		return func() {}, nil
	}
	release, err := d.s.tryHoldOwnership(run)
	if err != nil {
		return nil, err
	}
	owned, err := d.s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		release()
		return nil, fmt.Errorf("read the session's owner: %w", err)
	}
	var held *contextPack
	if c.pending.carries() {
		held = &contextPack{delivery: &store.KnowledgeDelivery{ID: c.pending.delivery}}
	}
	unlock := d.s.lockPackFiles(run)
	packed, why, err := d.s.packWithdrawn(ctx, owned, held)
	unlock()
	if err == nil && why != nil && held != nil {
		err = d.s.cfg.Store.SettleKnowledgeFirstMessage(ctx, c.pending.delivery, false, fmt.Errorf("%w: %w", errPackWithdrawn, why).Error())
	}
	if err != nil {
		release()
		return nil, err
	}
	if held != nil && packed && owned.MemberID == c.pending.owner && why == nil {
		return release, nil
	}
	// Reopening a saved session supersedes the queued launch's attempt.
	if errors.Is(why, errPackReplaced) {
		c.pending.route = openRoute(channelFirstMessage, false)
	}
	var pack *contextPack
	if packed {
		if pack, err = d.s.resolvePack(ctx, owned, c.pending.route, d.s.whileStanding(ctx, owned, nil)); errors.Is(err, errPackWithdrawn) {
			packed, err = false, nil
		}
	}
	if err == nil && packed {
		err = d.s.cfg.Store.WaitKnowledgeFirstMessage(ctx, pack.delivery.ID)
	}
	var unpacked, text string
	if err == nil {
		unpacked, err = d.s.briefedInstructions(ctx, c.pending.guide, owned, false, nil)
	}
	if err == nil && packed {
		text, err = d.s.briefedInstructions(ctx, c.pending.guide, owned, true, pack)
	}
	if err != nil {
		release()
		return nil, err
	}
	if !packed {
		c.text, c.pending = unpacked, &pendingPack{route: c.pending.route, guide: c.pending.guide}
		return release, nil
	}
	c.text = text
	c.pending = &pendingPack{owner: owned.MemberID, delivery: pack.delivery.ID, route: c.pending.route, guide: c.pending.guide, unpacked: unpacked}
	return release, nil
}

// rebuildInstructions gives a prompt that waited for a turn to end, whose
// other blocks are member, the instructions c it took as ownInstructions
// gives them when it is sent. When it cannot, the prompt goes without
// them and settle gives them back to the next one; a later send of the
// same prompt goes without them too.
func (d *acpDriver) rebuildInstructions(run domain.RunID, c *claimedInstructions, settle func(error)) acphost.Rebuild {
	var gaveBack atomic.Bool
	return func(ctx context.Context, member []acp.ContentBlock) ([]acp.ContentBlock, func()) {
		if gaveBack.Load() {
			return member, func() {}
		}
		ctx, cancel := context.WithTimeout(ctx, acpSteerTimeout)
		defer cancel()
		release, err := d.ownInstructions(ctx, run, c)
		if err != nil {
			if !errors.Is(err, errHandoffInProgress) {
				slog.Warn("scheduler: build a queued prompt's instructions again", "run", run, "error", err)
			}
			gaveBack.Store(true)
			settle(err)
			return member, func() {}
		}
		return append(member, c.block()), release
	}
}

// armPack makes instructions carry pack with the first message that takes
// them, recorded as waiting for it, and gives p, the route that recorded
// it and what rebuilds them, its owner and delivery. A pack that cannot
// wait goes with no message, and the session's timeline says why.
func (s *Scheduler) armPack(ctx context.Context, run *domain.Run, instructions string, pack *contextPack, p *pendingPack) (string, *pendingPack) {
	if err := s.cfg.Store.WaitKnowledgeFirstMessage(ctx, pack.delivery.ID); err != nil {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, "context pack not given: "+err.Error())
		return instructions, nil
	}
	p.owner, p.delivery = run.MemberID, pack.delivery.ID
	return withPack(instructions, pack), p
}

// packSurviving gives the context pack to the conversation an open kept
// without sending it anything, as a resume after a pause or the wake of a
// halted VM does. Instructions still owed to its first message carry the
// pack resolved now; otherwise the pack is recorded as not reaching the
// agent. With the switch off they become what the switch off gives, and a
// pack waiting for the first message is not given, for reason. It tries
// the session's ownership once and, finding it held, gives the pack once
// it is let go.
func (d *acpDriver) packSurviving(ctx context.Context, entry *supervised, reason string) error {
	run, err := d.s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return fmt.Errorf("load session: %w", err)
	}
	packed, err := d.s.carriesPack(ctx, run.WorkspaceID)
	if err != nil {
		return err
	}
	release, err := d.s.tryHoldOwnership(run.ID)
	if errors.Is(err, errHandoffInProgress) {
		d.s.afterOwnership(run.ID, func() { d.packAfterOwnership(entry, reason) })
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	owned, err := d.s.ownedRun(ctx, run)
	if err != nil {
		return err
	}
	if !packed {
		if err = d.s.removeContext(run.ID); err != nil {
			return err
		}
		if err = d.unpackInstructions(ctx, run.ID, reason); err != nil {
			return err
		}
		unlock := d.s.lockPackFiles(run.ID)
		defer unlock()
		return d.s.withdrawACPInstructions(ctx, entry, owned, false)
	}
	d.mu.Lock()
	r := d.runs[run.ID]
	var sess *acphost.Session
	owed, sending := false, false
	if r != nil {
		sess, owed, sending = r.session, r.instructions != "", r.sendingPack || r.instructionResult != nil
	}
	d.mu.Unlock()
	// A prompt still settling the pack it took gives it, or gives it back
	// to the next message.
	if sess == nil || sending {
		return nil
	}
	latest, err := d.s.cfg.Store.LatestKnowledgeDelivery(ctx, run.ID)
	if err != nil {
		return fmt.Errorf("read the session's context pack: %w", err)
	}
	// A message whose instructions carry a pack holds the ownership held
	// here while it is sent, so a pack still waiting is still owed.
	if !owed && (latest == nil || latest.FirstMessage != store.KnowledgeFirstMessageWaiting) {
		profile, _, perr := d.s.launchProfile(ctx, run.HomeMember(), run.AccountMember(), run.Harness)
		if perr != nil {
			return perr
		}
		channel := d.sessionChannel(entry, profile, sess.Info())
		if channel == channelFile {
			return d.s.refreshACPFile(ctx, owned, true)
		}
		_, err = d.s.openPack(ctx, owned, openRoute(channel, true))
		return err
	}
	d.s.mu.Lock()
	oneShot := entry.launchMode == domain.LaunchHeadless
	d.s.mu.Unlock()
	guide := d.s.runGuide(ctx, run.ID, oneShot, true)
	card, err := d.s.briefedInstructions(ctx, guide, owned, true, nil)
	if err != nil {
		return err
	}
	unpacked, err := d.s.briefedInstructions(ctx, guide, owned, false, nil)
	if err != nil {
		return err
	}
	route := openRoute(channelFirstMessage, false)
	instructions, pending := card, (*pendingPack)(nil)
	pack, err := d.s.openPack(ctx, owned, route)
	if err != nil {
		return err
	}
	if pack != nil {
		instructions, pending = d.s.armPack(ctx, owned, card, pack, &pendingPack{route: route, guide: guide, unpacked: unpacked})
	}
	d.mu.Lock()
	current := d.runs[run.ID] == r && r.session == sess
	if current {
		r.instructions, r.pending = instructions, pending
	}
	d.mu.Unlock()
	if !current && pending != nil {
		return d.s.cfg.Store.SettleKnowledgeFirstMessage(ctx, pending.delivery, false, notGivenAt(openRestore))
	}
	return nil
}

// packAfterOwnership is packSurviving once the session's ownership is let
// go, while entry is still the run's.
func (d *acpDriver) packAfterOwnership(entry *supervised, reason string) {
	d.s.mu.Lock()
	current := d.s.superCtx.Err() == nil && d.s.runs[entry.runID] == entry
	if current {
		d.s.wg.Add(1)
	}
	d.s.mu.Unlock()
	if !current {
		return
	}
	defer d.s.wg.Done()
	ctx, cancel := context.WithTimeout(context.Background(), acpConnectTimeout)
	defer cancel()
	if err := d.packSurviving(ctx, entry, reason); err != nil {
		d.s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, "context pack not given: "+err.Error())
	}
}

// unpackInstructions gives a surviving session's open what the switch off
// gives: undelivered first-message instructions that carry the launch's
// pack become those it would carry without one, built again when they
// are sent, and the pack is recorded as not given, for reason.
func (d *acpDriver) unpackInstructions(ctx context.Context, run domain.RunID, reason string) error {
	d.mu.Lock()
	var unpacked *pendingPack
	if r := d.runs[run]; r != nil && r.pending.carries() {
		unpacked = r.pending
		r.instructions, r.pending = r.pending.unpacked, &pendingPack{route: unpacked.route, guide: unpacked.guide}
	}
	d.mu.Unlock()
	if unpacked == nil {
		return nil
	}
	return d.s.cfg.Store.SettleKnowledgeFirstMessage(ctx, unpacked.delivery, false, reason)
}

func (d *acpDriver) session(run domain.RunID) *acphost.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runs[run]; r != nil {
		return r.session
	}
	return nil
}

// live waits for the open a launch left running, then, while Start recovers
// runs, for a run that has no session or failure recorded yet, and then for
// an adopted session's replay of the agent's unanswered requests, so a call
// right after a launch or a restart is not refused. A cancelled ctx ends the
// wait.
func (d *acpDriver) live(ctx context.Context, run domain.RunID) (*acphost.Session, error) {
	if err := d.awaitOpening(ctx, run); err != nil {
		return nil, err
	}
	sess, err, opened := d.liveNow(run)
	if !opened && d.s.recovering.Load() {
		// A notice wakes chat readers even before a replacement agent
		// starts. It must neither refuse a pending send nor extend its wait.
		deadline := time.After(acpRecoveryWait)
		for !opened {
			_, started, release := d.started(run)
			changed := false
			if started != nil {
				select {
				case <-started:
					changed = true
				case <-d.s.RecoveryReady():
				case <-deadline:
				case <-ctx.Done():
					release()
					return nil, fmt.Errorf("wait for the enhanced session: %w", ctx.Err())
				}
			}
			release()
			sess, err, opened = d.liveNow(run)
			if !changed {
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	// An adopted session is ready once its keeper has sent again the
	// agent's unanswered requests, so an answer to one finds it.
	select {
	case <-sess.Replayed():
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for the enhanced session: %w", ctx.Err())
	}
	return sess, nil
}

// liveNow is live without waiting; opened is false when nothing has opened
// or failed to open the run's session yet.
func (d *acpDriver) liveNow(run domain.RunID) (*acphost.Session, error, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runs[run]
	switch {
	case r == nil || r.held && r.session != nil:
		return nil, ErrACPNotRunning, false
	case r.session != nil && !r.ended:
		return r.session, nil, true
	case r.err != nil:
		return nil, fmt.Errorf("%w: %w", ErrACPNotRunning, r.err), true
	}
	return nil, ErrACPNotRunning, true
}

// holds returns run's agent and its session while it waits initialized with
// no conversation. watch clears the agent's session when it ends.
func (d *acpDriver) holds(run domain.RunID) (*acpRun, *acphost.Session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runs[run]; r != nil && r.held && r.session != nil && !r.ended {
		return r, r.session
	}
	return nil, nil
}

// openError is the failure the run's last open recorded, nil when it opened.
// A background run that then ended its session on purpose has none: its own
// ending carries the reason.
func (d *acpDriver) openError(run domain.RunID) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runs[run]; r != nil && r.session == nil && !r.ended {
		return r.err
	}
	return nil
}

// started returns the live session, or else a channel closed when the next
// one starts or a launch's open ends without one, and the release for it,
// both read under one lock.
func (d *acpDriver) started(run domain.RunID) (*acphost.Session, <-chan struct{}, func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runs[run]; r != nil && r.session != nil && !r.held {
		return r.session, nil, func() {}
	}
	w := d.waiters[run]
	if w == nil {
		w = &waiter{ch: make(chan struct{})}
		d.waiters[run] = w
	}
	w.refs++
	var once sync.Once
	return nil, w.ch, func() {
		once.Do(func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if w.refs--; w.refs == 0 && d.waiters[run] == w {
				delete(d.waiters, run)
			}
		})
	}
}

type acpOpen int

// Every open but openNew restores the conversation the run records and fails
// when the agent does not restore it: only a person's choice, or an agent
// that restores none, starts another in its place.
const (
	openNew acpOpen = iota
	// openRestore also opens the first session of a run that records none.
	openRestore
	openSwitch
	// openContinue restores the session in a container that replaced the
	// run's, on another account; the move sends it the continuation it owes.
	openContinue
	// openWake takes up the session in a container a sleep stopped or saved,
	// or opens the first one of a run that records none.
	openWake
	// openSent is openWake after a restart that found a move's continuation
	// being sent, which the agent may be working on: a Background run's task
	// is not started again either.
	openSent
	// openHeld takes up the agent of a spare the last server left: it is
	// initialized and holds no conversation. It starts no agent, and fails
	// for one that cannot be reattached to as it waited.
	openHeld
	// openTakeUp reattaches to the keeper of a session asleep in a halted
	// VM and adopts its session, and fails rather than start or stop an
	// agent: the session's wake does what this could not.
	openTakeUp
)

// notGivenAt is why an open of kind how, which gives what the switch off
// gives, leaves a pack waiting for the first message not given.
func notGivenAt(how acpOpen) string {
	switch how {
	case openContinue:
		return "the session moved to another account before its first message"
	case openWake, openSent, openTakeUp:
		return "the session slept before its first message"
	}
	return "the session was opened again before its first message"
}

// pausedFirst is why a pause that comes first leaves the pack not given.
const pausedFirst = "the session paused before its first message"

var errKeeperUnreached = errors.New("reattach to the agent's keeper")

func (s *Scheduler) reattachTimeout() time.Duration {
	return cmp.Or(s.cfg.reattachTimeout, acpReattachTimeout)
}

func (d *acpDriver) connect(ctx context.Context, entry *supervised, how acpOpen) {
	defer d.lockOp(entry.runID)()
	d.connectLocked(ctx, entry, how)
}

func (d *acpDriver) connectLocked(ctx context.Context, entry *supervised, how acpOpen) {
	ctx = context.WithoutCancel(ctx)
	if err := d.open(ctx, entry, how); err != nil {
		if errors.Is(err, errHandoffInProgress) {
			d.connectAfterOwnership(ctx, entry, how)
			return
		}
		// The failed open leaves no agent to take a pending first message,
		// unless it only ran out of time to reach the keeper, whose agent
		// may hold it.
		reason := "the session failed to open before its first message"
		if how == openNew {
			reason = "the launch failed before its first message"
		}
		if !errors.Is(err, errKeeperUnreached) {
			if recErr := d.s.settleFirstMessage(ctx, entry.runID, 0, reason); recErr != nil {
				err = errors.Join(err, recErr)
			}
		}
		if acphost.AuthRequired(err) {
			loginCtx, cancel := context.WithTimeout(ctx, acpLoginTimeout)
			err = fmt.Errorf("%w; %s", err, d.s.loginRefusedAdvice(d.s.runLogin(loginCtx, entry.runID), err, refusedUnrestarted))
			cancel()
			// A Background run's exit detail keeps only its start.
			d.s.mu.Lock()
			if entry.launchMode == domain.LaunchHeadless {
				entry.failReason = acpFailedReason + err.Error()
			}
			d.s.mu.Unlock()
		}
		// Running out of time to reach the agent's keeper proves nothing
		// about the agent, so it ends no Background run as a failure does.
		if how == openRestore && errors.Is(err, errKeeperUnreached) && d.oneShot(entry) {
			d.disconnected(entry, err)
			return
		}
		d.fail(entry, err)
	}
}

// connectAfterOwnership connects entry again once its ownership is let
// go, for an open that found it held: the session stays owed its first
// conversation until then, and gets it once.
func (d *acpDriver) connectAfterOwnership(ctx context.Context, entry *supervised, how acpOpen) {
	d.s.afterOwnership(entry.runID, func() {
		d.s.mu.Lock()
		current := d.s.superCtx.Err() == nil && d.s.runs[entry.runID] == entry
		if current {
			d.s.wg.Add(1)
		}
		d.s.mu.Unlock()
		if !current {
			return
		}
		defer d.s.wg.Done()
		d.connect(ctx, entry, how)
	})
}

// openRestored restores the run's stored session, how being openSwitch or
// openTakeUp, or takes up a spare's waiting agent with openHeld, and returns
// the failure instead of recording it.
func (d *acpDriver) openRestored(ctx context.Context, entry *supervised, how acpOpen) error {
	defer d.lockOp(entry.runID)()
	return d.open(ctx, entry, how)
}

// open runs under the run's op lock. openRestore and openWake with no live
// session first reattach to the keeper an earlier server process, or the
// VM a wake restored, left running and adopt its session; every other open,
// or a reattach that failed in time, stops that keeper and starts the
// adapter under a new one. A reattach that ran out of time proves nothing
// about the keeper, which stays recorded, and its agent running, for the
// next open. An open has acpConnectTimeout; a wake's reattach has
// acpReattachTimeout instead, and what follows it acpConnectTimeout anew.
//
// A spare's open stops once its agent is initialized. The openNew of the
// launch that claims the spare goes on from there as a new session's does:
// the agent hears of its first conversation then, in the checkout and with
// the instructions of that launch. An agent that refuses it is started again.
func (d *acpDriver) open(parent context.Context, entry *supervised, how acpOpen) error {
	return d.openAgent(parent, entry, how, nil)
}

func (d *acpDriver) openAgent(parent context.Context, entry *supervised, how acpOpen, change *harnessSwitch) (err error) {
	ctx, cancel := context.WithTimeout(parent, acpConnectTimeout)
	defer cancel()
	// A launch's open gives its first delivery under the hold of the
	// session's ownership that the launch took.
	var releaseOwner func()
	if change != nil {
		releaseOwner = change.releaseOwner
	} else if how == openNew {
		releaseOwner = d.s.takeLaunchHold(entry.runID)
	}
	defer func() {
		if releaseOwner != nil {
			releaseOwner()
		}
	}()
	ahead := d.takeKeeperAhead(entry.runID)
	defer func() { d.dropKeeperAhead(entry.runID, ahead) }()
	var held *acpRun
	var sess *acphost.Session
	var asked *askedTurn
	switch how {
	case openNew:
		held, sess = d.holds(entry.runID)
	case openRestore:
		// A sign-in restart during a report reminder still owes the parent
		// the child's answer, not the reminder's error.
		d.mu.Lock()
		if prior := d.runs[entry.runID]; prior != nil {
			asked = prior.asked
		}
		d.mu.Unlock()
	}
	if held == nil {
		if stopErr := d.stopAdapterLocked(ctx, entry.runID); stopErr != nil {
			if change != nil {
				return stopErr
			}
			slog.Warn("scheduler: stop the previous ACP server", "run", entry.runID, "error", stopErr)
		}
	}

	if change != nil {
		intent := &harnessIntent{Target: change.Harness, PreviousMode: d.s.recordedMode(entry.runID), Since: time.Now().UTC()}
		if err = d.persist(entry, func() { entry.harnessIntent = intent }); err != nil {
			return fmt.Errorf("record the agent switch: %w", err)
		}
	}
	d.s.mu.Lock()
	paused, cid, coordDir, cachedSession, task, home := entry.paused, entry.containerID, entry.coordDir, entry.agentSessionID, entry.task, entry.home
	resuming := entry.resuming
	oneShot := entry.launchMode == domain.LaunchHeadless
	marked := entry.usageLimit != ""
	kept := entry.agentKeeper != nil
	chosen, intent := entry.conversationChosen, entry.harnessIntent
	if change != nil {
		cachedSession, chosen = "", true
	}
	switched := entry.adapterHarness != "" || change != nil
	d.s.mu.Unlock()
	if paused && how != openTakeUp {
		// Docker cannot exec into a frozen container; Resume connects. A
		// take-up runs the guest of a session that stays paused.
		// The launch may already have started its keeper. Let Resume
		// take that start, including one waiting for the sandbox to thaw.
		if ahead != nil && (how == openNew || ahead.stopOnClose != nil) {
			ahead.stopOnClose = context.AfterFunc(d.s.superCtx, ahead.cancel)
			d.mu.Lock()
			d.ahead[entry.runID] = ahead
			d.mu.Unlock()
			ahead = nil
		}
		d.setRun(entry.runID, &acpRun{err: errors.New("the container is paused")})
		return nil
	}
	if ahead != nil && ahead.stopOnClose != nil {
		if how == openRestore && resuming {
			<-ahead.done
			// A freeze may have prevented the keeper from starting.
			if ahead.keeper == nil {
				ahead.cancel()
				ahead = nil
			}
		} else {
			d.dropKeeperAhead(entry.runID, ahead)
			ahead = nil
		}
	}
	var a *agentCommand
	if change != nil {
		a = change.command
	} else {
		a, err = d.agentCommand(ctx, entry.runID)
	}
	if err == nil {
		err = d.s.checkMountedCodex(ctx, a.run, cid, home)
	}
	if err != nil {
		return err
	}
	// Under spendMu, so a charge of the session this open replaces lands
	// before the read or after it, never in between.
	entry.spendMu.Lock()
	cost, known, err := d.s.cfg.Store.RunAgentCost(ctx, entry.runID)
	if err == nil {
		d.record(entry, func() { entry.agentCost, entry.agentCostUnknown = cost, !known })
	}
	entry.spendMu.Unlock()
	if err != nil {
		return fmt.Errorf("read the session's charged cost: %w", err)
	}
	run, profile, adapter, managed := a.run, a.profile, a.adapter, a.managed
	sessionID := cmp.Or(run.HarnessSessionID, cachedSession)
	var unwound *acphost.Unwind
	if change == nil {
		unwound = d.s.owedUnwind(entry.runID)
		if unwound != nil {
			sessionID = unwound.Conversation
		}
	}
	// A session that had a turn and records no conversation gets a new one
	// with a brief of the earlier one, never its task again; so does one a
	// person chose a new conversation for, whose turns the agent's terminal
	// may have run. A Background run takes no prompt, so its task is all it
	// can be sent.
	replaced := false
	if how != openNew && sessionID == "" && !oneShot {
		if replaced, err = d.s.hadTurn(entry.runID); err != nil {
			return err
		}
		replaced = replaced || chosen
	}
	if replaced && unwound != nil {
		// The new conversation has had no instructions, and the task went
		// with the messages an unwind removed.
		task = ""
	}
	// A restart or the death of the VM during a launch's open, or a move
	// after one that failed, leaves no session to restore: the run's first
	// one is still owed, with its mode, model, effort and task, whatever a
	// keeper of the unfinished open holds.
	fresh := how == openNew || (how == openRestore || how == openContinue || how == openWake) && sessionID == "" && !replaced
	mode := profile.ACPMode
	if fresh || change != nil {
		sessionID = ""
	} else if intent != nil {
		// An uncommitted agent may have already logged its own mode.
		mode = cmp.Or(intent.PreviousMode, mode)
	} else if recorded := d.s.recordedMode(entry.runID); recorded != "" {
		// A restored session may come back in the agent's default mode.
		mode = recorded
	}
	// A conversation that was sent no prompt holds nothing the agent
	// stored, so an agent that does not restore it starts another with
	// nobody asked.
	unprompted := (how == openRestore || how == openWake) && sessionID != "" && !oneShot && d.s.neverPrompted(entry, sessionID)
	guide := d.s.runGuide(ctx, entry.runID, oneShot, true)
	// The launch's open carries the pack its provision resolved, under
	// the knowledge switch the launch read. A restart or move before the
	// first conversation was recorded still owes the launch, so it gives
	// the launch's pack under the switch as it is now, and never sends the
	// task without one. Any other open of a session reads the switch as it
	// is now and records its own delivery.
	d.s.mu.Lock()
	packed, pack, cause, left := entry.packed, entry.launchPack, entry.openCause, entry.conversationLeft
	entry.openCause = ""
	d.s.mu.Unlock()
	var notGiven string
	if how != openNew {
		packed, pack = false, nil
		if !run.Spare {
			if packed, err = d.s.carriesPack(ctx, run.WorkspaceID); err != nil {
				return err
			}
		}
		if !packed {
			notGiven = cmp.Or(cause, notGivenAt(how))
		}
		// The agent runs again only once its context file holds no pack
		// it must not read; an open that gives one writes it again.
		if err = d.s.removeContext(run.ID); err != nil {
			return err
		}
	}
	// Each delivery carries the pack of the owner the store has now, read
	// and given under the ownership a handoff takes. A launch's open has
	// the launch's hold; any other open tries it once. A first
	// conversation still owed is connected again once the hold is let go;
	// an open of a conversation the agent had opens at once without the
	// pack, and gives it once the hold is let go.
	owned, packLater := run, false
	// Even with knowledge off, a live file can carry personal pins.
	if packed || d.nativeFile(entry, profile) {
		if releaseOwner == nil {
			releaseOwner, err = d.s.tryHoldOwnership(entry.runID)
			switch {
			case errors.Is(err, errHandoffInProgress) && !fresh:
				packLater = true
			case err != nil:
				return err
			}
		}
		if !packLater {
			if owned, err = d.s.ownedRun(ctx, run); err != nil {
				return err
			}
		}
		if pack != nil && pack.owner != owned.MemberID {
			pack = nil
		}
		if pack != nil {
			if packed, pack, err = d.s.standingLaunchPack(ctx, owned, pack); err != nil {
				return err
			}
		}
	}
	if packed && fresh && pack == nil {
		if pack, err = d.s.resolvePack(ctx, owned, acpLaunchRoute(acpChannel(profile)), d.s.whileStanding(ctx, owned, nil)); errors.Is(err, errPackWithdrawn) {
			pack, packed, err = nil, !errors.Is(err, errKnowledgeOff), nil
		}
		if err != nil {
			return err
		}
	}
	instructions, err := d.s.briefedInstructions(ctx, guide, owned, packed, pack)
	if err != nil {
		return err
	}
	// A taskless agent with no system prompt gets its instructions with
	// its first message. Until then they carry the pack for its owner, and
	// keep what the switch off gives for a surviving session's open.
	reopen := packed && !fresh && !packLater
	var pending *pendingPack
	var unpacked string
	if pack != nil && task == "" && !profile.ACPSystemPrompt {
		if err = d.s.cfg.Store.WaitKnowledgeFirstMessage(ctx, pack.delivery.ID); err != nil {
			return err
		}
	}
	runtime.Part(ctx, "agent_prep")
	var exec, bridge runtime.ManagedExec
	var keeper *acpkeeper.Client
	var adopt *acphost.Adoption
	var adoptedDelivery int64
	var initialized json.RawMessage
	if how == openTakeUp && (!kept || fresh || replaced) {
		return errors.New("the session records no agent under a keeper to reattach to")
	}
	// A keeper started ahead of this open, in a sandbox just built, holds no
	// conversation to adopt, and attaching to it again would cut that start
	// off.
	if how == openHeld || ahead == nil && (how == openRestore || how == openWake || how == openSent || how == openTakeUp) && kept && !fresh && !replaced {
		reach := ctx
		if how == openWake {
			var stop context.CancelFunc
			reach, stop = context.WithTimeout(parent, d.s.reattachTimeout())
			defer stop()
		}
		exec, keeper, bridge, err = d.reattach(reach, entry, managed, cid, how == openHeld)
		unreached := reach.Err() != nil
		if how == openWake {
			var stop context.CancelFunc
			ctx, stop = context.WithTimeout(parent, acpConnectTimeout)
			defer stop()
		}
		switch {
		case err == nil && how == openHeld:
			initialized = keeper.State().Initialize
		case err == nil:
			state := keeper.State()
			adopt = &acphost.Adoption{Initialize: state.Initialize, Session: state.Session, SessionID: state.SessionID, ReplayWait: acpRecoveryWait, Subagents: state.Subagents}
			if state.Prompt != nil {
				adopt.PromptTurn = state.Prompt.Turn
				adoptedDelivery = state.Prompt.Delivery
			}
			d.record(entry, func() { entry.keeperDelivered, entry.keeperAdopted = state.Delivered, true })
		case errors.Is(err, errKeeperUnreached):
			return err
		case unreached:
			return fmt.Errorf("%w: %w", errKeeperUnreached, err)
		case how == openHeld || how == openTakeUp:
			return err
		default:
			slog.Warn("scheduler: reattach to the agent's keeper", "run", entry.runID, "error", err)
			after := "the server restarted"
			if how == openWake {
				after = "the session woke"
			}
			failure := runtime.Failure{Reason: "Cloudfield could not reattach to the agent after " + after + "."}
			var refused *acpkeeper.RefusedError
			if errors.As(err, &refused) && refused.Exit != nil {
				failure = d.s.agentExitFailure(oomTarget{cid, entry.workspaceID, entry.runID}, refused.Exit)
			}
			d.s.noteInterruption(ctx, entry.workspaceID, entry.runID, failure)
			d.notice(entry.runID, "warning", "Agent restarted", failureText(failure)+"\nCloudfield is restarting the agent and restoring its conversation: "+err.Error())
		}
	}
	// The newest pack may belong to a message still queued behind
	// the prompt the keeper actually forwarded.
	inFlight := adopt != nil && adopt.PromptTurn != 0
	if notGiven != "" || adoptedDelivery != 0 {
		if err = d.s.settleFirstMessage(ctx, run.ID, adoptedDelivery, notGiven); err != nil {
			if keeper != nil {
				(&acpRun{keeper: keeper, bridge: bridge}).release()
			}
			return err
		}
	}
	channel := acpChannel(profile)
	if reopen && channel != channelFirstMessage {
		route := openRoute(channel, adopt != nil)
		route.atStart = adopt == nil
		if pack, err = d.s.openPack(ctx, owned, route); err != nil {
			if keeper != nil {
				(&acpRun{keeper: keeper, bridge: bridge}).release()
			}
			return err
		}
		instructions = withPack(instructions, pack)
	}
	// A system prompt's pack is given once the agent's start opens the
	// conversation with it, and not given when the open fails first.
	var starting *contextPack
	if pack != nil && pack.atStart {
		starting = pack
	}
	defer func() {
		if starting != nil {
			d.s.startedPack(ctx, owned, starting, err)
		}
	}()
	stderr := &tailBuffer{max: acpStderrTail}
	var stdout io.Reader
	var stdin io.WriteCloser
	switch {
	case held != nil:
		exec, keeper, bridge, stderr = held.exec, held.keeper, held.bridge, held.stderr
	case keeper != nil:
		_, _ = stderr.Write([]byte(keeper.State().Stderr))
	default:
		var env []string
		if ahead != nil {
			<-ahead.done
			late := ahead.ctx.Err() != nil
			ahead.cancel()
			runtime.Part(ctx, "keeper_wait")
			runtime.JoinParts(ctx, ahead.ctx)
			if ahead.err != nil {
				return ahead.err
			}
			exec, keeper, bridge, err = ahead.exec, ahead.keeper, ahead.bridge, ahead.startErr
			if err != nil {
				a.command, env = ahead.command, ahead.env
			}
			ahead = nil
			// A start that ran out of its own time, which this open still
			// has some of, proves nothing about the container's binary:
			// the guest was slow, and the agent is not run without a keeper.
			if err != nil && late {
				return err
			}
		} else {
			if err = d.restoreHome(ctx, entry); err != nil {
				return err
			}
			if err = d.stopStaleExec(ctx, entry); err != nil {
				return err
			}
			env, err = d.adapterLaunch(ctx, entry, cid, a, switched)
			if err != nil {
				return err
			}
			exec, keeper, bridge, err = d.startKept(ctx, entry, managed, cid, adapter[0], a.command, env)
		}
		if err == nil {
			break
		}
		if errors.Is(err, errKeeperNotStopped) {
			return err
		}
		// A container staged before keepers existed has a binary without
		// one: its adapter runs as before and ends with this process.
		slog.Warn("scheduler: run the agent's ACP server under a keeper", "run", entry.runID, "error", err)
		if exec, err = d.startDirect(ctx, entry, managed, cid, adapter[0], a.command, env, stderr); err != nil {
			return err
		}
		stdout, stdin = exec.Attachment().Stdout(), exec.Attachment().Stdin()
	}
	if keeper != nil {
		stdout, stdin = keeper.Reader(), keeper.Writer()
	}

	var titleLookup time.Duration
	if profile.ACPTitleLookup {
		titleLookup = acpTitleLookupDelay
	}
	runID := entry.runID
	// An open that carries the team memory brief builds it again for the
	// owner then, under the hold kept as a pack's is; a fresh one the
	// switch went on for since gives the pack the switch on gives. One
	// whose owner is being handed off gets the role card alone.
	briefNow := func() error {
		hold, berr := releaseOwner, error(nil)
		if hold == nil {
			hold, berr = d.s.tryHoldOwnership(runID)
		}
		if errors.Is(berr, errHandoffInProgress) {
			instructions, berr = d.s.briefedInstructions(ctx, guide, owned, true, nil)
			return berr
		}
		if berr != nil {
			return berr
		}
		releaseOwner = hold
		if owned, berr = d.s.ownedRun(ctx, run); berr != nil {
			return berr
		}
		unlock := d.s.lockPackFiles(runID)
		on, _, berr := d.s.packWithdrawn(ctx, owned, nil)
		if berr == nil && (!on || !fresh) {
			instructions, berr = d.s.briefedInstructions(ctx, guide, owned, false, nil)
		}
		unlock()
		if berr != nil || !on || !fresh {
			return berr
		}
		packed = true
		if pack, berr = d.s.resolvePack(ctx, owned, acpLaunchRoute(channel), d.s.whileStanding(ctx, owned, nil)); errors.Is(berr, errPackWithdrawn) {
			pack, packed, berr = nil, !errors.Is(berr, errKnowledgeOff), nil
		}
		if berr != nil {
			return berr
		}
		if pack != nil && pack.atStart {
			starting = pack
		}
		instructions, berr = d.s.briefedInstructions(ctx, guide, owned, packed, pack)
		return berr
	}
	// The pack is checked again, under the hold, as the conversation is
	// opened or restored with the system prompt and as a fresh one's task
	// is sent: one withdrawn since gives what the switch off gives.
	standing := func() error {
		if pending != nil || packed && pack == nil {
			return nil
		}
		var serr error
		if pack == nil {
			serr = briefNow()
		} else if _, pack, serr = d.s.standingLaunchPack(ctx, owned, pack); serr == nil && pack == nil {
			packed, starting = false, nil
			instructions, serr = d.s.briefedInstructions(ctx, guide, owned, false, nil)
		}
		return serr
	}
	r := held
	if r == nil {
		r = &acpRun{exec: exec, keeper: keeper, bridge: bridge, stderr: stderr, asked: asked}
	}
	// The keeper's replay can end a turn before setRun, and turnState needs
	// the published session to forward a child run's last message.
	published := make(chan struct{})
	logPath := d.s.cfg.PTY.ItemLogPath(runID)
	var syncImage func(*os.File) error
	if d.s.cfg.DurableHistory {
		syncImage = (*os.File).Sync
	}
	cfg := acphost.Config{
		DurableHistory: d.s.cfg.DurableHistory,
		LogPath:        logPath,
		SaveImage:      func(data string) (acphost.Content, error) { return saveReplyImage(logPath+".images", data, syncImage) },
		Cwd:            d.s.cfg.WorktreeMount,
		SessionID:      sessionID,
		// Decided before the agent starts: a prompt cannot arrive between.
		ReplaceLost: unprompted,
		Logger:      slog.Default().With("run", runID),
		AutoAllow:   oneShot && run.PromptPolicy != domain.PermissionPromptsAsk,
		AutoAnswer: func(req acphost.Request, cancelled <-chan struct{}) (acphost.AutoAnswer, bool) {
			return d.s.autoAnswer(runID, req, cancelled)
		},
		Lost:            func() bool { return !d.stopping(r) && d.s.lostWorker(runID, r) },
		ClaudeCode:      profile.Capabilities.BackgroundTasks,
		ChildUpdates:    profile.Capabilities.ChildUpdates,
		HiddenSubagents: profile.Capabilities.HiddenSubagents,
		AgentCommand:    adapter[0],
		TitleLookup:     titleLookup,
		Take:            d.s.take,
		GiveBack:        d.s.giveBack,
		Confirm:         d.s.confirm,
		OnState: func(st acphost.TurnState) {
			<-published
			// Closing the session ourselves is not a turn interruption.
			if d.stopping(r) {
				return
			}
			if message, ok := acphost.UsageLimit(st.Failed); ok {
				d.s.mu.Lock()
				d.s.setUsageLimitLocked(entry, message)
				d.s.mu.Unlock()
				// The session waits for this callback before it can stop.
				d.s.goMove(func() { d.usageLimit(entry, r, oneShot, st, message) })
				return
			}
			if acphost.AuthRequired(st.Failed) {
				loginCtx, cancel := context.WithTimeout(context.Background(), acpLoginTimeout)
				login := d.s.runLogin(loginCtx, entry.runID)
				cancel()
				due, tried := false, false
				if !oneShot {
					due, tried = d.reauthDue(entry, login.stamp)
				}
				how := refusedUnrestarted
				switch {
				case due:
					how = refusedRestarting
				case tried:
					how = refusedAfterRestart
				}
				signIn := d.s.loginRefusedAdvice(login, st.Failed, how)
				if due {
					d.s.goMove(func() { d.reauth(entry, r, st, signIn, login.fileProblem) })
					return
				}
				st.Failed = fmt.Errorf("%w; %s", st.Failed, signIn)
				if oneShot {
					// The sign-in lookup can outlast a move's stop grace: the
					// reason is the run's only while this agent is, or ended
					// the run itself and no replacement is published. d.mu
					// takes no other lock, so it is held inside the
					// scheduler's for the check and the write together.
					d.s.mu.Lock()
					d.mu.Lock()
					now := d.runs[entry.runID]
					if now == r && !r.stopping || r.ended && (now == r || now == nil) {
						entry.failReason = acpTurnFailedReason + st.Failed.Error()
					}
					d.mu.Unlock()
					d.s.mu.Unlock()
				}
			}
			if !oneShot && acphost.SessionLost(st.Failed) {
				d.s.goMove(func() { d.reopenLost(entry, r, st.Failed) })
				return
			}
			d.turnState(entry, r, oneShot, st)
		},
		OnMailWakeEnd: func(refused bool) {
			<-published
			if c := d.s.coordinationSeam(); c != nil && c.enabled && !d.stopping(r) {
				c.svc.EnhancedWakeEnded(runID, refused)
			}
		},
		OnInputs:   func(pending []domain.RunInputRequest) { d.inputs(runID, r, pending) },
		OnActivity: func(kind, target string) { d.activity(entry, kind, target) },
		OnTitle:    func(title string) { d.s.setRunTitle(runID, title) },
		Cost:       cost,
		OnSpend:    func(sp acphost.Spend) { d.charge(entry, sp) },
		OnCleared: func() {
			if c := d.s.coordinationSeam(); c != nil && c.enabled {
				c.svc.ConversationCleared(runID)
			}
		},
		OnTurnEnd: func(stop string) {
			if !oneShot {
				d.turnEnded(entry, stop)
			}
		},
		Files:       d.s.turnFiles(run, profile),
		OnPart:      func(name string) { runtime.Part(ctx, name) },
		Adopt:       adopt,
		Hold:        adopt == nil,
		Initialized: initialized,
	}
	if change != nil {
		cfg.AgentChange = &change.AgentChange
	}
	if build, ok := ctx.Value(buildKey{}).(*sandboxBuild); ok {
		cfg.OnFirstProgress = func(at time.Time) { build.firstOutput("enhanced", at) }
	}
	// The agent advertises its instruction route at initialize, before
	// session/new, resume or load. A spare has already done this handshake.
	if held == nil {
		sess, err = acphost.Start(ctx, stdout, stdin, cfg)
	}
	if err == nil && !run.Spare {
		negotiated := d.sessionChannel(entry, profile, sess.Info())
		if negotiated == channelFirstMessage {
			if pack != nil && task == "" || reopen {
				unpacked, err = d.s.briefedInstructions(ctx, guide, owned, false, nil)
			}
			if err == nil && pack != nil && task == "" {
				pending = &pendingPack{owner: owned.MemberID, delivery: pack.delivery.ID, route: launchRoute(channel), guide: guide, unpacked: unpacked}
			}
		} else if negotiated == channelFile && adopt != nil {
			channel = negotiated
			if !packLater {
				err = d.s.refreshACPFile(ctx, owned, packed)
			}
		} else {
			if channel != negotiated {
				channel = negotiated
				if reopen {
					route := openRoute(channel, adopt != nil)
					route.atStart = adopt == nil
					pack, err = d.s.openPack(ctx, owned, route)
					instructions = withPack(instructions, pack)
				}
				if pack != nil && adopt == nil {
					actual := *pack
					actual.channel, actual.atStart = channel, true
					pack, starting = &actual, &actual
				}
			}
			if err == nil && adopt == nil {
				err = standing()
			}
		}
		if err == nil && adopt == nil && instructions != "" {
			if channel == channelFile {
				err = d.s.writeACPInstructions(ctx, owned, packed || packLater, pack)
			} else if how != openNew || change != nil {
				// Recovery can owe a fresh conversation even after an
				// earlier open wrote a native file in the same sandbox.
				err = d.s.coordinationSeam().removeFile(runID, acpInstructionsFile)
			}
		}
		if err == nil && adopt == nil {
			system := ""
			if channel == channelSystemPrompt {
				system = instructions
			}
			err = sess.Open(ctx, system, acpServers(coordDir), cfg.OnPart)
			if err != nil && held != nil {
				slog.Warn("scheduler: the waiting agent opened no conversation; starting the agent again", "run", runID, "error", err)
				if stopErr := d.stopAdapterLocked(ctx, runID); stopErr != nil {
					slog.Warn("scheduler: stop the previous ACP server", "run", runID, "error", stopErr)
				}
				d.s.keepLaunchHold(entry.runID, releaseOwner)
				releaseOwner, starting = nil, nil
				return d.open(parent, entry, how)
			}
		}
		if err != nil {
			_ = sess.Close()
		}
	}
	if adopt != nil {
		runtime.Part(ctx, "adopt")
	}
	if err == nil && change != nil {
		err = d.s.cfg.Store.SetRunHarness(ctx, runID, run.MemberID, run.Harness, sess.SessionID(), run.AccountLoginPerUse)
		if err != nil {
			_ = sess.Close()
		}
	}
	if err != nil {
		close(published)
		// watch starts only after the conversation opens. An exit frame
		// can also be what ended initialize, session/new or resume.
		if exit := r.exit(); exit != nil {
			_, _ = stderr.Write([]byte(exit.Stderr))
			// After a sign-in refusal acphost closes stdin. An adapter
			// that exits cleanly on that EOF did not interrupt the open.
			if exit.Code != 0 || exit.Signal != 0 || !acphost.AuthRequired(err) {
				failure := d.s.agentExitFailure(oomTarget{cid, entry.workspaceID, runID}, exit)
				d.s.noteInterruption(context.WithoutCancel(ctx), entry.workspaceID, runID, failure)
				err = fmt.Errorf("%s %w", failureText(failure), err)
			}
		}
		lost := adopt != nil && d.s.lostWorker(runID, r)
		r.release()
		if how == openTakeUp {
			return fmt.Errorf("adopt the agent's session: %w", err)
		}
		if lost {
			return fmt.Errorf("%w: adopt the agent's session: %w", errKeeperUnreached, err)
		}
		if stopErr := d.stopExec(exec); stopErr != nil {
			slog.Warn("scheduler: stop the failed ACP server", "run", runID, "error", stopErr)
		} else {
			d.forget(entry, exec)
		}
		err = fmt.Errorf("open the agent conversation: %w", err)
		if late, ok := errors.AsType[*acphost.NoAnswerError](err); ok && run.Harness == "codex" && late.Method == acp.AgentMethodInitialize {
			err = fmt.Errorf("%w; %s", err, codexapp.ReadsSaved)
		}
		return adapterError(err, stderr)
	}
	if starting != nil {
		d.s.startedPack(ctx, owned, starting, nil)
		starting = nil
	}
	if run.Spare {
		r.session, r.held = sess, true
		d.setRun(runID, r)
		close(published)
		go d.watch(entry, r)
		return nil
	}
	// An adopted session keeps the mode, model and effort it had.
	if adopt != nil {
		mode = ""
	}
	if mode != "" && sess.State().Mode != mode {
		if modeErr := sess.SetMode(ctx, mode); !acphost.Refused(modeErr) {
			if modeErr != nil {
				slog.Warn("scheduler: set the agent's mode", "run", runID, "mode", mode, "error", modeErr)
			}
		} else {
			on := "the agent's default mode"
			if running := sess.State().Mode; running != "" {
				on = strconv.Quote(running)
			}
			reason := fmt.Sprintf("The agent refused mode %q, so the session runs in %s: %v", mode, on, modeErr)
			if err := sess.Notice("error", "Mode not set", reason); err != nil {
				slog.Warn("scheduler: record the mode notice", "run", runID, "error", err)
			}
		}
		runtime.Part(ctx, "mode")
	}
	// An adopted session keeps the model and effort it had.
	var modelErr, effortErr error
	if adopt == nil && (run.Model != "" || run.Effort != "") {
		modelErr, effortErr = d.setModelAndEffort(ctx, sess, run, profile, oneShot)
		runtime.Part(ctx, "model_effort")
	}
	// Recorded once the session is set up: a restart that finds none opens
	// the run's first session again.
	if id := sess.SessionID(); change == nil && id != run.HarnessSessionID {
		if err := d.s.cfg.Store.SetRunAgentSession(ctx, runID, id); err != nil {
			slog.Warn("scheduler: record agent session", "run", runID, "error", err)
		}
	}
	started := adopt == nil && sess.SessionID() != sessionID
	d.record(entry, func() {
		entry.agentSessionID, entry.conversationLeft = sess.SessionID(), false
		entry.harnessIntent = nil
		if change != nil {
			entry.harness, entry.adapterHarness, entry.conversationChosen = run.Harness, run.Harness, true
			entry.agentCost, entry.agentCostUnknown = 0, false
			entry.sideBoundary = &standardSideBoundary{Since: intent.Since}
			entry.sessionLostAt, entry.authLostAt = time.Time{}, time.Time{}
		}
		if started {
			entry.ownConversation = sess.SessionID()
		}
	})
	// A conversation nobody chose took the place of one that could never be
	// restored or held nothing, and the timeline says which case it is.
	switch {
	case started && sessionID != "" && (sess.Info().Resume || sess.Info().LoadSession):
		d.s.publishAgentNote(ctx, run.WorkspaceID, runID, "", fmt.Sprintf(
			"started a new conversation: %s never had a message, and the agent did not restore it", sessionID))
	case started && sessionID != "":
		d.s.publishAgentNote(ctx, run.WorkspaceID, runID, "", fmt.Sprintf(
			"started a new conversation: the agent restores none, as its ACP server declared neither session/resume nor session/load, so %s was not continued", sessionID))
	case change != nil:
		d.s.publishAgentNote(ctx, run.WorkspaceID, runID, run.MemberID, "switched from "+change.Previous+" to "+run.Harness)
	case replaced && !left && unwound == nil:
		d.s.publishTimeline(ctx, run.WorkspaceID, runID, "", events.TimelineNote, "started a new conversation: the session recorded none to restore")
	}
	// A conversation that took the place of an earlier one is told of it
	// with the first prompt it answers, whatever restarts before that.
	var brief string
	firstMessage := task == "" || !fresh && !oneShot && !inFlight && (started || replaced || chosen)
	if !oneShot && !inFlight && !acphost.Answered(sess.Log()) {
		var notCarried string
		last, readErr := sess.Log().LastAgentChange()
		// A replacement agent never got the launch instructions, even
		// if the sandbox was rebuilt. A mode switch resumes the same agent.
		if last.AgentChange != nil && last.AgentChange.Harness == run.Harness {
			firstMessage = true
		}
		switch {
		case readErr != nil:
			slog.Warn("scheduler: omit the brief because the last agent change could not be read", "run", runID, "error", readErr)
		case last.AgentChange != nil && last.AgentChange.Harness != run.Harness:
			// A failed switch left the previous conversation in place.
		case last.AgentChange != nil && !last.AgentChange.CarryContext:
			// A subsequent recovery can summarize work since the opt-out,
			// never the earlier task, reports or messages.
			if sess.Log().TurnStartSeq() > last.Seq && acphost.LastItem(sess.Log(), acphost.KindReset).Seq > last.Seq {
				brief, notCarried = d.s.conversationBrief(ctx, run, last.Time)
			}
		case chosen && unwound == nil || last.AgentChange != nil || acphost.EarlierTurn(sess.Log()):
			brief, notCarried = d.s.conversationBrief(ctx, run, time.Time{})
		}
		if started && notCarried != "" {
			if err := sess.Notice("info", "Started a new agent conversation", notCarried); err != nil {
				slog.Warn("scheduler: record what the new conversation leaves out", "run", runID, "error", err)
			}
		}
	}
	if reopened, built := d.takeRebuilt(runID); built && !oneShot {
		line := d.s.newSandboxLine(run, reopened, sessionID != "" && sess.SessionID() == sessionID)
		if err := sess.Notice("info", "New sandbox", strings.TrimPrefix(line, fromCloudfield)); err != nil {
			slog.Warn("scheduler: record the new sandbox notice", "run", runID, "error", err)
		}
		if brief != "" {
			line += "\n\n" + brief
		}
		brief = line
	}
	// A session that started anew or refused its prompts so far has not
	// had them yet.
	if held == nil {
		r.session = sess
	}
	// Another agent gets an open's pack with its next message, which
	// carries its instructions only while the conversation it has now,
	// restored or started anew, has answered none, its task's first
	// prompt included. A Background run's prompt is its task's, sent here.
	if reopen && channel == channelFirstMessage {
		reached := !oneShot && !inFlight && !acphost.Answered(sess.Log())
		route := openRoute(channelFirstMessage, !reached)
		var packErr error
		if pack, packErr = d.s.openPack(ctx, owned, route); packErr != nil {
			d.s.publishTimeline(ctx, owned.WorkspaceID, owned.ID, "", events.TimelineNote, "context pack not given: "+packErr.Error())
		}
		if reached && pack != nil {
			instructions, pending = d.s.armPack(ctx, owned, instructions, pack, &pendingPack{route: route, guide: guide, unpacked: unpacked})
		}
	}
	if channel == channelFirstMessage && (firstMessage && (fresh || !acphost.Answered(sess.Log())) || pending != nil) {
		if pending == nil && !packed {
			route := launchRoute(channelFirstMessage)
			if !fresh {
				route = openRoute(channelFirstMessage, false)
			}
			pending = &pendingPack{route: route, guide: guide}
		}
		// Under the lock: a spare's agent is published while it waits.
		d.mu.Lock()
		r.instructions, r.pending = instructions, pending
		d.mu.Unlock()
	}
	if !oneShot {
		// Before the watch starts, so its first turn state is not
		// overwritten.
		d.reconnected(entry)
	}
	if pending != nil && releaseOwner != nil {
		// The first message carries the pack and holds the session's
		// ownership itself, which a person's message right after the
		// session is published must not find held.
		releaseOwner()
		releaseOwner = nil
	}
	d.mu.Lock()
	r.held, r.brief = false, brief
	d.mu.Unlock()
	d.setRun(runID, r)
	if c := d.s.coordinationSeam(); c != nil && c.enabled && !oneShot {
		c.svc.EnhancedSessionOpened(runID)
	}
	close(published)
	// After the session is published: a prompt sent meanwhile is parked
	// behind those the open hands on, or finds the session.
	d.s.setConversationError(entry, "", false)
	if started {
		d.s.refusalsOver(entry)
	}
	if held == nil {
		go d.watch(entry, r)
	}
	if packLater {
		d.s.afterOwnership(runID, func() { d.packAfterOwnership(entry, notGivenAt(how)) })
	}
	if coordDir != "" && fresh {
		d.noteInstructions(ctx, run, channel)
	}
	var prompt []acp.ContentBlock
	if (fresh || oneShot) && task != "" && channel == channelFirstMessage {
		if standErr := standing(); standErr != nil {
			if stopErr := d.stopAdapterLocked(ctx, runID); stopErr != nil {
				slog.Warn("scheduler: stop the ACP server", "run", runID, "error", stopErr)
			}
			return fmt.Errorf("send the task to the agent: %w", standErr)
		}
		prompt = taskBlocks(task, instructions, packed)
	} else if fresh || oneShot {
		prompt = []acp.ContentBlock{acp.TextBlock(task)}
	}
	switch {
	case oneShot && marked:
		// The move a persisted usage limit owes after a restart decides
		// how the failed turn ends.
	case oneShot && sess.WaitLost(ctx):
		// The worker went out of reach again. The agent may still work on
		// the turn, and watch has the conversation opened again.
	case oneShot && modelErr != nil:
		// Unattended, the task would otherwise run on the agent's default model.
		d.endOneShot(entry, r, false, agentstatus.Report{State: agentstatus.Idle, Reason: "model not set: " + modelErr.Error()})
	case oneShot && effortErr != nil:
		d.endOneShot(entry, r, false, agentstatus.Report{State: agentstatus.Idle, Reason: "effort not set: " + effortErr.Error()})
	case how == openContinue && !fresh:
	case oneShot && how == openSent && sess.State().TurnInFlight:
		// The continuation's turn runs on; its end ends the run.
	case oneShot && how == openSent:
		d.endSent(ctx, entry, r, sess, run)
	case oneShot && adopt != nil && sess.State().TurnInFlight:
		// The adopted turn runs on; its end ends the run.
	case oneShot:
		d.startOneShot(ctx, entry, r, sess, fresh, prompt)
	case fresh && task != "":
		late := make(chan error, 1)
		receipt, err := sess.Prompt(ctx, prompt, false, func(_ bool, derr error) { late <- derr })
		if err != nil && packed && refusalFailsLaunch(err) {
			// No agent holds the launch's pack, so the launch fails as one
			// whose pack never reached its route does.
			if stopErr := d.stopAdapterLocked(ctx, runID); stopErr != nil {
				slog.Warn("scheduler: stop the refused ACP server", "run", runID, "error", stopErr)
			}
			return fmt.Errorf("send the task to the agent: %w", err)
		}
		if err != nil {
			slog.Warn("scheduler: send the task to the agent", "run", runID, "error", err)
		}
		if err == nil && receipt.Grace && packed {
			d.s.goMove(func() { d.lateRefusal(entry, r, sess, late) })
		}
		accepted := "agent"
		switch {
		case err != nil:
			accepted = "no"
		case receipt.Grace:
			accepted = "grace"
		}
		runtime.Part(ctx, "prompt", "prompt_accepted", accepted)
	case !fresh:
		// The restore's idle report can run before setRun, when the run
		// does not look idle yet.
		d.wakeIdle(runID)
	}
	if how == openContinue && fresh {
		// The task, sent instead, leaves nothing to continue.
		d.s.mu.Lock()
		swap := entry.accountSwap
		d.s.mu.Unlock()
		d.s.clearAccountSwap(entry, swap)
	}
	if how != openContinue && sess.SessionID() == sessionID {
		if swap := d.owedContinuation(entry); swap != nil {
			d.s.goMove(func() { d.sendContinuation(entry, swap) })
		}
	}
	// A move to another account takes no prompt until it ends, and unparks
	// then.
	if how != openContinue || !d.s.moving(runID) {
		d.s.unpark(runID)
	}
	return nil
}

// refusalFailsLaunch reports whether the refusal of a packed launch's
// first prompt fails it: a usage limit moves the session and a refused
// sign-in restarts the agent, and those flows go on. An agent that exits
// refused nothing; the exit is handled as with the switch off.
func refusalFailsLaunch(err error) bool {
	return !usageLimited(err) && !acphost.AuthRequired(err) && !errors.Is(err, acphost.ErrClosed) && !errors.Is(err, acphost.ErrPromptUnsent)
}

// lateRefusal fails the packed launch whose agent refused its first
// prompt after the prompt was taken as sent, while r is still the
// session that refused it.
func (d *acpDriver) lateRefusal(entry *supervised, r *acpRun, sess *acphost.Session, late <-chan error) {
	var err error
	select {
	case err = <-late:
	case <-sess.Done():
		return
	case <-d.s.superCtx.Done():
		return
	}
	if err == nil || !refusalFailsLaunch(err) {
		return
	}
	defer d.lockOp(entry.runID)()
	d.mu.Lock()
	current := d.runs[entry.runID] == r && !r.stopping
	d.mu.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), acpConnectTimeout)
	defer cancel()
	if stopErr := d.stopAdapterLocked(ctx, entry.runID); stopErr != nil {
		slog.Warn("scheduler: stop the refused ACP server", "run", entry.runID, "error", stopErr)
	}
	d.fail(entry, fmt.Errorf("send the task to the agent: %w", err))
}

// taskBlocks is the first prompt of an agent with no system prompt: the
// task with the instructions it needs in one text block or, with the
// context pack, the task and the instructions each in a block of its
// own. The transcript records the task alone.
func taskBlocks(task, instructions string, packed bool) []acp.ContentBlock {
	if !packed || task == "" || instructions == "" {
		return []acp.ContentBlock{acphost.RecordAs(acp.TextBlock(withInstructions(task, instructions)), task)}
	}
	return []acp.ContentBlock{acp.TextBlock(task), instructionsBlock(instructions)}
}

// instructionsBlock carries run instructions or a conversation's brief held
// for a later prompt to the agent, or a prompt's held waits. It opens with a blank
// line after the prompt's text; the transcript does not record it.
func instructionsBlock(instructions string) acp.ContentBlock {
	return acphost.RecordAs(acp.TextBlock("\n\n"+instructions), "")
}

func (d *acpDriver) current(run domain.RunID) *acpRun {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.runs[run]
}

func (d *acpDriver) stopping(r *acpRun) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return r.stopping
}

func (d *acpDriver) setRun(run domain.RunID, r *acpRun) {
	d.mu.Lock()
	if r.session != nil {
		// Before the session is published, so they keep their place ahead
		// of any prompt sent to it.
		queued := d.behind[run]
		for _, q := range queued {
			if result := q.InstructionResult(); result != nil {
				r.instructionResult = result
			}
		}
		delete(d.behind, run)
		d.s.startTransfer(run)
		defer d.s.endTransfer(run)
		d.mu.Unlock()
		if !r.session.Requeue(queued) {
			// The agent went away while its session opened, and not every
			// such end opens another.
			for _, q := range queued {
				q.Unsent()
				const title = "Message not delivered: agent connection closed"
				// Only a closed session has let go of the item log.
				if errors.Is(r.session.Notice("error", title, q.Text()), acphost.ErrClosed) {
					d.notice(run, "error", title, q.Text())
				}
			}
		}
		d.mu.Lock()
	}
	defer d.mu.Unlock()
	d.runs[run] = r
	r.settleTransferredInstructions()
	if r.session != nil {
		d.wakeLocked(run)
	}
}

func (d *acpDriver) wakeLocked(run domain.RunID) {
	if w := d.waiters[run]; w != nil {
		close(w.ch)
		delete(d.waiters, run)
	}
}

// disconnected records err as why the run has no agent session. A
// conversation the agent did not restore stays the one the run records,
// with the newest failure to open it, until a person retries the restore
// or starts a new one.
func (d *acpDriver) disconnected(entry *supervised, err error) *acpRun {
	slog.Warn("scheduler: enhanced session failed", "run", entry.runID, "error", err)
	d.s.mu.Lock()
	waits := entry.conversationErr != "" || notRestored(err) && entry.launchMode != domain.LaunchHeadless
	d.s.mu.Unlock()
	// Before the failure is published: a prompt sent from then on is parked.
	if waits {
		d.s.setConversationError(entry, err.Error(), false)
	}
	r := &acpRun{err: err}
	d.setRun(entry.runID, r)
	title := "Enhanced agent failed"
	if notRestored(err) {
		title = "Conversation not restored"
	}
	d.notice(entry.runID, "error", title, err.Error())
	d.unsentBehind(entry.runID)
	if errors.Is(err, errKeeperUnreached) {
		d.s.reopenOnWorker(entry)
	}
	return r
}

func (d *acpDriver) fail(entry *supervised, err error) {
	r := d.disconnected(entry, err)
	idle := agentstatus.Report{State: agentstatus.Idle, Reason: acpFailedReason + err.Error()}
	if d.oneShot(entry) {
		d.endOneShot(entry, r, false, idle)
		return
	}
	go d.report(entry.runID, idle)
}

// reportOpenError reports the failure of run's last open, for a caller
// whose open could not: a Relaunch's found the session still closed, and a
// move's only recorded it.
func (d *acpDriver) reportOpenError(run domain.RunID) {
	if err := d.openError(run); err != nil {
		d.report(run, agentstatus.Report{State: agentstatus.Idle, Reason: acpFailedReason + err.Error()})
	}
}

func (d *acpDriver) oneShot(entry *supervised) bool {
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return entry.launchMode == domain.LaunchHeadless
}

func (d *acpDriver) switchNotice(run domain.RunID, severity, title, description string) {
	defer d.lockOp(run)()
	d.notice(run, severity, title, description)
}

// notice appends to the item log of a run with no live session. The caller
// holds the run's op lock, so no session opens the log meanwhile.
func (d *acpDriver) notice(run domain.RunID, severity, title, description string) {
	log, err := acphost.OpenLogWithDurability(d.s.cfg.PTY.ItemLogPath(run), d.s.cfg.DurableHistory)
	if err != nil {
		slog.Warn("scheduler: open item log", "run", run, "error", err)
		return
	}
	if err := log.Append(&acphost.Item{Kind: acphost.KindNotice, Notice: &acphost.Notice{Severity: severity, Title: title, Description: description}}); err != nil {
		slog.Warn("scheduler: record notice", "run", run, "error", err)
	}
	if err := log.Close(); err != nil {
		slog.Warn("scheduler: close item log", "run", run, "error", err)
	}
	// A viewer may already be waiting for the next live session. A
	// sandbox exit can leave this notice as the last item indefinitely.
	d.mu.Lock()
	if d.opening[run] == nil {
		d.wakeLocked(run)
	}
	d.mu.Unlock()
}

func (d *acpDriver) record(entry *supervised, change func()) {
	if err := d.persist(entry, change); err != nil && !errors.Is(err, errUnsupervised) {
		slog.Warn("scheduler: persist enhanced session", "run", entry.runID, "error", err)
	}
}

var errUnsupervised = errors.New("the run is no longer supervised")

// persist applies change to entry and saves it, failing when it cannot.
func (d *acpDriver) persist(entry *supervised, change func()) error {
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	change()
	if d.s.runs[entry.runID] != entry {
		return errUnsupervised
	}
	return d.s.writeSidecar(entry.sidecar())
}

// charge publishes what the agent's running cost adds to the total the run was
// last charged, and saves the new total on the run's row and in its record
// only once it is published, so a failed publish is charged with the next
// total. A session
// being replaced can report after its successor; spendMu orders the two, and
// a total below the saved one that does not count from zero adds nothing.
// The first total of a row that does not know its cost adds no cost, and
// its measured tokens are still published.
func (d *acpDriver) charge(entry *supervised, sp acphost.Spend) {
	entry.spendMu.Lock()
	defer entry.spendMu.Unlock()
	d.s.mu.Lock()
	base, unknown := entry.agentCost, entry.agentCostUnknown
	d.s.mu.Unlock()
	baseline := unknown && !sp.FromZero
	switch {
	case sp.FromZero:
		base = 0
	case unknown:
		base = sp.Total
	}
	p := entry.uncharged
	p.InputTokens += sp.InputTokens
	p.OutputTokens += sp.OutputTokens
	p.CostUSD, p.Metered, p.Increment = sp.Total-base, true, true
	if p.CostUSD > 0 || baseline && p.InputTokens+p.OutputTokens > 0 {
		if _, err := d.s.cfg.Bus.Publish(context.Background(), events.Event{WorkspaceID: entry.workspaceID, RunID: entry.runID, Payload: p}); err != nil {
			slog.Warn("scheduler: publish the agent's spend", "run", entry.runID, "error", err)
			entry.uncharged = p
		} else {
			entry.uncharged, base = events.RunCostPayload{}, sp.Total
		}
	}
	d.record(entry, func() { entry.agentCost, entry.agentCostUnknown = base, false })
	if err := d.s.cfg.Store.SetRunAgentCost(context.Background(), entry.runID, base); err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("scheduler: record the agent's charged cost", "run", entry.runID, "error", err)
	}
}

// inputs reports r's pending requests while r is the run's agent. A stopped
// agent's callbacks can outlast a move's stop grace, and its requests are
// not the replacement's. d.mu takes no other lock, so it is held inside the
// scheduler's.
func (d *acpDriver) inputs(run domain.RunID, r *acpRun, pending []domain.RunInputRequest) {
	ours := func(*supervised) bool { return !d.stopping(r) }
	d.reportIf(run, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: pending}}}, ours)
}

// report hands the session's state to ReportAgentState.
func (d *acpDriver) report(run domain.RunID, report agentstatus.Report) {
	d.reportIf(run, report, nil)
}

// reportIf is report that applies nothing unless current, if set, holds
// under the scheduler's lock.
func (d *acpDriver) reportIf(run domain.RunID, report agentstatus.Report, current func(*supervised) bool) {
	d.mu.Lock()
	closed := d.closed
	d.mu.Unlock()
	if closed {
		return
	}
	if err := d.s.reportAgentStateIf(context.Background(), run, report, current); err != nil {
		slog.Debug("scheduler: enhanced session report not applied", "run", run, "error", err)
	}
}

func (d *acpDriver) activity(entry *supervised, kind, target string) {
	d.s.publish(context.Background(), events.Event{
		WorkspaceID: entry.workspaceID,
		RunID:       entry.runID,
		Payload: events.AgentEventPayload{
			Kind: events.AgentToolCall, Tool: kind, Verb: acphost.ToolVerb(kind), Detail: truncateRunes(target, 200),
		},
	})
}

func (d *acpDriver) resumeAfterPause(ctx context.Context, entry *supervised) error {
	// Behind a launch's open, which a pause does not wait for.
	defer d.lockOp(entry.runID)()
	if d.session(entry.runID) == nil {
		d.s.mu.Lock()
		entry.openCause = pausedFirst
		d.s.mu.Unlock()
		d.connectLocked(ctx, entry, openRestore)
		return nil
	}
	err := d.packSurviving(ctx, entry, pausedFirst)
	d.wakeIdle(entry.runID)
	return err
}

func (d *acpDriver) wakeIdle(run domain.RunID) {
	if c := d.s.coordinationSeam(); c != nil && c.enabled {
		c.svc.WakeIdle(run)
	}
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
