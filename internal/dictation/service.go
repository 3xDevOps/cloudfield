package dictation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Backend turns speech into text. Service reaches the speech engine only
// through it.
type Backend interface {
	// Available reports whether dictation can be offered.
	Available() bool
	// Transcribe returns the text of pcm, PCM16 mono SampleRate samples,
	// with hints applied.
	Transcribe(ctx context.Context, member domain.MemberID, pcm []byte, hints []string) (string, error)
	// Open starts a live dictation. It may take as long as an engine start.
	Open(ctx context.Context, member domain.MemberID, hints []string) (Live, error)
	Close() error
}

// Live is one live dictation. Service never calls it from two goroutines
// at once.
type Live interface {
	// Add appends pcm, the samples that follow those added before. It
	// does not decode.
	Add(pcm []byte)
	// Text returns the text that will not change any more and the text
	// after it that may, hints applied.
	Text(ctx context.Context) (committed, tentative string, err error)
	// Finish returns the whole text, hints applied. Drop follows it.
	Finish(ctx context.Context) (string, error)
	// Drop ends the dictation and forgets its audio.
	Drop()
}

const (
	// MaxChunkBytes bounds one dictation.stream call's audio, 1.375 s, so
	// its request line stays under the server's 64 KiB frame.
	MaxChunkBytes = 44000
	maxSessions   = 16
)

// sessionIdle drops a live dictation the browser stopped calling. A
// variable so a test can shorten it.
var sessionIdle = 30 * time.Second

// Service checks dictation requests and keeps each member's live dictation.
// Audio and text live only in memory: nothing here writes or logs them.
type Service struct {
	backend Backend

	mu       sync.Mutex
	sessions map[domain.MemberID]*session
	closed   bool
}

// session is one member's live dictation. Service.mu guards calls, used
// and idle; mu orders the calls and guards the rest.
type session struct {
	id    string
	calls int
	used  time.Time
	idle  *time.Timer

	mu     sync.Mutex
	live   Live
	seq    int
	bytes  int
	answer protocol.DictationStreamResult
	ended  bool
}

func New(backend Backend) *Service {
	return &Service{backend: backend, sessions: map[domain.MemberID]*session{}}
}

func (s *Service) Installed() bool { return s.backend.Available() }

// Transcribe returns the text of wav, a clip ParseWAV accepts, with hints
// applied. Errors are *protocol.Error.
func (s *Service) Transcribe(ctx context.Context, member domain.MemberID, wav []byte, hints []string) (string, error) {
	if err := checkHints(hints); err != nil {
		return "", invalid(err.Error())
	}
	pcm, err := ParseWAV(wav)
	if err != nil {
		return "", invalid(err.Error())
	}
	return s.backend.Transcribe(ctx, member, pcm, hints)
}

func checkChunk(seq int, pcm []byte) error {
	switch {
	case seq < 0:
		return invalid(fmt.Sprintf("seq is %d; a dictation starts at seq 0", seq))
	case len(pcm) > MaxChunkBytes:
		return invalid(fmt.Sprintf("audio is %d bytes; one dictation.stream call carries at most %d bytes, 1.375 s", len(pcm), MaxChunkBytes))
	case len(pcm)%2 != 0:
		return invalid(fmt.Sprintf("audio is %d bytes, not whole 16-bit samples", len(pcm)))
	}
	return nil
}

// Stream applies one dictation.stream call whose decoded audio is pcm. A
// backend error ends the dictation and is returned as it is.
func (s *Service) Stream(ctx context.Context, member domain.MemberID, p protocol.DictationStreamParams, pcm []byte) (protocol.DictationStreamResult, error) {
	var none protocol.DictationStreamResult
	if err := checkChunk(p.Seq, pcm); err != nil {
		return none, err
	}
	if p.Seq == 0 {
		if err := checkHints(p.Hints); err != nil {
			return none, invalid(err.Error())
		}
	}
	sess, err := s.join(ctx, member, p)
	if err != nil {
		return none, err
	}
	defer s.callDone(member, sess)
	defer sess.mu.Unlock()
	return s.apply(ctx, member, sess, p, pcm)
}

