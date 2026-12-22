package ptyhost

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/contain"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// maxClientBuffer bounds the per-client pending output; a client that falls
// this far behind is force-detached so it can never block the agent.
const maxClientBuffer = 4 << 20

// resizeTimeout bounds each att.Resize call: geometry reconciliation runs
// off the session lock and a hung runtime must never wedge it forever.
const resizeTimeout = 5 * time.Second

// echoWindow bounds how long the terminal's echo of written input is still
// expected back. The line discipline echoes as it accepts the bytes, so
// anything later is the agent's own output; without the bound a terminal
// with echo off - every full-screen agent - would leave the expectation
// standing against whatever the agent printed next.
const echoWindow = time.Second

// paintQuiet is how long agent output stays liveness-silent after the
// session pokes the PTY with a redraw nudge. A TUI answers the nudge with
// a full repaint; those bytes prove nothing about the agent's progress,
// so they must not clear a stall the way a real answer would. Tests
// shorten it to keep assertions off the real window.
var paintQuiet = 3 * time.Second

// maxPendingEcho caps the echo the session tracks at once. An expectation
// past it is dropped whole: the bytes then count as the agent's, which only
// costs a stall one more threshold, where an unbounded queue would grow for
// as long as anyone kept steering.
const maxPendingEcho = 8 << 10

var errSlowClient = errors.New("ptyhost: client too slow, detached")

type pendingOutputEvent struct {
	end     int
	visible bool
	marker  string
}

// session is one persistent PTY session: the adopted attachment, its pump,
// transcript history, bounded replay ring for non-run terminals, and attached
// clients.
type session struct {
	run        SessionKey
	resumeID   string
	generation uint64
	att        runtime.Attachment
	tr         *castWriter
	// transcriptStart is the incarnation the session's transcript opened
	// with; it outlives tr, which the session's end closes. exited is set
	// when the process ended on its own rather than by StopSession, and
	// tapped once an output tap has read the session.
	transcriptStart int64
	exited          bool
	tapped          bool
	checkpoint      string
	checkpointMu    sync.Mutex
	checkpointSeq   uint64
	persisted       *checkpointCapture // the last capture written; checkpointMu guards it
	stdinMu         sync.Mutex
	stdin           io.WriteCloser

	mu                 sync.Mutex
	clients            map[*client]struct{}
	ring               *ring
	cols               uint // desired effective geometry
	rows               uint
	acceptedCols       uint // last runtime geometry accepted
	acceptedRows       uint
	lastResizeSequence TerminalSequence
	geoGen             uint64  // bumped whenever the PTY must be (re)sized
	geoApplied         uint64  // last geoGen an applier has picked up
	geoTold            [2]uint // last size the clients were told about
	ended              bool
	stopped            bool
	lastOut            time.Time
	lastIn             time.Time
	draftAt            time.Time
	paintQuietUntil    time.Time
	done               chan struct{}
	title              titleScanner
	modes              modeScanner
	screen             *terminalScreen
	pendingScreen      []byte
	pendingEvents      []pendingOutputEvent
	finalSnapshot      ScreenSnapshot
	checkpointErr      error
	finishDone         chan struct{}
	// applying is set while the transcript and the screen differ by the
	// output or resize being applied. It stays set when that does not
	// complete, and no checkpoint pairs the two from then on.
	applying         bool
	onTitle          func(string)
	revision         uint64
	geometryRevision uint64
	changed          chan struct{}
	development      bool
	// quiet is the output position up to which terminal queries are not
	// answered: a resumed terminal replays output whose queries were.
	quiet           TerminalSequence
	protocolPending []byte
	// rendered is the output position through which the screen queued a
	// reply to every query it answers, and replies how many it queued.
	rendered TerminalSequence
	replies  int
	// answering is set while respond writes replies it took from
	// protocolPending.
	answering    bool
	protocolWake chan struct{}
	protocolErr  error

	// pendingEcho is the echo the terminal still owes for input the server
	// wrote to the agent - an injected line, or a member's keystrokes. The
	// line discipline echoes them back through the PTY even when the agent
	// never reads it, so those bytes are not evidence the agent is alive;
	// see expectEcho and consumeEcho. echoDeadline expires the expectation.
	pendingEcho  []byte
	echoDeadline time.Time

	// resizeActive keeps new geometry-aware clients from joining between
	// the resize boundary and its resolution. resizeDone is closed only
	// after every existing client's boundary has been resolved.
	resizeActive bool
	resizeDone   chan struct{}

	// resizeMu serializes att.Resize applications. A boundary is queued for
	// geometry-aware clients before each application, so output delivery can
	// continue without taking this lock while the runtime is in flight.
	resizeMu sync.Mutex

	// forget, set for a sign-in tab, removes what was recorded of it once
	// it ends or stops: its output can show a sign-in link and code.
	forget func()
	// onFailed is told of a failure to handle the terminal, once it ended.
	onFailed func(error)
}

