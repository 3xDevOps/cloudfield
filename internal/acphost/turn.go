package acphost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// turnAck resolves when the agent accepts a turn's prompt (its first update
// or request) or answers it.
type turnAck struct {
	done      chan struct{}
	err       error
	delivered func(error)
	mailWake  bool
	// tag is the prompt's, confirmed once the agent accepts it: only then
	// is it known to have reached the agent.
	tag string
}

func (s *Session) resolveLocked(a *turnAck, err error) {
	select {
	case <-a.done:
		return
	default:
	}
	if err != nil && s.closingLocked() {
		err = ErrPromptUnaccepted
	}
	a.err = err
	close(a.done)
	if err == nil && a.tag != "" {
		tag := a.tag
		s.notify.push(func() { s.confirm(tag) })
	}
	if a.delivered == nil {
		return
	}
	if err != nil && !errors.Is(err, ErrClosed) {
		err = fmt.Errorf("acphost: %w: %w", domain.ErrPromptRefused, err)
	}
	s.callback(func() { a.delivered(err) })
}

// steerWaitingTimeout bounds the agent's answer to one steer of
// steerWaitingLocked.
const steerWaitingTimeout = 15 * time.Second

type queuedPrompt struct {
	blocks    []acp.ContentBlock
	delivered func(error)
	tag       string
	// at is when the prompt was first queued, kept when it is handed on or
	// put back.
	at time.Time
	// noticed says NoticeQueued recorded the notice that the prompt waits
	// behind a turn; it travels with the prompt as at does.
	noticed bool
	// shown is the session's shown when the prompt reached it: its turn
	// clears only a warning a state carried before then.
	shown int
	// rebuild is WithRebuild's for the prompt's sender, nil for none.
	rebuild           Rebuild
	instructionResult <-chan bool
	// steer has the prompt join the turn once the agent's open requests are
	// answered.
	steer bool
	// A transient notice must not start a new turn if steering loses the race.
	inTurnOnly bool
}

// Rebuild gives again the blocks of a prompt that waited for a turn to
// end, as they are sent to the agent. done is called once the agent took
// the prompt, refused it, or promptAcceptGrace passed.
type Rebuild func(ctx context.Context, blocks []acp.ContentBlock) (rebuilt []acp.ContentBlock, done func())

type rebuildKey struct{}

// WithRebuild has r build the prompt sent with ctx again should it wait
// for a turn to end, at the turn's start or at a steer of it.
func WithRebuild(ctx context.Context, r Rebuild) context.Context {
	return context.WithValue(ctx, rebuildKey{}, r)
}

type instructionResultKey struct{}

// WithInstructions marks a prompt carrying first-message instructions.
// result reports whether the prompt delivered them.
func WithInstructions(ctx context.Context, result <-chan bool) context.Context {
	return context.WithValue(ctx, instructionResultKey{}, result)
}

// InstructionResult is the signal from WithInstructions, nil for a prompt
// without the instructions.
func (q Queued) InstructionResult() <-chan bool { return q.prompt.instructionResult }

// Queued is a prompt that waited for a turn to end when its session was
// detached.
type Queued struct{ prompt queuedPrompt }

// Text is the prompt's text, cut to what a notice holds.
func (q Queued) Text() string {
	body, _ := cutTail(blocksText(q.prompt.blocks), maxTextSegment)
	return body
}

// Unsent tells the prompt's sender that no agent took it.
func (q Queued) Unsent() {
	if q.prompt.delivered != nil {
		q.prompt.delivered(ErrClosed)
	}
}

// Tag is what WithTag marked the prompt with, "" for none.
func (q Queued) Tag() string { return q.prompt.tag }

// NotTaken tells the prompt's sender that it was not handed to the agent.
func (q Queued) NotTaken() {
	if q.prompt.delivered != nil {
		q.prompt.delivered(ErrNotTaken)
	}
}

// LetGo takes the prompts sent with WithTag(tag) for a tag in tags off the
// queue behind the turn, telling each sender that it was not handed to the
// agent, and reports whether it found any.
func (s *Session) LetGo(tags map[string]bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.queue)
	s.queue = slices.DeleteFunc(s.queue, func(q queuedPrompt) bool {
		if q.tag == "" || !tags[q.tag] {
			return false
		}
		if q.delivered != nil {
			s.callback(func() { q.delivered(ErrNotTaken) })
		}
		return true
	})
	return len(s.queue) < n
}

