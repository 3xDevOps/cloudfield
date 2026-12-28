package dictation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// fakeBackend records what Service asks of it. Its live dictations answer
// with how many Text calls and bytes they have seen. When held is set,
// Text signals started and waits for held.
type fakeBackend struct {
	held, started chan struct{}

	mu     sync.Mutex
	opens  []fakeOpen
	lives  []*fakeLive
	err    error
	closed bool
}

type fakeOpen struct {
	member domain.MemberID
	hints  []string
}

type fakeLive struct {
	b                 *fakeBackend
	bytes, texts      int
	finished, dropped bool
}

func (b *fakeBackend) Available() bool { return true }

func (b *fakeBackend) Transcribe(context.Context, domain.MemberID, []byte, []string) (string, error) {
	return "", errors.New("not used")
}

func (b *fakeBackend) Open(_ context.Context, member domain.MemberID, hints []string) (Live, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := &fakeLive{b: b}
	b.opens = append(b.opens, fakeOpen{member, hints})
	b.lives = append(b.lives, l)
	return l, nil
}

func (b *fakeBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

func (b *fakeBackend) live(i int) fakeLive {
	b.mu.Lock()
	defer b.mu.Unlock()
	return *b.lives[i]
}

func (b *fakeBackend) fail(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.err = err
}

func (l *fakeLive) Add(pcm []byte) {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	l.bytes += len(pcm)
}

func (l *fakeLive) Text(context.Context) (string, string, error) {
	if l.b.held != nil {
		l.b.started <- struct{}{}
		<-l.b.held
	}
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	if l.b.err != nil {
		return "", "", l.b.err
	}
	l.texts++
	return fmt.Sprintf("text %d", l.texts), fmt.Sprintf("%d bytes", l.bytes), nil
}

func (l *fakeLive) Finish(context.Context) (string, error) {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	l.finished = true
	return fmt.Sprintf("all %d bytes", l.bytes), nil
}

func (l *fakeLive) Drop() {
	l.b.mu.Lock()
	defer l.b.mu.Unlock()
	l.dropped = true
}

// newService closes the service after the test, which stops its idle
// timers.
func newService(t *testing.T, b Backend) *Service {
	svc := New(b)
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

type stream struct {
	svc     *Service
	member  domain.MemberID
	session string
}

func (st stream) call(seq int, pcm []byte, set ...func(*protocol.DictationStreamParams)) (protocol.DictationStreamResult, error) {
	p := protocol.DictationStreamParams{Session: st.session, Seq: seq}
	for _, f := range set {
		f(&p)
	}
	return st.svc.Stream(context.Background(), st.member, p, pcm)
}

func withMore(p *protocol.DictationStreamParams)   { p.More = true }
func withFinal(p *protocol.DictationStreamParams)  { p.Final = true }
func withCancel(p *protocol.DictationStreamParams) { p.Cancel = true }

func wantError(t *testing.T, err error, code int, msg string) {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != code || !strings.Contains(perr.Message, msg) {
		t.Fatalf("error = %v; want code %d containing %q", err, code, msg)
	}
}

func want(t *testing.T, res protocol.DictationStreamResult, err error, committed, tentative string) {
	t.Helper()
	if err != nil || res.Committed != committed || res.Tentative != tentative {
		t.Fatalf("answer = %+v, %v; want %q, %q", res, err, committed, tentative)
	}
}

var second = make([]byte, SampleRate*2)

// seq 0 opens one live dictation with the hints; each call that is not
// more answers with the backend's text, more only adds, and final
// finishes and ends the session.
func TestStreamTextMoreAndFinal(t *testing.T) {
	b := &fakeBackend{}
	st := stream{newService(t, b), "m1", "dict-0001"}
	res, err := st.svc.Stream(t.Context(), "m1", protocol.DictationStreamParams{Session: "dict-0001", Hints: []string{"syncd"}}, nil)
	want(t, res, err, "text 1", "0 bytes")
	if len(b.opens) != 1 || b.opens[0].member != "m1" || len(b.opens[0].hints) != 1 || b.opens[0].hints[0] != "syncd" {
		t.Fatalf("opens = %+v; want one for m1 with the hints", b.opens)
	}
	for seq := 1; seq <= 3; seq++ {
		res, err = st.call(seq, second)
		want(t, res, err, fmt.Sprintf("text %d", seq+1), fmt.Sprintf("%d bytes", seq*len(second)))
	}
	res, err = st.call(4, second, withMore)
	want(t, res, err, "text 4", "96000 bytes")
	if l := b.live(0); l.bytes != 4*len(second) || l.texts != 4 {
		t.Fatalf("after more: %d bytes, %d texts; want the audio added and no text asked", l.bytes, l.texts)
	}
	res, err = st.call(5, second, withFinal)
	want(t, res, err, "all 160000 bytes", "")
	if l := b.live(0); !l.finished || !l.dropped {
		t.Fatalf("after final: finished %v, dropped %v; want both", l.finished, l.dropped)
	}
	_, err = st.call(6, second)
	wantError(t, err, protocol.CodeNotFound, "dictation session dict-0001 has ended, or the server restarted")
	if len(b.opens) != 1 {
		t.Fatalf("%d opens; want 1", len(b.opens))
	}
}

// A resent seq gets the first copy's answer, waiting for it while it runs,
// and its audio is added once.
func TestStreamResendIsAppliedOnce(t *testing.T) {
	b := &fakeBackend{held: make(chan struct{}), started: make(chan struct{}, 2)}
	svc := newService(t, b)
	st := stream{svc, "m1", "dict-0001"}
	go func() { <-b.started; b.held <- struct{}{} }()
	if _, err := st.call(0, nil); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		res protocol.DictationStreamResult
		err error
	}
	answers := make(chan answer, 2)
	send := func() {
		res, err := st.call(1, second)
		answers <- answer{res, err}
	}
	go send()
	<-b.started
	go send()
	waitFor(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.sessions["m1"].calls == 2
	})
	b.held <- struct{}{}
	first, again := <-answers, <-answers
	want(t, first.res, first.err, "text 2", "32000 bytes")
	want(t, again.res, again.err, "text 2", "32000 bytes")
	res, err := st.call(1, second)
	want(t, res, err, "text 2", "32000 bytes")
	if l := b.live(0); l.bytes != len(second) || l.texts != 2 {
		t.Fatalf("%d bytes, %d texts; want one second added and one text for seq 1", l.bytes, l.texts)
	}
}