// currentPositionLocked returns the terminal boundary represented by screen.
// Callers hold s.mu.
func (s *session) currentPositionLocked() TerminalPosition {
	if s.ring != nil {
		return s.ring.position()
	}
	if s.finalSnapshot.Position.Epoch != "" {
		return s.finalSnapshot.Position
	}
	return TerminalPosition{Epoch: TerminalEpoch(s.resumeID)}
}

// screenSnapshotLocked atomically captures VT state and its output high-water.
// Callers hold s.mu.
func (s *session) screenSnapshotLocked() ScreenSnapshot {
	return makeScreenSnapshot(s.screen, s.modes, s.currentPositionLocked())
}

func (s *session) pump() {
	s.mu.Lock()
	att := s.att
	stopped := s.stopped
	s.mu.Unlock()
	if stopped || att == nil {
		return
	}
	out := att.Stdout()
	buf := make([]byte, 32*1024)
	for {
		n, err := out.Read(buf)
		if n > 0 && !s.deliver(buf[:n]) {
			s.end()
			return
		}
		if err != nil {
			s.end()
			return
		}
	}
}

type OutputObserver interface {
	AgentOutput([]byte, time.Time)
}

func (s *session) deliver(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	now := time.Now()
	observer, err := s.take(p, now)
	if err != nil {
		slog.Error("ptyhost: recording terminal output", "session", s.run, "err", err)
		return false
	}
	if observer != nil {
		observer.AgentOutput(p, now)
	}
	return true
}

// take gives p, read at now, to the session, and returns who is told that
// the agent wrote it, nil for nobody.
func (s *session) take(p []byte, now time.Time) (observer OutputObserver, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ended {
		return nil, nil
	}
	// These scanners and clocks describe when bytes arrived from the PTY,
	// rather than when a slow geometry RPC eventually lets the emulator
	// consume them.
	if s.consumeEcho(p, now) {
		observer, _ = s.att.(OutputObserver)
		if now.After(s.paintQuietUntil) {
			s.lastOut = now
		}
	}
	if s.tr == nil || !s.tr.durable {
		s.title.scan(p, s.onTitle)
	}
	for {
		if s.resizeActive {
			// Keep the one deferred buffer bounded. In particular, do not
			// publish p to the ring or clients before it fits: an attach
			// acknowledged at that cursor must never miss bytes that the
			// live screen has not consumed.
			if len(s.pendingScreen)+len(p) > maxClientBuffer {
				done := s.resizeDone
				if done == nil {
					// resizeActive and resizeDone are kept in lockstep. Be
					// defensive if a hand-built test session violates it.
					s.resizeActive = false
					continue
				}
				s.mu.Unlock()
				<-done
				s.mu.Lock()
				if s.stopped || s.ended {
					return observer, nil
				}
				continue
			}
			// A runtime can wait for its repaint to drain before returning
			// from Resize. Buffer it here and publish after syncing the geometry.
			if s.tr != nil && s.tr.durable {
				s.pendingScreen = append(s.pendingScreen, p...)
				return observer, nil
			}
			s.queuePendingOutputLocked(p, true, "")
			// Raw consumers (notably the adapter tap) must remain live while
			// the runtime RPC is in flight. Geometry-aware clients already
			// have an ordered boundary in front of this output, so enqueueing
			// it now preserves the same order for them too.
			for c := range s.clients {
				c.enqueue(p)
			}
			return observer, nil
		}
		return observer, s.commitOutputLocked(p, "")
	}
}

// queuePendingOutputLocked appends one ordered output event to the single
// bounded byte buffer held across a resize. visible controls sequence/ring
// publication; markers belong only to the transcript.
func (s *session) queuePendingOutputLocked(p []byte, visible bool, marker string) {
	s.pendingScreen = append(s.pendingScreen, p...)
	s.pendingEvents = append(s.pendingEvents, pendingOutputEvent{
		end:     len(s.pendingScreen),
		visible: visible,
		marker:  marker,
	})
}

// commitOutputLocked applies client-visible output to every durable/live
// representation, advancing the ring before enqueueing clients. Callers hold s.mu.
func (s *session) commitOutputLocked(p []byte, marker string) error {
	if len(p) == 0 {
		return nil
	}
	// A query is answered by the position before the output it is in, so
	// the output on either side of quiet is applied apart.
	if s.ring != nil {
		if at := s.ring.position().Sequence; at < s.quiet && s.quiet-at < TerminalSequence(len(p)) {
			n := int(s.quiet - at)
			if err := s.commitOutputLocked(p[:n], ""); err != nil {
				return err
			}
			p = p[n:]
		}
	}
	partial := s.applying
	s.applying = true
	if s.tr != nil {
		if s.tr.durable {
			if err := s.tr.commit(p, marker); err != nil {
				s.applying = partial
				return err
			}
			if marker == "" {
				s.title.scan(p, s.onTitle)
			}
		} else {
			s.tr.output(p)
			if marker != "" {
				s.tr.marker(marker)
			}
		}
	}
	s.renderLocked(p)
	s.modes.scan(p)
	if s.ring != nil {
		s.ring.write(p)
	}
	s.applying = partial
	s.maintainTranscriptLocked()
	s.changedLocked()
	for c := range s.clients {
		c.enqueue(p)
	}
	s.answeredLocked()
	return nil
}