func blocksText(blocks []acp.ContentBlock) string {
	var text strings.Builder
	for _, b := range blocks {
		if b.Text != nil {
			text.WriteString(recordedText(b.Text))
		}
	}
	return text.String()
}

// recordedMeta is the _meta key RecordAs sets. The ACP SDK sends a text
// block's type and text alone, so the agent never receives it.
const recordedMeta = "cloudfield.recorded"

// RecordAs has the transcript, and a notice about the prompt, record text
// for b, a text block, in place of what b sends the agent.
func RecordAs(b acp.ContentBlock, text string) acp.ContentBlock {
	b.Text.Meta = map[string]any{recordedMeta: text}
	return b
}

const deliveryMeta = "cloudfield.delivery"

// WithDelivery marks an instruction block for recovery by the keeper.
// The marker stays off the agent wire like RecordAs.
func WithDelivery(b acp.ContentBlock, id int64) acp.ContentBlock {
	if b.Text.Meta == nil {
		b.Text.Meta = map[string]any{}
	}
	b.Text.Meta[deliveryMeta] = id
	return b
}

func recordedText(b *acp.ContentBlockText) string {
	if text, ok := b.Meta[recordedMeta].(string); ok {
		return text
	}
	return b.Text
}

// Requeue puts prompts Detach returned from the run's earlier session behind
// this one's turn, in their order and ahead of nothing already queued; with
// no turn running the first starts one. It reports false, taking none, once
// the session is closing.
func (s *Session) Requeue(prompts []Queued) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingLocked() {
		return false
	}
	for _, q := range prompts {
		q.prompt.shown = s.shown
		s.queue = append(s.queue, q.prompt)
	}
	if !s.turnActive && !s.autonomous {
		if next, ok := s.nextLocked(); ok {
			s.startTurnLocked(next.blocks, next.rebuild, next.delivered, next.tag)
		}
	}
	return true
}

// takeLocked has Config.Take record that the prompt tagged tag is handed to
// the agent now. An untagged prompt is the server's and needs no record.
func (s *Session) takeLocked(tag string) error {
	if s.historyErr != nil {
		return s.historyErr
	}
	if tag == "" || s.cfg.Take == nil {
		return nil
	}
	return s.cfg.Take(tag)
}

// confirm has Config.Confirm record that the write of the prompt tagged tag
// to the agent is done.
func (s *Session) confirm(tag string) {
	if tag != "" && s.cfg.Confirm != nil {
		s.cfg.Confirm(tag)
	}
}

// giveBackLocked has Config.GiveBack record that the prompt tagged tag,
// which takeLocked let through, waits for the agent again.
func (s *Session) giveBackLocked(tag string) error {
	if tag == "" || s.cfg.GiveBack == nil {
		return nil
	}
	return s.cfg.GiveBack(tag)
}

// nextLocked takes the first queued prompt that takeLocked lets through off
// the queue. Each sender of one before it is told why its prompt was not.
func (s *Session) nextLocked() (queuedPrompt, bool) {
	for len(s.queue) > 0 {
		next := s.queue[0]
		s.queue = s.queue[1:]
		err := s.takeLocked(next.tag)
		if err == nil {
			return next, true
		}
		if next.delivered != nil {
			s.callback(func() { next.delivered(err) })
		}
	}
	return queuedPrompt{}, false
}

type tagKey struct{}

// WithTag marks the prompt sent with ctx as delivering what tag names, such
// as a room message id. A keeper reports the tags of prompts that reached
// the agent while their server went away.
func WithTag(ctx context.Context, tag string) context.Context {
	return context.WithValue(ctx, tagKey{}, tag)
}

func tagOf(ctx context.Context) string {
	tag, _ := ctx.Value(tagKey{}).(string)
	return tag
}