func TestStreamRefusals(t *testing.T) {
	b := &fakeBackend{}
	svc := newService(t, b)
	st := stream{svc, "m0", "dict-0001"}
	if _, err := st.call(0, nil); err != nil {
		t.Fatal(err)
	}
	_, err := st.call(3, second)
	wantError(t, err, protocol.CodeInvalidParams, "seq 3 is out of order: dictation session dict-0001 expects seq 1")
	_, err = st.call(-1, nil)
	wantError(t, err, protocol.CodeInvalidParams, "seq is -1")
	_, err = stream{svc, "m0", "other-01"}.call(1, second)
	wantError(t, err, protocol.CodeNotFound, "dictation session other-01 has ended, or the server restarted")
	_, err = st.call(1, make([]byte, MaxChunkBytes+2))
	wantError(t, err, protocol.CodeInvalidParams, "audio is 44002 bytes; one dictation.stream call carries at most 44000 bytes")
	_, err = st.call(1, make([]byte, 3))
	wantError(t, err, protocol.CodeInvalidParams, "audio is 3 bytes, not whole 16-bit samples")
	_, err = svc.Stream(t.Context(), "m0", protocol.DictationStreamParams{Session: "dict-0002", Hints: make([]string, 201)}, nil)
	wantError(t, err, protocol.CodeInvalidParams, "hints has 201 entries")

	chunk := make([]byte, MaxChunkBytes)
	seq := 1
	for ; (seq)*MaxChunkBytes <= MaxDataBytes; seq++ {
		if _, err = st.call(seq, chunk, withMore); err != nil {
			t.Fatal(err)
		}
	}
	_, err = st.call(seq, chunk, withMore)
	wantError(t, err, protocol.CodeInvalidParams, "audio would make the dictation 121.0 s long; dictation takes at most 120 s")
	res, err := st.call(seq, nil, withFinal)
	want(t, res, err, fmt.Sprintf("all %d bytes", (seq-1)*MaxChunkBytes), "")

	for i := range maxSessions {
		if _, err = (stream{svc, domain.MemberID(fmt.Sprint("m", i)), "dict-0001"}).call(0, nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err = stream{svc, "m16", "dict-0001"}.call(0, nil)
	wantError(t, err, protocol.CodeUnavailable, "dictation is busy: 16 people are dictating; try again")
	if _, err = (stream{svc, "m3", "dict-0002"}).call(0, nil); err != nil {
		t.Fatalf("a member dictating again with 16 sessions = %v; want the new session to replace theirs", err)
	}
}

// A new session replaces the member's old one; cancel, a backend error and
// Close each end a session and drop it in the backend.
func TestStreamEndings(t *testing.T) {
	b := &fakeBackend{}
	svc := New(b)
	old := stream{svc, "m1", "dict-0001"}
	if _, err := old.call(0, nil); err != nil {
		t.Fatal(err)
	}
	current := stream{svc, "m1", "dict-0002"}
	if _, err := current.call(0, nil); err != nil {
		t.Fatal(err)
	}
	if !b.live(0).dropped {
		t.Fatal("the replaced session was not dropped")
	}
	_, err := old.call(1, second)
	wantError(t, err, protocol.CodeNotFound, "dictation session dict-0001 has ended")

	res, err := current.call(1, second, withCancel)
	want(t, res, err, "", "")
	if l := b.live(1); !l.dropped || l.bytes != 0 {
		t.Fatalf("after cancel: dropped %v with %d bytes added; want dropped and no audio", l.dropped, l.bytes)
	}
	_, err = current.call(2, second)
	wantError(t, err, protocol.CodeNotFound, "has ended")

	failing := stream{svc, "m2", "dict-0003"}
	if _, err = failing.call(0, nil); err != nil {
		t.Fatal(err)
	}
	engineErr := &protocol.Error{Code: protocol.CodeUnavailable, Message: "the dictation engine exited with status 1: boom"}
	b.fail(engineErr)
	if _, err = failing.call(1, second); err != engineErr {
		t.Fatalf("backend failure = %v; want its error as it is", err)
	}
	b.fail(nil)
	if !b.live(2).dropped {
		t.Fatal("a session whose backend failed was not dropped")
	}
	_, err = failing.call(1, second)
	wantError(t, err, protocol.CodeNotFound, "has ended")

	for _, member := range []domain.MemberID{"m3", "m4"} {
		if _, err = (stream{svc, member, "dict-0004"}).call(0, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	if !b.live(3).dropped || !b.live(4).dropped || !b.closed {
		t.Fatal("Close left a session or the backend open")
	}
	_, err = stream{svc, "m5", "dict-0005"}.call(0, nil)
	wantError(t, err, protocol.CodeUnavailable, "dictation is shutting down")
}

// A session with no call for sessionIdle is dropped, but never while a
// call runs.
func TestStreamIdleSessionExpires(t *testing.T) {
	old := sessionIdle
	sessionIdle = 50 * time.Millisecond
	defer func() { sessionIdle = old }()
	b := &fakeBackend{held: make(chan struct{}), started: make(chan struct{}, 1)}
	svc := newService(t, b)
	st := stream{svc, "m1", "dict-0001"}
	answered := make(chan error, 1)
	go func() {
		_, err := st.call(0, nil)
		answered <- err
	}()
	<-b.started
	time.Sleep(3 * sessionIdle)
	if b.live(0).dropped {
		t.Fatal("a session expired while its call ran")
	}
	b.held <- struct{}{}
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return b.live(0).dropped })
	_, err := st.call(1, second)
	wantError(t, err, protocol.CodeNotFound, "has ended")
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}