// commitPendingOutputLocked applies output withheld while a resize RPC was in
// flight. The caller has already sent this data to live clients. Callers hold
// s.mu.
func (s *session) commitPendingOutputLocked(p []byte) {
	if len(p) == 0 {
		return
	}
	partial := s.applying
	s.applying = true
	s.applyPendingLocked(p)
	s.applying = partial
	s.maintainTranscriptLocked()
}

func (s *session) applyPendingLocked(p []byte) {
	s.renderLocked(p)
	s.modes.scan(p)
	s.changedLocked()
	if len(s.pendingEvents) == 0 {
		if s.ring != nil {
			s.ring.write(p)
		}
		if s.tr != nil {
			s.tr.output(p)
		}
		return
	}
	offset := 0
	for _, event := range s.pendingEvents {
		end := event.end
		if end < offset {
			continue
		}
		if end > len(p) {
			end = len(p)
		}
		chunk := p[offset:end]
		if event.visible && s.ring != nil {
			s.ring.write(chunk)
		}
		if s.tr != nil {
			s.tr.output(chunk)
			if event.marker != "" {
				s.tr.marker(event.marker)
			}
		}
		offset = end
		if offset == len(p) {
			break
		}
	}
	if offset < len(p) {
		if s.ring != nil {
			s.ring.write(p[offset:])
		}
		if s.tr != nil {
			s.tr.output(p[offset:])
		}
	}
}

// end marks the session ended after the agent exited: the transcript closes
// and every attachment drains to EOF, but the session stays queryable until
// StopSession.
func (s *session) end() {
	s.endWith(nil)
}

// fail ends a session whose terminal the server failed to handle. Its
// observations carry err, the output that waits for a resize is dropped
// unhandled, and the attachment closes, which ends the pump's read.
func (s *session) fail(err error) {
	s.mu.Lock()
	att := s.att
	s.mu.Unlock()
	if !s.endWith(err) {
		return
	}
	if s.onFailed != nil {
		defer s.onFailed(err)
	}
	if att != nil {
		_ = att.Close()
	}
}

func (s *session) endWith(failure error) bool {
	capture, begun := s.finish(func() bool {
		if s.ended || s.stopped {
			return false
		}
		if failure != nil {
			s.protocolErr = failure
			s.pendingScreen, s.pendingEvents = nil, nil
		}
		s.ended, s.exited = true, true
		return true
	})
	if !begun {
		return false
	}
	s.resizeMu.Lock()
	s.mu.Lock()
	tr := s.releaseScreenLocked()
	if !s.development {
		s.ring = nil // development output remains readable after process exit
	}
	if s.done != nil {
		close(s.done)
	}
	finishDone := s.finishDone
	s.mu.Unlock()
	s.resizeMu.Unlock()
	s.saveFinished(capture, tr, func() {})
	s.mu.Lock()
	// EOF must not expose a transcript whose final output is still buffered.
	for c := range s.clients {
		c.close(nil)
	}
	s.finishDone = nil
	close(finishDone)
	s.mu.Unlock()
	return true
}

// saveFinished writes what finish left of the session, and calls
// release before it forgets a sign-in tab.
func (s *session) saveFinished(capture *checkpointCapture, tr *castWriter, release func()) {
	contain.Run("save an ended terminal", string(s.run), func() {
		if s.forget != nil {
			defer s.forget()
		}
		defer release()
		if tr != nil {
			defer func() { _ = tr.close() }()
		}
		_ = s.persistCheckpoint(capture)
	}, nil)
}

// finish marks the session as over with begin, unless begin reports that it
// is, and then takes the last output and the final screen. A failure of that
// is contained: whoever waits on finishDone depends on the session's end. The
// caller goes on with releaseScreenLocked, saveFinished and finishDone.
func (s *session) finish(begin func() bool) (capture *checkpointCapture, begun bool) {
	contain.Run("finish a terminal", string(s.run), func() {
		// Finalization must not race an in-flight Resize: otherwise the
		// resize applier could write to a nil ring or the final snapshot
		// could capture the old grid while deferred output is still
		// outstanding.
		s.resizeMu.Lock()
		defer s.resizeMu.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		if begun = begin(); !begun {
			return
		}
		s.changedLocked()
		s.finishDone = make(chan struct{})
		if len(s.pendingScreen) > 0 {
			s.commitPendingOutputLocked(s.pendingScreen)
		}
		if s.screen == nil {
			return
		}
		capture, _ = s.captureCheckpointLocked()
		if capture != nil {
			s.finalSnapshot = capture.snapshot
		} else {
			s.finalSnapshot = s.screenSnapshotLocked()
		}
	}, func(err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.protocolErr = cmp.Or(s.protocolErr, err)
	})
	return capture, begun
}