// Prompt sends input to the agent. With no turn running it starts one and
// returns once the agent accepted it; a refusal is an error. While a turn
// runs, steer asks the agent to add the input to that turn if it advertises
// steering, once its open requests are answered; otherwise the input waits
// for the turn to end. delivered, if set, is called once for a prompt that
// started, awaited or joined a turn, in the order the agent took its prompts:
// with nil when the agent accepted it, or with why it never did. queued says
// the prompt waited for a turn to end.
func (s *Session) Prompt(ctx context.Context, blocks []acp.ContentBlock, steer bool, delivered func(queued bool, err error)) (Receipt, error) {
	if len(blocks) == 0 {
		return Receipt{}, errors.New("acphost: empty prompt")
	}
	if err := s.validatePromptImages(blocks); err != nil {
		return Receipt{}, err
	}
	s.mu.Lock()
	if s.closingLocked() {
		s.mu.Unlock()
		return Receipt{}, ErrPromptUnsent
	}
	tag := tagOf(ctx)
	s.yieldAutonomousLocked()
	if !s.turnActive && !s.autonomous {
		if err := s.takeLocked(tag); err != nil {
			s.mu.Unlock()
			return Receipt{}, err
		}
		ack := s.startTurnLocked(blocks, nil, report(delivered, false), tag)
		s.mu.Unlock()
		return awaitAccept(ctx, ack)
	}
	rebuild, _ := ctx.Value(rebuildKey{}).(Rebuild)
	result, _ := ctx.Value(instructionResultKey{}).(<-chan bool)
	q := queuedPrompt{instructionResult: result, blocks: blocks, delivered: report(delivered, true), tag: tag, at: time.Now(), shown: s.shown, rebuild: rebuild}
	if !steer || !s.conn.Info().Steering {
		s.queue = append(s.queue, q)
		s.mu.Unlock()
		return Receipt{Outcome: OutcomeQueued}, nil
	}
	if s.conn.requestOpen() || s.steeringWaiting || s.steerWaitingAtLocked() >= 0 {
		q.steer = tag != ""
		s.queue = append(s.queue, q)
		s.mu.Unlock()
		return Receipt{Outcome: OutcomeQueued}, nil
	}
	return s.steerLocked(ctx, q, report(delivered, false), false)
}

// steerWaitingAtLocked is the index of the first prompt that waits for the
// agent's requests to be answered, or -1.
func (s *Session) steerWaitingAtLocked() int {
	return slices.IndexFunc(s.queue, func(q queuedPrompt) bool { return q.steer })
}

// steerWaitingLocked sends the prompts that waited for the agent's requests
// to be answered into the turn, in queue order. The agent's own progress
// calls it, because requestClosed runs before the agent has the answer.
func (s *Session) steerWaitingLocked() {
	if s.steeringWaiting || s.conn.requestOpen() || s.steerWaitingAtLocked() < 0 {
		return
	}
	s.steeringWaiting = true
	go func() {
		for {
			s.mu.Lock()
			i := s.steerWaitingAtLocked()
			if i < 0 || s.closingLocked() || s.conn.requestOpen() {
				s.steeringWaiting = false
				s.mu.Unlock()
				return
			}
			q := s.queue[i]
			s.mu.Unlock()
			ctx, cancel := context.WithTimeout(s.ctx, steerWaitingTimeout)
			_, err := s.SteerQueued(ctx, q.tag)
			cancel()
			switch {
			case err == nil, errors.Is(err, ErrNotQueued), errors.Is(err, ErrRequestOpen), errors.Is(err, ErrNoSteering),
				errors.Is(err, ErrNotTaken), errors.Is(err, ErrPromptUnsent):
			case q.delivered != nil:
				q.delivered(fmt.Errorf("%w: %w", ErrPromptUnaccepted, err))
			}
		}
	}()
}