// join returns the session p calls with its mu held and the call counted.
// A seq 0 naming a new session opens it in place of the member's other
// one, holding its mu so a resend waits for the open.
func (s *Service) join(ctx context.Context, member domain.MemberID, p protocol.DictationStreamParams) (*session, error) {
	s.mu.Lock()
	old := s.sessions[member]
	switch {
	case old != nil && old.id == p.Session:
		old.calls++
		s.mu.Unlock()
		old.mu.Lock()
		return old, nil
	case p.Seq > 0:
		s.mu.Unlock()
		return nil, endedError(p.Session)
	case s.closed:
		s.mu.Unlock()
		return nil, unavailable("dictation is shutting down")
	case old == nil && len(s.sessions) >= maxSessions:
		n := len(s.sessions)
		s.mu.Unlock()
		return nil, unavailable(fmt.Sprintf("dictation is busy: %d people are dictating; try again", n))
	}
	sess := &session{id: p.Session, seq: -1, calls: 1}
	sess.mu.Lock()
	s.sessions[member] = sess
	s.mu.Unlock()
	if old != nil {
		s.end(member, old)
	}
	var err error
	if sess.live, err = s.backend.Open(ctx, member, p.Hints); err != nil {
		s.drop(member, sess)
		sess.mu.Unlock()
		s.callDone(member, sess)
		return nil, err
	}
	return sess, nil
}

// apply runs call p on sess, whose mu the caller holds.
func (s *Service) apply(ctx context.Context, member domain.MemberID, sess *session, p protocol.DictationStreamParams, pcm []byte) (protocol.DictationStreamResult, error) {
	var none protocol.DictationStreamResult
	switch {
	case p.Seq == sess.seq:
		return sess.answer, nil
	case sess.ended:
		return none, endedError(sess.id)
	case p.Seq != sess.seq+1:
		return none, invalid(fmt.Sprintf("seq %d is out of order: dictation session %s expects seq %d", p.Seq, sess.id, sess.seq+1))
	case p.Cancel:
		s.drop(member, sess)
		sess.seq, sess.answer = p.Seq, none
		return none, nil
	case sess.bytes+len(pcm) > MaxDataBytes:
		return none, invalid(fmt.Sprintf("audio would make the dictation %.1f s long; dictation takes at most %d s", float64(sess.bytes+len(pcm))/(SampleRate*2), MaxSeconds))
	}
	sess.live.Add(pcm)
	sess.bytes += len(pcm)
	answer := sess.answer
	var err error
	switch {
	case p.Final:
		answer.Tentative = ""
		answer.Committed, err = sess.live.Finish(ctx)
	case !p.More:
		answer.Committed, answer.Tentative, err = sess.live.Text(ctx)
	}
	if err != nil || p.Final {
		s.drop(member, sess)
	}
	if err != nil {
		return none, err
	}
	sess.seq, sess.answer = p.Seq, answer
	return answer, nil
}

// callDone counts a call out of sess. The last one out starts its idle
// clock.
func (s *Service) callDone(member domain.MemberID, sess *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess.calls--
	if sess.calls > 0 || s.sessions[member] != sess {
		return
	}
	if sess.idle != nil {
		sess.idle.Stop()
	}
	sess.used = time.Now()
	sess.idle = time.AfterFunc(sessionIdle, func() { s.expire(member, sess) })
}

// expire drops sess if no call came since its idle clock started; the
// check covers a timer that fired as a call began.
func (s *Service) expire(member domain.MemberID, sess *session) {
	s.mu.Lock()
	idle := s.sessions[member] == sess && sess.calls == 0 && time.Since(sess.used) >= sessionIdle
	if idle {
		delete(s.sessions, member)
	}
	s.mu.Unlock()
	if idle {
		s.end(member, sess)
	}
}

// end drops sess once the call holding it, if any, returns.
func (s *Service) end(member domain.MemberID, sess *session) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if !sess.ended {
		s.drop(member, sess)
	}
}

// drop ends sess, whose mu the caller holds, and forgets its audio.
func (s *Service) drop(member domain.MemberID, sess *session) {
	s.mu.Lock()
	if s.sessions[member] == sess {
		delete(s.sessions, member)
	}
	if sess.idle != nil {
		sess.idle.Stop()
	}
	s.mu.Unlock()
	if sess.live != nil {
		sess.live.Drop()
	}
	sess.live, sess.ended = nil, true
}

// Close drops every live dictation, after the call each is running, and
// closes the backend.
func (s *Service) Close() error {
	s.mu.Lock()
	s.closed = true
	sessions := s.sessions
	s.sessions = map[domain.MemberID]*session{}
	s.mu.Unlock()
	for member, sess := range sessions {
		s.end(member, sess)
	}
	return s.backend.Close()
}

func endedError(session string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("dictation session %s has ended, or the server restarted; start dictating again", session)}
}

func invalid(msg string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: msg}
}

func unavailable(msg string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeUnavailable, Message: msg}
}