// releaseScreenLocked lets go of the screen, the transcript and a pending
// resize of a session finish ended. Callers hold s.resizeMu and s.mu.
func (s *session) releaseScreenLocked() *castWriter {
	s.pendingEvents, s.pendingScreen = nil, nil
	if s.screen != nil && (!s.development || s.stopped) {
		s.screen.dispose()
		s.screen = nil
	}
	tr := s.tr
	s.tr = nil
	if done := s.resizeDone; done != nil {
		s.resizeDone = nil
		s.resizeActive = false
		close(done)
	} else {
		s.resizeActive = false
	}
	return tr
}

func (s *session) stop() error {
	for {
		var finishing chan struct{}
		stopped := false
		capture, begun := s.finish(func() bool {
			finishing, stopped = s.finishDone, s.stopped
			if s.stopped || s.ended && s.finishDone != nil {
				return false
			}
			s.stopped = true
			return true
		})
		if !begun {
			if finishing != nil {
				<-finishing
			}
			if stopped {
				return nil
			}
			continue
		}
		s.resizeMu.Lock()
		s.mu.Lock()
		tr := s.releaseScreenLocked()
		// The sessions map keeps a lightweight stopped entry so StopSession
		// remains idempotent. Release all attachment and transcript state that
		// would otherwise retain runtime stream buffers for the life of the host.
		att := s.att
		clients := s.clients
		s.ring = nil
		s.protocolPending = nil
		s.clients = nil
		s.att = nil
		s.stdin = nil
		s.title = titleScanner{}
		s.modes = modeScanner{}
		s.pendingEcho = nil
		s.onTitle = nil
		if !s.ended && s.done != nil {
			close(s.done)
		}
		finishDone := s.finishDone
		s.mu.Unlock()
		s.resizeMu.Unlock()
		s.saveFinished(capture, tr, func() {
			for c := range clients {
				c.close(nil)
			}
			if att != nil {
				_ = att.Close()
			}
		})
		close(finishDone)
		return nil
	}
}

func (s *session) isActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.stopped && !s.ended
}

func (s *session) lastOutput() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return time.Time{}, false
	}
	return s.lastOut, true
}

func (s *session) lastInput() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return time.Time{}, false
	}
	return s.lastIn, true
}

func (s *session) addClient(c *client) error {
	return s.addClientCommitted(context.Background(), c)
}

// addClientCommitted admits c while the session lock is held. The caller must
// invoke this only after any authority lock it needs, preserving the
// control-then-session lock order. The lock keeps output and geometry from
// observing a client whose admission has not completed. A canceled context
// abandons the admission before the client is retained, and no resize is
// scheduled until the method succeeds.
func (s *session) addClientCommitted(ctx context.Context, c *client) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		s.mu.Lock()
		if s.resizeActive || s.resizeDone != nil {
			done := s.resizeDone
			s.mu.Unlock()
			// Do not let a fresh attach's replay bypass an active
			// geometry boundary. Waiting is outside mu so output,
			// resize completion, and existing clients continue.
			if done == nil {
				select {
				case <-ctx.Done():
					return ctx.Err()
				default:
					continue
				}
			}
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		if s.stopped || s.ended {
			stopped, done := s.stopped, s.finishDone
			s.mu.Unlock()
			// Both errors admit disk replay, which needs the final cast flush.
			if done != nil {
				select {
				case <-done:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if stopped {
				return ErrNoSession
			}
			return ErrSessionEnded
		}
		defer s.mu.Unlock()
		return s.admitLocked(ctx, c)
	}
}

func (s *session) admitLocked(ctx context.Context, c *client) error {
	c.replayCols, c.replayRows = s.acceptedCols, s.acceptedRows
	if c.replayCols == 0 || c.replayRows == 0 {
		c.replayCols, c.replayRows = s.cols, s.rows
	}
	// A resumed terminal can consume a raw gap only when its position
	// belongs to this exact terminal epoch and no accepted resize occurred
	// before that gap. Resize events are not in the raw ring, so a
	// non-empty gap crossing one must rebuild the screen.
	if c.resume && c.position.Epoch != "" {
		if missed, ok := s.ring.since(c.position); ok &&
			((!c.snapshot && !s.development) || c.position.Sequence >= s.lastResizeSequence) {
			c.setReplay(missed)
			c.resumed = true
		}
	}
	if !c.resumed {
		if c.screen || s.development {
			c.setReplay(s.screenSnapshotLocked().Data)
		} else if _, isRun := s.run.Run(); isRun {
			replay, replayBytes, err := s.tr.snapshot(c.sessionReplay)
			if err != nil {
				return fmt.Errorf("ptyhost: snapshot session transcript: %w", err)
			}
			c.replay = replay
			c.replayBytes = replayBytes
		} else if c.snapshot {
			c.setReplay(s.screenSnapshotLocked().Data)
		} else {
			// A raw byte tail no longer carries modes set at startup.
			c.setReplay(append(s.modes.preamble(), s.ring.bytes()...))
		}
	}
	if err := ctx.Err(); err != nil {
		c.close(nil)
		return err
	}
	// The replay and this position are captured under the same lock. New
	// output is queued only after the client is registered here.
	c.position = s.ring.position()
	s.clients[c] = struct{}{}
	// Any join can change who imposes, not just this client: the mirror
	// that was alone here a moment ago no longer is. Raw replay needs
	// a redraw; snapshots and successful resumes already hold the screen.
	s.reconcileLocked((!s.development || !c.readOnly) && !c.snapshot && !c.resumed && c.cols != 0 && c.rows != 0)
	return nil
}

func (s *session) setClientReadOnly(c *client, readOnly bool) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return ErrNoSession
	}
	if _, ok := s.clients[c]; !ok {
		return ErrNoSession
	}
	if s.ended {
		return ErrSessionEnded
	}
	if c.readOnly == readOnly {
		return nil
	}
	c.readOnly = readOnly
	s.reconcileLocked(false)
	return nil
}
func (s *session) clientAttached(c *client) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.ended {
		return false
	}
	_, ok := s.clients[c]
	return ok
}
func (s *session) writeClientStdinContext(ctx context.Context, c *client, p []byte, typed bool) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return ErrNoSession
	}
	if s.ended {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	if _, ok := s.clients[c]; !ok || c.readOnly {
		s.mu.Unlock()
		return ErrWriteDenied
	}
	s.lastIn = time.Now()
	s.mu.Unlock()
	if err := s.writeStdinContextLocked(ctx, p); err != nil || !typed {
		return err
	}
	// Still under stdinMu: inject must not land between keys and their record.
	s.noteTyped(p)
	return nil
}