// SteerQueued asks the agent to add the prompt queued under tag to the
// running turn, taking it off the queue: nothing is sent unless it was still
// queued, so it reaches the agent once, here or at the turn's end. Its
// delivered callback reports it as for Prompt. Should the turn end before
// the steer arrives, the prompt starts a turn or goes back to the front of
// the queue. A steer that failed is not queued again: the agent may have it.
// ErrPromptUnsent says the session is closing: the prompt is settled as
// queued prompts are then, or as unsent when it was out of the queue.
func (s *Session) SteerQueued(ctx context.Context, tag string) (Receipt, error) {
	// Wait outside s.mu so the turn can drain the queue. A timeout here
	// must leave the prompt queued and its delivery record untouched.
	if err := s.conn.steerWrite.LockContext(ctx); err != nil {
		return Receipt{}, err
	}
	reserved := true
	defer func() {
		if reserved {
			s.conn.steerWrite.Unlock()
		}
	}()
	s.mu.Lock()
	if s.closingLocked() {
		s.mu.Unlock()
		return Receipt{}, ErrPromptUnsent
	}
	i := slices.IndexFunc(s.queue, func(q queuedPrompt) bool { return q.tag == tag })
	if tag == "" || i < 0 {
		s.mu.Unlock()
		return Receipt{}, ErrNotQueued
	}
	if !s.conn.Info().Steering {
		s.queue[i].steer = false
		s.mu.Unlock()
		return Receipt{}, ErrNoSteering
	}
	if s.conn.requestOpen() {
		s.queue[i].steer = true
		s.mu.Unlock()
		return Receipt{}, ErrRequestOpen
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return Receipt{}, err
	}
	q := s.queue[i]
	q.steer = false
	s.queue = slices.Delete(s.queue, i, i+1)
	reserved = false
	r, err := s.steerLocked(ctx, q, q.delivered, true)
	switch {
	case q.delivered == nil:
	case errors.Is(err, ErrNotTaken):
		q.delivered(err)
	case errors.Is(err, ErrPromptUnsent):
		// The agent refused the steer once its turn had ended, and the
		// session's queue was settled or handed on without this prompt.
		q.delivered(ErrClosed)
	}
	return r, err
}

// Behind is a tagged prompt queued behind the running turn.
type Behind struct {
	Tag string
	// QueuedAt is when the prompt was first queued; TurnStartedAt when the
	// turn it waits behind started.
	QueuedAt, TurnStartedAt time.Time
	// Steerable says SteerQueued can send it into that turn.
	Steerable bool
	// Noticed says NoticeQueued recorded its notice.
	Noticed bool
}

// QueuedBehind lists the tagged prompts queued behind the running turn, in
// queue order. A prompt is queued only while a turn runs.
func (s *Session) QueuedBehind() []Behind {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingLocked() {
		return nil
	}
	var behind []Behind
	for _, q := range s.queue {
		if q.tag != "" {
			behind = append(behind, Behind{Tag: q.tag, QueuedAt: q.at, TurnStartedAt: s.turnAt.UTC(), Steerable: s.conn.Info().Steering, Noticed: q.noticed})
		}
	}
	return behind
}

// SteerNotice offers advisory text only to a running, steerable turn. Unlike
// a member's prompt, a late notice must not queue or start a turn of its own.
func (s *Session) SteerNotice(ctx context.Context, text string) (bool, error) {
	s.mu.Lock()
	if s.closingLocked() || !s.turnActive || !s.conn.Info().Steering {
		s.mu.Unlock()
		return false, nil
	}
	q := queuedPrompt{blocks: []acp.ContentBlock{acp.TextBlock(text)}, inTurnOnly: true}
	r, err := s.steerLocked(ctx, q, nil, false)
	return r.Outcome == OutcomeInjected, err
}

