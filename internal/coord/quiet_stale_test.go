package coord

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// staleMail holds back one read of run's unread mail, once armed, until
// resume closes: the read returns what the inbox held before.
type staleMail struct {
	*store.DB
	run          domain.RunID
	armed        atomic.Bool
	read, resume chan struct{}
}

func (m *staleMail) ListUnackedRunMessageIDs(ctx context.Context, to domain.RunID, limit int) ([]string, error) {
	ids, err := m.DB.ListUnackedRunMessageIDs(ctx, to, limit)
	if to == m.run && m.armed.CompareAndSwap(true, false) {
		close(m.read)
		<-m.resume
	}
	return ids, err
}

// A look at what holds the server, working from an inbox read before a
// message came, leaves that message's turn recorded: the session is not
// started for it a second time.
func TestSleepHoldsLeavesStartedTurnsRecorded(t *testing.T) {
	waker := newFakeWaker()
	mail := &staleMail{read: make(chan struct{}), resume: make(chan struct{})}
	h := newHarness(t, 2, func(c *Config) {
		c.Waker = waker
		c.WakeSweep = time.Hour
		c.WakeAdmission = allowHookWake
		mail.DB = c.Mail.(*store.DB)
		c.Mail = mail
	})
	a, b := h.run(0), h.run(1)
	h.peers.pair(a, b, "shared.go")
	if _, err := h.svc.Provision(t.Context(), b, nil); err != nil {
		t.Fatal(err)
	}
	h.start()
	waker.endTurn(b)

	mail.run = b
	mail.armed.Store(true)
	looked := make(chan []string, 1)
	go func() { looked <- h.svc.SleepHolds(context.WithoutCancel(t.Context())) }()
	select {
	case <-mail.read:
	case <-time.After(5 * time.Second):
		close(mail.resume)
		t.Fatal("the look never read the session's mail")
	}
	if _, err := h.svc.Send(t.Context(), a, sendParams(b, "after the read")); err != nil {
		close(mail.resume)
		t.Fatal(err)
	}
	waker.next(t)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		h.svc.mu.Lock()
		recorded := len(h.svc.enhancedWoken[b])
		h.svc.mu.Unlock()
		if recorded == 1 {
			break
		}
		if time.Now().After(deadline) {
			close(mail.resume)
			t.Fatal("the started turn was never recorded")
		}
	}
	close(mail.resume)
	<-looked

	// The turn ends without the agent reading its inbox.
	waker.endTurn(b)
	h.svc.wakeEnhanced(b)
	select {
	case prompt := <-waker.woken:
		t.Fatalf("the session was started again for the same message: %q", prompt)
	case <-time.After(200 * time.Millisecond):
	}
}