// noteTyped records what a person typed on an attach: p ending in Enter
// submits what is in the agent's input box, and anything else leaves a
// draft there. Alt+Enter, ESC CR, is a newline in the draft.
func (s *session) noteTyped(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p[len(p)-1] == '\r' && !bytes.HasSuffix(p, []byte("\x1b\r")) {
		s.draftAt = time.Time{}
	} else {
		s.draftAt = time.Now()
	}
}

func (s *session) removeClient(c *client) {
	s.mu.Lock()
	if _, ok := s.clients[c]; ok {
		delete(s.clients, c)
		// Leaving can promote the client left behind, so the size is
		// recomputed whoever it was that went.
		if !s.ended && !s.stopped {
			s.reconcileLocked(false)
		}
	}
	s.mu.Unlock()
	c.close(nil)
}

func (s *session) resizeClient(c *client, cols, rows uint) {
	if validateScreenDimensions(cols, rows) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clients[c]; !ok {
		return
	}
	c.cols, c.rows = cols, rows
	if s.imposesNow(c) && !s.ended && !s.stopped {
		s.reconcileLocked(s.geoApplied != s.geoGen)
	}
}

// reconcileLocked recomputes the effective PTY size as the per-dimension
// minimum over the clients that impose one (see imposesNow), records it, and
// schedules the att.Resize application off the lock (a slow runtime resize
// must never stall output delivery). With no such client the size stays
// unchanged; a fresh screen-bearing client can still force a redraw nudge at
// that current size.
func (s *session) reconcileLocked(force bool) {
	// Development geometry is an explicitly admitted physical mutation. A
	// client's join, detach, or read-only transition must never queue a resize
	// that can outlive its controller generation.
	if s.development {
		return
	}
	var cols, rows uint
	found := false
	for c := range s.clients {
		if !s.imposesNow(c) {
			continue
		}
		if !found {
			cols, rows = c.cols, c.rows
			found = true
			continue
		}
		cols = min(cols, c.cols)
		rows = min(rows, c.rows)
	}
	if !found {
		if !force {
			return
		}
		cols, rows = s.cols, s.rows
	}
	changed := cols != s.cols || rows != s.rows
	if !changed && !force {
		return
	}
	s.cols, s.rows = cols, rows
	s.geoGen++
	// One applier owns each scheduled boundary. A resize update that arrives
	// while its RPC is in flight only advances geoGen; the applier schedules
	// the next generation after it commits this one.
	if s.resizeDone == nil {
		s.resizeDone = make(chan struct{})
		go s.applyResize()
	}
}

// applyResize applies one recorded geometry to the attachment with a redraw
// nudge (rows-1 then rows) so TUIs repaint. Before entering the runtime call
// it inserts an unresolved boundary in every existing GeometryWriter queue.
// Output delivery remains live for raw clients while the runtime is in
// flight, but screen, ring, and cast publication wait for the accepted
// geometry. Each RPC is bounded by resizeTimeout.
func (s *session) applyResize() {
	_ = s.applyResizeContext(context.Background())
}