// steerLocked sends q to the running turn and unlocks s.mu. now reports a
// prompt the turn or a new turn took; q.delivered one that waits for the
// next turn, at the front of the queue when front is set.
func (s *Session) steerLocked(ctx context.Context, q queuedPrompt, now func(error), front bool) (Receipt, error) {
	blocks, tag := q.blocks, q.tag
	steer := s.conn.steer
	if front {
		steer = s.conn.steerReserved
	}
	if err := s.takeLocked(tag); err != nil {
		if front {
			s.conn.steerWrite.Unlock()
		}
		s.mu.Unlock()
		return Receipt{}, err
	}
	if s.resets(blocks) {
		s.clearedLocked()
		s.steeredReset = true
	}
	starting, joined := s.starting, s.turn
	s.mu.Unlock()

	done := func() {}
	if front && q.rebuild != nil {
		blocks, done = q.rebuild(ctx, blocks)
	}
	outcome, err := steer(ctx, blocks, tag)
	done()
	if err != nil {
		return Receipt{}, err
	}
	if outcome == OutcomeInjected || outcome == "startedNewTurn" {
		s.confirm(tag)
	}
	var cancelErr error
	if outcome == "startedNewTurn" {
		// The agent ignored idleBehavior promptRequired and ran the input as
		// a turn of its own. ACP reports a turn's end only in the
		// session/prompt response, so the host cannot see that turn end,
		// and its next session/prompt would reach a busy agent. Stop it.
		cancelErr = s.conn.cancel(ctx)
	}
	s.mu.Lock()
	switch outcome {
	case OutcomeInjected:
		// The agent adds input only to a turn whose prompt it accepted. A
		// later turn may have started while the steer was answered.
		if starting != nil && s.starting == starting {
			s.acceptedLocked()
		}
		s.userMessageLocked(blocks, tag, joined)
		if now != nil {
			s.callback(func() { now(nil) })
		}
		s.mu.Unlock()
		return Receipt{Outcome: OutcomeInjected}, nil
	case "startedNewTurn":
		// The agent has the input; re-sending it would deliver it twice.
		s.userMessageLocked(blocks, tag, s.turn)
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{
			Severity:    "warning",
			Title:       "Steered message stopped",
			Description: "The agent started a turn of its own for this message instead of adding it to the running turn, so Cloudfield cancelled that turn. The agent has the message; send a new prompt to continue.",
		}})
		s.mu.Unlock()
		return Receipt{}, errors.Join(fmt.Errorf("acphost: %s: the agent answered startedNewTurn despite idleBehavior promptRequired; its turn was cancelled", methodSteering), cancelErr)
	case "promptRequired":
		// The turn ended before the steer reached the agent.
		if q.inTurnOnly {
			s.mu.Unlock()
			return Receipt{}, nil
		}
	default:
		s.mu.Unlock()
		return Receipt{}, fmt.Errorf("acphost: %s: unknown outcome %q", methodSteering, outcome)
	}
	if s.closingLocked() {
		s.mu.Unlock()
		return Receipt{}, ErrPromptUnsent
	}
	// The agent did not get it: it is handed over again, or waits again.
	if err := s.giveBackLocked(tag); err != nil {
		s.mu.Unlock()
		return Receipt{}, err
	}
	s.yieldAutonomousLocked()
	if !s.turnActive && !s.autonomous {
		if err := s.takeLocked(tag); err != nil {
			s.mu.Unlock()
			return Receipt{}, err
		}
		if !front {
			// Its sender holds what the blocks were built under until
			// this returns.
			q.rebuild = nil
		}
		ack := s.startQueuedLocked(q, now)
		s.mu.Unlock()
		return awaitAccept(ctx, ack)
	}
	if front {
		s.queue = slices.Insert(s.queue, 0, q)
	} else {
		s.queue = append(s.queue, q)
	}
	s.mu.Unlock()
	return Receipt{Outcome: OutcomeQueued}, nil
}

func report(delivered func(queued bool, err error), queued bool) func(error) {
	if delivered == nil {
		return nil
	}
	return func(err error) { delivered(queued, err) }
}

// awaitAccept reports a turn's prompt sent once the agent accepted it, or
// once promptAcceptGrace passed without a refusal.
func awaitAccept(ctx context.Context, ack *turnAck) (Receipt, error) {
	grace := time.NewTimer(promptAcceptGrace)
	defer grace.Stop()
	select {
	case <-ack.done:
		if errors.Is(ack.err, ErrClosed) {
			return Receipt{}, ack.err
		}
		if ack.err != nil {
			return Receipt{}, fmt.Errorf("acphost: %w: %w", domain.ErrPromptRefused, ack.err)
		}
	case <-grace.C:
		return Receipt{Outcome: OutcomeSent, Grace: true}, nil
	case <-ctx.Done():
		return Receipt{}, ctx.Err()
	}
	return Receipt{Outcome: OutcomeSent}, nil
}

const mailOrigin = "mail"

type mailWakeKey struct{}

// WithMailWake distinguishes an inbox prompt from other idle prompts such
// as a report reminder. Only inbox prompts can be offered again on sign-in.
func WithMailWake(ctx context.Context) context.Context {
	return context.WithValue(ctx, mailWakeKey{}, mailOrigin)
}

