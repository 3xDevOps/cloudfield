package workeradmission

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// reader stands in for the pinned current-state reader. Its envelopes are
// names of views it holds: nothing here signs or verifies one.
type reader struct {
	mu    sync.Mutex
	peer  string
	views map[string]*View
	// say answers one query; dials and closes count connections.
	say    func(q Query) (Answer, error)
	dials  int
	closes int
	// wait makes a query go unanswered until its context ends.
	wait bool
}

type exchange struct {
	r       *reader
	channel string
}

func (e exchange) Channel() string { return e.channel }
func (e exchange) Peer() string    { return e.r.peer }
func (e exchange) Close() error {
	e.r.mu.Lock()
	defer e.r.mu.Unlock()
	e.r.closes++
	return nil
}

func (e exchange) Current(ctx context.Context, q Query) (Answer, error) {
	e.r.mu.Lock()
	say, wait := e.r.say, e.r.wait
	e.r.mu.Unlock()
	if wait {
		<-ctx.Done()
		return Answer{}, ctx.Err()
	}
	return say(q)
}

func (r *reader) dial(context.Context) (Exchange, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dials++
	return exchange{r: r, channel: "conn-" + string(rune('a'+r.dials))}, nil
}

func (r *reader) open(envelope string, _ time.Time) (*View, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.views[envelope]
	if !ok {
		return nil, errors.New("signature does not hold")
	}
	c := *v
	c.Head.Digest = [32]byte{}
	return &c, nil
}

// current answers q with the view held as envelope.
func (r *reader) current(envelope string) func(Query) (Answer, error) {
	return func(q Query) (Answer, error) {
		v := r.views[envelope]
		hd := v.Head
		hd.Digest = sha256.Sum256([]byte(envelope))
		return Answer{Query: q, Kind: Current, Head: hd, Envelope: envelope}, nil
	}
}

type refreshBench struct {
	*harness
	reader  *reader
	f       *Refresher
	reviews int
	failed  []error
	// confirm is what Confirm answers.
	confirm error
}