func (s *session) applyResizeContext(parent context.Context) (err error) {
	var next bool
	var historyErr error
	contain.Run("resize a terminal", string(s.run), func() {
		next, historyErr, err = s.resizeTerminal(parent)
	}, func(failure error) {
		err = failure
		s.fail(failure)
	})
	if historyErr != nil {
		slog.Error("ptyhost: recording terminal resize", "session", s.run, "err", historyErr)
		s.end()
		return historyErr
	}
	if next {
		go s.applyResize()
	}
	return err
}

// resizeTerminal applies the latest geometry and reports whether another
// one waits, what kept the change out of the history, and what the runtime
// answered.
func (s *session) resizeTerminal(parent context.Context) (next bool, historyErr, rpcErr error) {
	s.resizeMu.Lock()
	defer s.resizeMu.Unlock()
	s.mu.Lock()
	if s.geoApplied == s.geoGen || s.ended || s.stopped || s.att == nil {
		done := s.resizeDone
		s.resizeActive = false
		s.resizeDone = nil
		if done != nil {
			close(done)
		}
		s.mu.Unlock()
		return false, nil, ErrSessionEnded
	}
	gen := s.geoGen
	s.geoApplied = gen
	cols, rows := s.cols, s.rows
	att := s.att
	done := s.resizeDone
	if done == nil {
		done = make(chan struct{})
		s.resizeDone = done
	}
	s.resizeActive = true
	var targets []resizeTarget
	for c := range s.clients {
		boundary := newResizeBoundary()
		if c.enqueueResizeBoundary(boundary) {
			targets = append(targets, resizeTarget{client: c, boundary: boundary})
		}
	}
	s.mu.Unlock()
	// Signal only after results are installed, but before releasing resizeMu:
	// end/stop can then safely finalize immediately after this operation. A
	// boundary a result coalesced into was signaled by its own operation.
	defer func() {
		for _, target := range targets {
			target.boundary.signal()
		}
	}()

	ctx, cancel := context.WithTimeout(parent, resizeTimeout)
	defer cancel()
	if rows > 1 && !s.development {
		_ = att.Resize(ctx, cols, rows-1)
	}
	rpcErr = att.Resize(ctx, cols, rows)
	rpcOK := rpcErr == nil

	s.mu.Lock()
	defer s.mu.Unlock()
	applied := rpcOK && !s.ended && !s.stopped
	s.paintQuietUntil = time.Now().Add(paintQuiet)
	changed := cols != s.acceptedCols || rows != s.acceptedRows
	partial := s.applying
	s.applying = partial || applied && changed
	if applied && changed && s.tr != nil {
		s.tr.resize(cols, rows)
		if s.tr.durable {
			historyErr = s.tr.syncHistory()
			applied = historyErr == nil
		}
	}
	if applied {
		s.acceptedCols, s.acceptedRows = cols, rows
		if s.screen != nil {
			_ = s.screen.resize(cols, rows)
		}
		if changed {
			s.geometryRevision++
			s.changedLocked()
		}
	} else if s.geoGen == gen && gen > 0 {
		// Keep this generation eligible for a later retry without spinning a
		// retry loop here. A subsequent client resize or attach calls force.
		s.geoApplied = gen - 1
	}
	s.applying = partial
	if len(s.pendingScreen) > 0 {
		if s.tr != nil && s.tr.durable {
			if historyErr == nil {
				historyErr = s.commitOutputLocked(s.pendingScreen, "")
			}
		} else {
			s.commitPendingOutputLocked(s.pendingScreen)
		}
		s.pendingEvents = nil
		s.pendingScreen = nil
	}
	if applied && changed && s.ring != nil {
		// A resume position below this point crosses the geometry event and
		// must rebuild from the now-committed screen rather than consume a
		// raw gap against the old grid.
		s.lastResizeSequence = s.ring.position().Sequence
	}
	tell := applied && s.geoTold != [2]uint{cols, rows}
	if tell {
		s.geoTold = [2]uint{cols, rows}
	}
	for _, target := range targets {
		target.client.resolveResizeBoundary(target.boundary, cols, rows, tell)
	}
	// Every completed RPC releases its boundary and lets output between this
	// operation and a newer one use the geometry the runtime just accepted.
	s.resizeActive = false
	s.resizeDone = nil
	if done != nil {
		close(done)
	}
	next = s.geoGen != gen && !s.ended && !s.stopped && s.att != nil
	if next {
		// Reserve the next applier before dropping s.mu; otherwise a resize
		// update in this small handoff window could launch a duplicate
		// applier that closes the next generation's boundary.
		s.resizeDone = make(chan struct{})
	}
	return next, historyErr, rpcErr
}

// stdinWriteTimeout is an upper bound supplied to context-aware runtime
// writers even when the caller has no deadline. A canceled attach only
// interrupts its own physical write; it never closes shared stdin.
const stdinWriteTimeout = 5 * time.Second