// PromptIdle starts a turn only when no prompt or autonomous turn is running
// or owed and no prompt is queued, and reports whether it did once the agent
// accepted the prompt. delivered, if set, is called once for a prompt that
// started a turn, as for Prompt.
func (s *Session) PromptIdle(ctx context.Context, blocks []acp.ContentBlock, delivered func(error)) (bool, error) {
	if err := s.validatePromptImages(blocks); err != nil {
		return false, err
	}
	s.mu.Lock()
	if s.closingLocked() {
		s.mu.Unlock()
		return false, ErrPromptUnsent
	}
	if s.turnActive || s.autonomous || s.owingLocked() || len(s.queue) > 0 {
		s.mu.Unlock()
		return false, nil
	}
	if s.historyErr != nil {
		err := s.historyErr
		s.mu.Unlock()
		return false, err
	}
	origin, _ := ctx.Value(mailWakeKey{}).(string)
	ack := s.beginTurnLocked(blocks, nil, delivered, tagOf(ctx), origin)
	s.mu.Unlock()
	if _, err := awaitAccept(ctx, ack); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Session) validatePromptImages(blocks []acp.ContentBlock) error {
	if !s.conn.Info().PromptImages {
		for _, block := range blocks {
			if block.Image != nil {
				return ErrUnsupportedImage
			}
		}
	}
	return nil
}

func (s *Session) startTurnLocked(blocks []acp.ContentBlock, rebuild Rebuild, delivered func(error), tag string) *turnAck {
	s.warning = ""
	return s.beginTurnLocked(blocks, rebuild, delivered, tag, "")
}

func (s *Session) startQueuedLocked(q queuedPrompt, delivered func(error)) *turnAck {
	if q.shown != s.warnings {
		return s.beginTurnLocked(q.blocks, q.rebuild, delivered, q.tag, "")
	}
	return s.startTurnLocked(q.blocks, q.rebuild, delivered, q.tag)
}

// beginTurnLocked starts a turn that keeps the warning: a prompt the server
// sends, such as the report reminder that holds back the end of the turn
// that warned, has no member to see it.
func (s *Session) beginTurnLocked(blocks []acp.ContentBlock, rebuild Rebuild, delivered func(error), tag, origin string) *turnAck {
	// Before the turn is recorded: Cancel does not take mu, and a cancel
	// sent after the turn shows in the log must wait for its prompt.
	sent := s.conn.w.sendingPrompt(tag, s.turn+1)
	ack := &turnAck{done: make(chan struct{}), delivered: delivered, tag: tag, mailWake: origin == mailOrigin}
	s.starting = ack
	s.turn++
	s.turnActive, s.holdIdle, s.owedUntil, s.unrecorded = true, false, time.Time{}, nil
	s.turnAt = time.Now()
	s.emitLocked(Item{Kind: KindTurnStart, Origin: origin})
	if s.historyErr == nil {
		s.relogTasksLocked()
	}
	if s.historyErr == nil {
		s.userMessageLocked(blocks, tag, s.turn)
	}
	if s.historyErr != nil {
		sent()
		if _, _, open := s.log.state(); open {
			s.emitLocked(Item{Kind: KindTurnEnd, StopReason: "error"})
		}
		s.starting = nil
		s.turnActive = false
		s.resolveLocked(ack, errors.Join(s.historyErr, s.giveBackLocked(tag)))
		return ack
	}
	if s.resets(blocks) {
		s.clearedLocked()
	}
	s.stateLocked(TurnState{Working: true, Reason: "prompt"})
	if s.cfg.TitleLookup > 0 && s.proj.title == "" && s.conn.Info().List {
		time.AfterFunc(s.cfg.TitleLookup, s.lookupTitle)
	}
	if s.cfg.Files != nil {
		var ctx context.Context
		ctx, s.stopFiles = context.WithCancel(s.ctx)
		go s.recordFiles(ctx)
	}
	if rebuild == nil {
		go s.runTurn(blocks, ack, sent)
		return ack
	}
	go func() {
		rebuilt, done := rebuild(s.ctx, blocks)
		go func() {
			_, _ = awaitAccept(s.ctx, ack)
			done()
		}()
		s.runTurn(rebuilt, ack, sent)
	}()
	return ack
}