func newRefreshBench(t *testing.T) *refreshBench {
	t.Helper()
	b := &refreshBench{harness: newHarness(t), reader: &reader{peer: pinned, views: map[string]*View{
		"view-7-12": v712(), "view-8-13": v813(),
	}}}
	f, err := NewRefresher(RefresherConfig{
		Reader: b.r, Scope: scope, Dial: b.reader.dial, Open: b.reader.open,
		Confirm: func(context.Context, Answer) error { return b.confirm },
		Review:  func() { b.reviews++ },
		Failed:  func(err error) { b.failed = append(b.failed, err) },
		Now:     func() time.Time { return b.now },
		Every:   time.Hour, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	b.f = f
	return b
}

func (b *refreshBench) refresh(say func(Query) (Answer, error)) error {
	b.reader.say = say
	return b.f.Refresh(context.Background())
}

func TestRefreshInstallsTheViewItReadAndReviews(t *testing.T) {
	b := newRefreshBench(t)
	b.wantAdmit("w1", ErrNoLiveRead)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.admit("w2"); err != nil {
		t.Fatal(err)
	}
	if b.reviews != 1 || b.reader.dials != 1 || b.reader.closes != 1 {
		t.Fatalf("%d reviews, %d connections, %d closed", b.reviews, b.reader.dials, b.reader.closes)
	}
	want := sha256.Sum256([]byte("view-7-12"))
	if got := b.store.st.Bound; got.Revision != 7 || got.Issuance != 12 || got.Digest != want {
		t.Fatalf("bound head %+v", got)
	}

	// The same bytes again are the same view; the next view replaces it.
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	if err := b.refresh(b.reader.current("view-8-13")); err != nil {
		t.Fatal(err)
	}
	b.wantAdmit("w2", ErrNotAssigned)
	if b.reviews != 3 {
		t.Fatalf("%d reviews after three answers", b.reviews)
	}
}

func TestRefreshBindsTheBytesThatArrived(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}

	// The answer binds one digest and carries other bytes.
	err := b.refresh(func(q Query) (Answer, error) {
		a, _ := b.reader.current("view-8-13")(q)
		a.Head.Digest = [32]byte{9}
		return a, nil
	})
	wantErr(t, err, ErrInvalidView)
	b.wantAdmit("w1", ErrSuperseded)

	// The payload names another head than the answer.
	err = b.refresh(func(q Query) (Answer, error) {
		a, _ := b.reader.current("view-8-13")(q)
		a.Head.Issuance = 14
		return a, nil
	})
	wantErr(t, err, ErrInvalidView)

	for i, tc := range []struct{ name, envelope string }{
		{"no bytes", ""},
		{"an oversize view", strings.Repeat("a", signed.MaxBytes+1)},
		{"an unverifiable one", "view-unknown"},
	} {
		hd := Head{Revision: 9, Issuance: 15 + uint64(i), Digest: sha256.Sum256([]byte(tc.envelope))}
		err = b.refresh(func(q Query) (Answer, error) {
			return Answer{Query: q, Kind: Current, Head: hd, Envelope: tc.envelope}, nil
		})
		if !errors.Is(err, ErrNoPayload) {
			t.Errorf("Refresh with %s = %v", tc.name, err)
		}
		b.wantAdmit("w1", ErrSuperseded)
		if b.store.st.Bound != hd {
			t.Errorf("Refresh with %s bound %+v", tc.name, b.store.st.Bound)
		}
	}
	if b.reviews != 6 {
		t.Fatalf("%d reviews after six answers the Reader took", b.reviews)
	}
}

func TestRefreshTakesOnlyTheAnswerToItsOwnRequest(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	stored := copyState(b.store.st)

	lost := errors.New("connection reset")
	err := b.refresh(func(Query) (Answer, error) { return Answer{}, lost })
	wantErr(t, err, lost)
	for name, change := range map[string]func(*Answer){
		"another nonce":   func(a *Answer) { a.Query.Nonce[0] ^= 1 },
		"another channel": func(a *Answer) { a.Query.Channel = "conn-a" },
		"another scope":   func(a *Answer) { a.Query.Scope.Team = "team-b" },
	} {
		err = b.refresh(func(q Query) (Answer, error) {
			a, _ := b.reader.current("view-8-13")(q)
			change(&a)
			return a, nil
		})
		if !errors.Is(err, ErrRequest) {
			t.Errorf("Refresh with %s echoed = %v", name, err)
		}
	}
	// None of these was an answer: the view read before still admits.
	if _, err = b.admit("w2"); err != nil {
		t.Fatal(err)
	}
	if b.reviews != 1 || b.reader.closes != b.reader.dials {
		t.Fatalf("%d reviews, %d of %d connections closed", b.reviews, b.reader.closes, b.reader.dials)
	}

	// An answer from anyone but the pinned reader is none either.
	b.reader.peer = "relay-1"
	wantErr(t, b.refresh(b.reader.current("view-8-13")), ErrRequest)
	if _, err = b.admit("w2"); err != nil {
		t.Fatal(err)
	}
	if got := b.store.st; got.Bound != stored.Bound || got.MinRevision != stored.MinRevision {
		t.Fatalf("stored state moved: %+v", got)
	}
}

func TestRefreshWithoutACurrentViewHoldsAdmission(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	err := b.refresh(func(q Query) (Answer, error) {
		return Answer{Query: q, Kind: Superseded, MinRevision: 8}, nil
	})
	if err == nil {
		t.Fatal("Refresh returned nil with no current view installed")
	}
	b.wantAdmit("w1", ErrSuperseded)

	err = b.refresh(func(q Query) (Answer, error) { return Answer{Query: q, Kind: RecoveryUnconfirmed}, nil })
	if err == nil {
		t.Fatal("Refresh returned nil on recovery-unconfirmed")
	}
	b.wantAdmit("w1", ErrRecoveryUnconfirmed)
	if !b.store.st.NeedLiveRead || b.reviews != 3 {
		t.Fatalf("stored hold %v, %d reviews", b.store.st.NeedLiveRead, b.reviews)
	}

	if err = b.refresh(b.reader.current("view-8-13")); err != nil {
		t.Fatal(err)
	}
	if _, err = b.admit("w1"); err != nil {
		t.Fatal(err)
	}
}

// A view dated after this controller's clock is not taken early, and is
// taken by the read made once the clock reached it.
func TestRefreshWaitsForAViewDatedAhead(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	ahead := v813()
	ahead.IssuedAt, ahead.ExpiresAt = t0.Add(2*time.Second), t0.Add(2*time.Second+MaxLife)
	b.reader.views["view-ahead"] = ahead
	wantErr(t, b.refresh(b.reader.current("view-ahead")), ErrExpired)
	b.wantAdmit("w1", ErrSuperseded)
	if !b.r.RefreshDue() {
		t.Fatal("no read is due after a view that could not be taken yet")
	}
	b.now = t0.Add(2 * time.Second)
	if err := b.refresh(b.reader.current("view-ahead")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.admit("w1"); err != nil {
		t.Fatal(err)
	}
}

// An answer past the Reader's deadline is none, a read that outlasts its
// own time ends, and the next read is on a new connection.
func TestRefreshDeadlinesAndReconnect(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	var channels []string
	err := b.refresh(func(q Query) (Answer, error) {
		channels = append(channels, q.Channel)
		b.now = b.now.Add(time.Minute + time.Second)
		return b.reader.current("view-8-13")(q)
	})
	wantErr(t, err, ErrRequest)
	if _, err = b.admit("w2"); err != nil {
		t.Fatalf("a late answer changed admission: %v", err)
	}

	b.f.cfg.Timeout = time.Millisecond
	b.reader.wait = true
	wantErr(t, b.f.Refresh(context.Background()), context.DeadlineExceeded)
	b.f.cfg.Timeout, b.reader.wait = time.Minute, false
	if _, err = b.admit("w2"); err != nil {
		t.Fatalf("a read that ran out of time changed admission: %v", err)
	}

	err = b.refresh(func(q Query) (Answer, error) {
		channels = append(channels, q.Channel)
		return b.reader.current("view-8-13")(q)
	})
	if err != nil {
		t.Fatal(err)
	}
	b.wantAdmit("w2", ErrNotAssigned)
	if len(channels) != 2 || channels[0] == channels[1] {
		t.Fatalf("channels of two reads: %q", channels)
	}
	if b.reader.closes != b.reader.dials {
		t.Fatalf("%d of %d connections closed", b.reader.closes, b.reader.dials)
	}
}

// A known invalidation outlives an older answer that arrives after it.
func TestAnOlderAnswerCannotLiftAKnownInvalidation(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	if err := b.refresh(func(q Query) (Answer, error) { return Answer{Query: q, Kind: Superseded, MinRevision: 8}, nil }); err == nil {
		t.Fatal("Refresh returned nil with no current view installed")
	}
	wantErr(t, b.refresh(b.reader.current("view-7-12")), ErrStale)
	b.wantAdmit("w1", ErrSuperseded)
	if !b.r.RefreshDue() {
		t.Fatal("no read is due while the view is superseded")
	}
	if err := b.refresh(b.reader.current("view-8-13")); err != nil {
		t.Fatal(err)
	}
	b.wantAdmit("w2", ErrNotAssigned)
}

// A change that is signalled while a read is outstanding is not answered by
// that read: Run reads again once it ended.
func TestAChangeDuringAReadKeepsAFreshReadOwed(t *testing.T) {
	h := newHarness(t)
	rd := &reader{peer: pinned, views: map[string]*View{"view-7-12": v712(), "view-8-13": v813()}}
	outstanding, release := make(chan struct{}), make(chan struct{})
	reads := 0
	rd.say = func(q Query) (Answer, error) {
		reads++
		if reads == 1 {
			close(outstanding)
			<-release
			return rd.current("view-7-12")(q)
		}
		return rd.current("view-8-13")(q)
	}
	reviewed := make(chan struct{}, 4)
	f, err := NewRefresher(RefresherConfig{
		Reader: h.r, Scope: scope, Dial: rd.dial, Open: rd.open,
		Confirm: func(context.Context, Answer) error { return nil },
		Review:  func() { reviewed <- struct{}{} },
		Failed:  func(failure error) { t.Errorf("a read failed: %v", failure) },
		Now:     func() time.Time { return t0 }, Every: time.Hour, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.Run(ctx)
		close(stopped)
	}()
	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(30 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	wait(outstanding, "the first read")
	f.Changed()
	close(release)
	wait(reviewed, "the review of the first answer")
	wait(reviewed, "the review of the read the change owed")
	h.wantAdmit("w2", ErrNotAssigned)
	if _, err = h.admit("w1"); err != nil {
		t.Fatal(err)
	}
	cancel()
	wait(stopped, "Run to end")
}

// A change signalled while a read is outstanding holds at once, and the
// read's answer, which may be from before the change, is not taken.
func TestAnInvalidationOvertakesAnOutstandingRead(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	if b.f.Held() {
		t.Fatal("held with no change signalled")
	}

	outstanding, release := make(chan struct{}), make(chan struct{})
	b.reader.say = func(q Query) (Answer, error) {
		close(outstanding)
		<-release
		return b.reader.current("view-8-13")(q)
	}
	done := make(chan error, 1)
	go func() { done <- b.f.Refresh(context.Background()) }()
	<-outstanding
	b.f.Invalidate()
	if !b.f.Held() {
		t.Fatal("not held while the read is still outstanding")
	}
	close(release)
	wantErr(t, <-done, ErrChangePending)
	if got := b.store.st.Bound; got.Revision != 7 || b.reviews != 1 {
		t.Fatalf("the overtaken answer was taken: bound %+v, %d reviews", got, b.reviews)
	}

	// A read that is lost lifts nothing; one begun since the change does.
	lost := errors.New("connection reset")
	wantErr(t, b.refresh(func(Query) (Answer, error) { return Answer{}, lost }), lost)
	if !b.f.Held() {
		t.Fatal("a lost read lifted the hold")
	}
	if err := b.refresh(b.reader.current("view-8-13")); err != nil {
		t.Fatal(err)
	}
	if b.f.Held() {
		t.Fatal("held after a read begun since the change installed")
	}
}

// A current answer that is not confirmed is not offered to the Reader and
// holds; an answer that only restricts is taken all the same.
func TestAnUnconfirmedAnswerIsNotOfferedAndHolds(t *testing.T) {
	b := newRefreshBench(t)
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	b.confirm = errors.New("the second sample differs")
	err := b.refresh(b.reader.current("view-8-13"))
	wantErr(t, err, ErrChangePending)
	wantErr(t, err, b.confirm)
	if got := b.store.st.Bound; got.Revision != 7 || b.reviews != 1 || !b.f.Held() {
		t.Fatalf("an unconfirmed answer: bound %+v, %d reviews, held %v", got, b.reviews, b.f.Held())
	}
	if _, err = b.admit("w2"); err != nil {
		t.Fatalf("the Reader was offered an unconfirmed answer: %v", err)
	}

	if err = b.refresh(func(q Query) (Answer, error) { return Answer{Query: q, Kind: Superseded, MinRevision: 8}, nil }); err == nil {
		t.Fatal("Refresh returned nil with no current view installed")
	}
	if b.store.st.MinRevision != 8 || !b.f.Held() {
		t.Fatalf("a restriction while unconfirmed: floor %d, held %v", b.store.st.MinRevision, b.f.Held())
	}

	b.confirm = nil
	if err = b.refresh(b.reader.current("view-8-13")); err != nil {
		t.Fatal(err)
	}
	if b.f.Held() {
		t.Fatal("held after a confirmed read installed")
	}
}

// A change signalled while the Reader saves a view leaves that view held:
// the read that brought it began before the change.
func TestAnInvalidationDuringTheSaveKeepsTheViewHeld(t *testing.T) {
	b := newRefreshBench(t)
	b.store.onSave = func() { b.f.Invalidate() }
	wantErr(t, b.refresh(b.reader.current("view-7-12")), ErrChangePending)
	b.store.onSave = nil
	if _, err := b.admit("w1"); err != nil {
		t.Fatalf("the Reader did not install the view: %v", err)
	}
	if !b.f.Held() || b.reviews != 1 {
		t.Fatalf("held %v, %d reviews", b.f.Held(), b.reviews)
	}
	if err := b.refresh(b.reader.current("view-7-12")); err != nil {
		t.Fatal(err)
	}
	if b.f.Held() {
		t.Fatal("held after a read begun since the change installed")
	}
}

// clock is a time that a test moves while Run reads it.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestRunReadsAtStartOnChangeAndWhenDue(t *testing.T) {
	at := &clock{now: t0}
	h := newHarness(t)
	cfg := h.config(scope)
	cfg.Now = at.Now
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rd := &reader{peer: pinned, views: map[string]*View{"view-7-12": v712()}}
	rd.say = rd.current("view-7-12")
	// Run reads again and again once the view is due, so neither send
	// waits for the test.
	done, failed := make(chan struct{}, 1), make(chan error, 1)
	f, err := NewRefresher(RefresherConfig{
		Reader: r, Scope: scope, Dial: rd.dial, Open: rd.open,
		Confirm: func(context.Context, Answer) error { return nil },
		Review: func() {
			select {
			case done <- struct{}{}:
			default:
			}
		},
		Failed: func(err error) {
			select {
			case failed <- err:
			default:
			}
		},
		Now: at.Now, Every: 5 * time.Millisecond, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		f.Run(ctx)
		close(stopped)
	}()
	read := func(why string) {
		t.Helper()
		select {
		case <-done:
		case failure := <-failed:
			t.Fatalf("a read failed while waiting for the read %s: %v", why, failure)
		case <-time.After(30 * time.Second):
			t.Fatalf("no read %s", why)
		}
	}
	read("at start")
	f.Changed()
	read("after a change")
	at.add(RenewAfter)
	read("once the view was due")

	cancel()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("Run went on after its context ended")
	}
	if _, err = NewRefresher(RefresherConfig{Reader: r, Dial: rd.dial}); err == nil {
		t.Fatal("NewRefresher took an incomplete config")
	}
}

// An answer that is not confirmed holds, and Run makes the read again at
// the next Every and no sooner: only a signalled change brings one before.
func TestRunWaitsAfterAnUnconfirmedAnswer(t *testing.T) {
	h := newHarness(t)
	rd := &reader{peer: pinned, views: map[string]*View{"view-7-12": v712()}}
	rd.say = rd.current("view-7-12")
	var mu sync.Mutex
	confirm := errors.New("the second sample differs")
	failed, reviewed := make(chan error, 64), make(chan struct{}, 4)
	f, err := NewRefresher(RefresherConfig{
		Reader: h.r, Scope: scope, Dial: rd.dial, Open: rd.open,
		Confirm: func(context.Context, Answer) error {
			mu.Lock()
			defer mu.Unlock()
			return confirm
		},
		Review: func() { reviewed <- struct{}{} },
		Failed: func(failure error) {
			select {
			case failed <- failure:
			default:
			}
		},
		Now: func() time.Time { return t0 }, Every: time.Hour, Timeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		f.Run(ctx)
		close(stopped)
	}()
	dials := func() int {
		rd.mu.Lock()
		defer rd.mu.Unlock()
		return rd.dials
	}

	select {
	case failure := <-failed:
		wantErr(t, failure, ErrChangePending)
	case <-time.After(30 * time.Second):
		t.Fatal("the unconfirmed read was not reported")
	}
	if !f.Held() {
		t.Fatal("not held after an unconfirmed answer")
	}
	select {
	case failure := <-failed:
		t.Fatalf("Run read again with no change signalled and long before Every: %v", failure)
	case <-time.After(300 * time.Millisecond):
	}
	if n := dials(); n != 1 || !f.Held() {
		t.Fatalf("%d connections were made, held %v", n, f.Held())
	}

	mu.Lock()
	confirm = nil
	mu.Unlock()
	f.Invalidate()
	select {
	case <-reviewed:
	case failure := <-failed:
		t.Fatalf("the read after a signalled change failed: %v", failure)
	case <-time.After(30 * time.Second):
		t.Fatal("no read after a signalled change")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("Run went on after its context ended")
	}
	if n := dials(); n != 2 || f.Held() {
		t.Fatalf("%d connections were made, held %v after a confirmed read installed", n, f.Held())
	}
	if _, err = h.admit("w1"); err != nil {
		t.Fatal(err)
	}
}