// writeStdinContext is the cancellable injection/input path. Production
// runtime writers implement runtime.ContextWriter, which interrupts one
// bounded write by deadline without closing or half-closing shared stdin.
func (s *session) writeStdinContext(ctx context.Context, p []byte) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	return s.writeStdinContextLocked(ctx, p)
}

// errWriteNotStarted marks a stdin write refused before its first byte.
var errWriteNotStarted = errors.New("ptyhost: stdin write not started")

func (s *session) writeStdinContextLocked(ctx context.Context, p []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", errWriteNotStarted, err)
	}
	s.mu.Lock()
	if s.stopped || s.stdin == nil {
		s.mu.Unlock()
		return ErrNoSession
	}
	if s.ended {
		s.mu.Unlock()
		return ErrSessionEnded
	}
	stdin := s.stdin
	s.expectEcho(p, time.Now())
	s.mu.Unlock()

	writeCtx, cancel := context.WithTimeout(ctx, stdinWriteTimeout)
	defer cancel()
	var n int
	var err error
	if writer, ok := stdin.(runtime.ContextWriter); ok {
		n, err = writer.WriteContext(writeCtx, p)
	} else {
		// Narrow in-process test attachments may only provide io.Writer. They
		// are not cancellable, but retain the same serialized write path.
		n, err = stdin.Write(p)
	}
	if err != nil {
		s.dropEcho()
		return fmt.Errorf("ptyhost: stdin write: %w", err)
	}
	if n != len(p) {
		s.dropEcho()
		return fmt.Errorf("ptyhost: stdin write: %w", io.ErrShortWrite)
	}
	return nil
}
func (s *session) annotateInjection(ctx context.Context, actorName, actorColor, message string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	safeActor, safeMessage := bannerText(actorName), bannerText(message)
	banner := renderBanner(safeActor, actorColor, safeMessage)
	marker := "inject by " + safeActor + ": " + safeMessage
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		if s.stopped {
			return ErrNoSession
		}
		if s.ended {
			return ErrSessionEnded
		}
		if s.resizeActive && ((s.tr != nil && s.tr.durable) || len(s.pendingScreen)+len(banner) > maxClientBuffer) {
			done := s.resizeDone
			if done == nil {
				s.resizeActive = false
				continue
			}
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
			}
			s.mu.Lock()
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}
		if s.resizeActive {
			s.queuePendingOutputLocked(banner, true, marker)
			// Live clients stay responsive while durable publication waits for
			// the resize boundary; pendingEvents preserves this exact order.
			for c := range s.clients {
				c.enqueue(banner)
			}
		} else {
			if err := s.commitOutputLocked(banner, marker); err != nil {
				return err
			}
		}
		return nil
	}
}

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
	// submitAfterPaste puts the submit sequence in a later read than the
	// paste: Gemini CLI turns an Enter within 30 ms of input into a newline,
	// and Cursor CLI folds one within 75 ms into the paste. inject holds
	// stdinMu across the pause so no other input lands in between.
	submitAfterPaste = 200 * time.Millisecond
)

// pasteMode reports whether the terminal of a session that takes input has
// bracketed paste mode on, and the transcript its input is recorded in.
func (s *session) pasteMode() (bracketed bool, tr *castWriter, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.stdin == nil {
		return false, nil, ErrNoSession
	}
	if s.ended {
		return false, nil, ErrSessionEnded
	}
	// Output held behind a resize has not reached s.modes yet.
	modes := modeScanner{state: s.modes.state, params: slices.Clone(s.modes.params), set: maps.Clone(s.modes.set)}
	modes.scan(s.pendingScreen)
	return modes.set[2004], s.tr, nil
}

func (s *session) inject(ctx context.Context, actorName, actorColor, message, submit string, pasted bool) error {
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	bracketed, tr, err := s.pasteMode()
	if err != nil {
		return err
	}
	if pasted && !bracketed {
		return ErrPasteModeOff
	}
	// stdinMu can be held for long, and nothing is written yet.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("ptyhost: inject: %w: %w", domain.ErrPromptNotSent, err)
	}
	writeCtx, line := ctx, message+submit
	if bracketed {
		// Removing one end marker can join the bytes around it into
		// another, so each is dropped as soon as its last byte lands.
		paste := make([]byte, 0, len(pasteStart)+len(message)+len(pasteEnd))
		paste = append(paste, pasteStart...)
		for i := 0; i < len(message); i++ {
			paste = append(paste, message[i])
			if n := len(paste) - len(pasteEnd); string(paste[n:]) == pasteEnd {
				paste = paste[:n]
			}
		}
		paste = append(paste, pasteEnd...)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ptyhost: inject: %w: %w", domain.ErrPromptNotSent, err)
		}
		// Once a paste starts, the caller can no longer cut it short: a
		// paste missing its end marker swallows later input, and one left
		// unsubmitted would be pasted twice by a retry.
		writeCtx = context.WithoutCancel(ctx)
		if err := s.writeStdinContextLocked(writeCtx, paste); err != nil {
			return fmt.Errorf("ptyhost: inject: %w", err)
		}
		time.Sleep(submitAfterPaste)
		line = submit
	}
	if err := s.writeStdinContextLocked(writeCtx, []byte(line)); err != nil {
		if !bracketed && errors.Is(err, errWriteNotStarted) {
			return fmt.Errorf("ptyhost: inject: %w: %w", domain.ErrPromptNotSent, err)
		}
		return fmt.Errorf("ptyhost: inject: %w", err)
	}
	s.mu.Lock()
	s.draftAt = time.Time{}
	s.mu.Unlock()
	return s.annotateDelivered(ctx, tr, actorName, actorColor, message)
}