func (s *Session) recordFiles(ctx context.Context) {
	tree := s.cfg.Files(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if tree != "" && ctx.Err() == nil {
		s.emitLocked(Item{Kind: KindFiles, Tree: tree})
	}
}

func (s *Session) stopFilesLocked() {
	if s.stopFiles != nil {
		s.stopFiles()
		s.stopFiles = nil
	}
}

// lookupTitle adopts the title session/list reports for this session. An
// agent lists a session it has not titled under its latest prompt, which is
// not a title.
func (s *Session) lookupTitle() {
	s.mu.Lock()
	prompted := s.prompted
	skip := s.closed || s.proj.title != "" || prompted == ""
	s.mu.Unlock()
	if skip {
		return
	}
	var cursor string
	for range titleLookupPages {
		sessions, next, err := s.conn.listSessions(s.ctx, s.cfg.Cwd, cursor)
		if err != nil {
			if s.ctx.Err() == nil {
				s.logger.Warn("acphost: look up the session title", "err", err)
			}
			return
		}
		i := slices.IndexFunc(sessions, func(listed SessionSummary) bool { return listed.SessionID == s.conn.SessionID() })
		if i >= 0 {
			title := strings.Join(strings.Fields(sessions[i].Title), " ")
			s.mu.Lock()
			if s.proj.title == "" && !strings.HasPrefix(prompted, strings.TrimSpace(strings.TrimSuffix(title, "…"))) {
				s.proj.title = title
				s.emitLocked(Item{Kind: KindSessionInfo, Title: title})
			}
			s.mu.Unlock()
			return
		}
		if next == "" {
			return
		}
		cursor = next
	}
}

// acceptedLocked resolves the starting turn's prompt as accepted.
func (s *Session) acceptedLocked() {
	if s.starting != nil {
		s.resolveLocked(s.starting, nil)
		s.starting = nil
	}
}

func (s *Session) userMessageLocked(blocks []acp.ContentBlock, tag string, turn int64) {
	if turn == s.turn {
		turn = 0
	}
	s.proj.closeText()
	var text, sent strings.Builder
	var attachments []Content
	var forAgent []acp.ContentBlock
	for _, b := range blocks {
		if forAgentOnly(b) {
			forAgent = append(forAgent, b)
			continue
		}
		if b.Text != nil {
			text.WriteString(recordedText(b.Text))
			sent.WriteString(b.Text.Text)
		} else {
			attachments = append(attachments, contentRef(b))
		}
	}
	s.prompted = strings.Join(strings.Fields(sent.String()), " ")
	s.message = UserMessage{Turn: s.turn, MessageID: rand.Text(), Text: text.String(), Context: forAgent}
	body, cut := cutTail(text.String(), maxTextSegment)
	s.emitLocked(Item{Kind: KindMessage, Truncated: cut, Message: &Message{
		Role: "user", MessageID: s.message.MessageID, Text: body, Attachments: attachments, Complete: true, PromptTag: tag, PromptTurn: turn,
	}})
}

// UserMessage is the latest prompt's text as the member wrote it, without
// the blocks meant for the agent alone, which Context holds, and the turn
// it was sent in.
type UserMessage struct {
	Turn      int64
	MessageID string
	Text      string
	Context   []acp.ContentBlock
}

// CurrentPrompt is the latest prompt while the turn it started or joined
// still runs; false during an autonomous turn, once the turn ended and on a
// restored session before its first prompt.
func (s *Session) CurrentPrompt() (UserMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.turnActive || s.closingLocked() || s.message.MessageID == "" || s.message.Turn != s.turn {
		return UserMessage{}, false
	}
	return s.message, true
}

// forAgentOnly reports a block annotated for the agent's audience alone,
// which the transcript does not record.
func forAgentOnly(b acp.ContentBlock) bool {
	var a *acp.Annotations
	switch {
	case b.Text != nil:
		a = b.Text.Annotations
	case b.Resource != nil:
		a = b.Resource.Annotations
	}
	return a != nil && len(a.Audience) > 0 && !slices.Contains(a.Audience, acp.RoleUser)
}

// runTurn runs the turn blocks start, or with no blocks the adopted turn
// whose prompt an earlier server process sent.
func (s *Session) runTurn(blocks []acp.ContentBlock, ack *turnAck, sent func()) {
	// Queued instructions can be rebuilt just before this write.
	var delivery int64
	for _, block := range blocks {
		if block.Text == nil {
			continue
		}
		if id, ok := block.Text.Meta[deliveryMeta].(int64); ok {
			delivery = id
			break
		}
	}
	in := s.conn.w
	in.mu.Lock()
	in.promptDelivery = delivery
	in.mu.Unlock()
	stop, spent, err := s.conn.prompt(s.ctx, blocks)
	sent()
	if err != nil && s.cfg.ClaudeCode && claudeProfileError(err) {
		err = claudeProfileFailure{err}
	}
	// Finish the wake before the session becomes idle or starts its next
	// queued prompt. Neither a queue nor the restart limit settles mail.
	if ack.mailWake && s.cfg.OnMailWakeEnd != nil && (err == nil || AuthRequired(err)) {
		s.cfg.OnMailWakeEnd(err != nil)
	}
	lost := blocks == nil && errors.Is(err, errNothingToAdopt)
	if err != nil {
		s.askLost()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended++
	s.turnEnded.Broadcast()
	// A lost connection whose input broke ends too: its output was closed.
	if err != nil && (s.conn.closed() || s.lost) {
		// Record what the agent sent before it went away ahead of the
		// interruption. Its answer barrier, released above, is among it.
		s.mu.Unlock()
		s.conn.delivered()
		s.mu.Lock()
	}
	if err != nil && s.detached && (s.conn.closed() || s.lost) {
		s.silent = true
	}
	s.resolveLocked(ack, err)
	if s.starting == ack {
		s.starting = nil
	}
	if s.closed {
		return
	}
	s.proj.endTurn()
	s.compacting = false
	reason := stop
	var failed error
	switch {
	case lost:
		reason = "interrupted"
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: "Cloudfield's server restarted and the agent's keeper no longer had the turn's prompt in flight."}})
	case err != nil && (s.conn.closed() || s.conn.inputBroken()):
		reason = "interrupted"
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: err.Error()}})
	case s.hostClosed && (err != nil || stop == "cancelled"):
		// The agent answered its input closing; a restore must resume the
		// turn, not take it as cancelled or failed.
		reason = "interrupted"
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Turn interrupted", Description: "Cloudfield closed the agent connection before the turn finished."}})
	case err != nil:
		reason, failed = "error", err
		s.emitLocked(Item{Kind: KindNotice, Notice: &Notice{Severity: "error", Title: "Prompt failed", Description: err.Error()}})
	case stop == "end_turn" && s.conn.Info().Name == codexAdapter && policyRefusal(s.log):
		reason = "refusal"
	}
	if reason == "cancelled" {
		s.endedInTurn = false
		s.dismissLocked()
	}
	s.spend.InputTokens += spent.InputTokens
	s.spend.OutputTokens += spent.OutputTokens
	if err == nil && s.resets(blocks) {
		s.reportSpendLocked()
		s.spend, s.spendDue = Spend{FromZero: true}, true
	}
	// Only an adopted turn has no blocks: a reset steered into it before the
	// adoption is not known.
	if s.steeredReset || blocks == nil {
		s.clearedLocked()
	}
	s.promptTurnEndedLocked(reason)
	s.turnActive = false
	if !s.closingLocked() {
		if next, ok := s.nextLocked(); ok {
			s.startQueuedLocked(next, next.delivered)
			return
		}
	}
	s.followUpLocked()
	s.idleStop = reason
	switch {
	case failed != nil:
		// Tasks still report back; the failure shows until the agent works
		// again.
		s.holdIdle, s.idleStop = true, ""
		s.stateLocked(TurnState{Reason: reason, Failed: failed})
	case reason == "interrupted":
		s.stateLocked(TurnState{Reason: reason})
	default:
		s.settleLocked()
	}
}

// promptTurnEndedLocked records the end of a prompt turn.
func (s *Session) promptTurnEndedLocked(stop string) {
	s.emitLocked(Item{Kind: KindTurnEnd, StopReason: stop})
	if s.cfg.OnTurnEnd != nil {
		s.callback(func() { s.cfg.OnTurnEnd(stop) })
	}
}

// promptAnswered returns once the turn whose session/prompt the agent just
// answered has ended, so the updates the agent sends after its answer are
// not taken for that turn.
func (s *Session) promptAnswered() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers++
	s.awaitTurnEndsLocked(s.answers)
}

// awaitTurnEndsLocked waits until the ends of the first n turns are recorded.
func (s *Session) awaitTurnEndsLocked(n int64) {
	for s.ended < n && !s.closed {
		s.turnEnded.Wait()
	}
}