// annotateDelivered draws the banner for a message the agent already has:
// neither the caller leaving nor the session ending in this window may turn
// delivered input into a reported failure, which would invite a
// double-submitting retry.
func (s *session) annotateDelivered(ctx context.Context, tr *castWriter, actorName, actorColor, message string) error {
	if err := s.annotateInjection(context.WithoutCancel(ctx), actorName, actorColor, message); err != nil {
		if errors.Is(err, ErrSessionEnded) || errors.Is(err, ErrNoSession) {
			if tr == nil {
				return nil
			}
			err = tr.lateMarker("inject by " + bannerText(actorName) + ": " + bannerText(message))
		}
		if err != nil {
			slog.Error("ptyhost: recording delivered input", "session", s.run, "err", err)
		}
	}
	return nil
}

// expectEcho queues the bytes the terminal will echo back for input the
// server just wrote to the agent's stdin. The line discipline rewrites
// every lone CR or LF as CRLF (ICRNL and ONLCR) and renders any other
// control byte in hat notation (ECHOCTL), TAB excepted, so a multi-line or
// control-bearing steer echoes as something quite unlike what was written.
// The editing characters are left out: DEL and the other VERASE/VKILL
// bindings are consumed by the line editor, which repaints rather than
// echoes them, so they take the divergence path and cost a stall one more
// threshold instead of being modelled wrongly here. An expectation too
// large to hold is dropped whole rather than half-matched. Callers hold
// mu, and stdinMu so the queue keeps the order the writes reach the PTY.
func (s *session) expectEcho(in []byte, now time.Time) {
	echo := make([]byte, 0, len(in)+8)
	for _, b := range in {
		switch {
		case b == '\r' || b == '\n':
			echo = append(echo, '\r', '\n')
		case b == '\t':
			echo = append(echo, b)
		case b < 0x20:
			echo = append(echo, '^', b^0x40)
		default:
			echo = append(echo, b)
		}
	}
	if len(s.pendingEcho)+len(echo) > maxPendingEcho {
		s.pendingEcho = nil
		return
	}
	s.pendingEcho = append(s.pendingEcho, echo...)
	s.echoDeadline = now.Add(echoWindow)
}

// dropEcho forgets the queued echo after a failed stdin write: bytes that
// never reached the terminal are never echoed, and discounting them would
// eat the agent's own output instead.
func (s *session) dropEcho() {
	s.mu.Lock()
	s.pendingEcho = nil
	s.mu.Unlock()
}

// consumeEcho strips the echo the session is still owed from the head of p
// and reports whether anything is left over - that leftover is the agent
// talking. The terminal echoes written input back through the PTY even when
// the agent never reads it, so an echo alone must not refresh the liveness
// clock. Two things end the expectation: the first byte that diverges from
// it, and echoWindow passing, since a terminal that is going to echo does
// so as it accepts the bytes. Either way the bytes count as the agent's,
// which is the safe direction. Callers hold mu.
func (s *session) consumeEcho(p []byte, now time.Time) bool {
	if len(s.pendingEcho) > 0 && now.After(s.echoDeadline) {
		s.pendingEcho = nil
	}
	n := 0
	for n < len(p) && n < len(s.pendingEcho) && p[n] == s.pendingEcho[n] {
		n++
	}
	if n < len(p) && n < len(s.pendingEcho) {
		s.pendingEcho = nil
		return true
	}
	s.pendingEcho = s.pendingEcho[n:]
	return n < len(p)
}

// renderBanner renders an attributed injection banner shown to viewers and
// recorded in the transcript; it is never written to the agent's input.
func renderBanner(actorName, actorColor, message string) []byte {
	var b bytes.Buffer
	b.WriteString("\r\n")
	b.WriteString(attribution.ANSI(actorColor))
	fmt.Fprintf(&b, "\x1b[7m ▸ %s injects \x1b[0m %s\r\n", actorName, message)
	return b.Bytes()
}

// bannerText keeps user-controlled message bytes from becoming terminal
// control sequences in the transcript or another member's terminal.
func bannerText(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			fmt.Fprintf(&b, "\\x%02X", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
