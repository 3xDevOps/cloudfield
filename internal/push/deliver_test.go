package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/cost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestDeliverTagsTheNotificationWithItsTopic(t *testing.T) {
	h := newHarness(t)
	phone := newBrowser(t)
	tags := make(chan string, 1)
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, err := phone.open(body)
		if err != nil {
			t.Errorf("message does not decrypt with the subscription's keys: %v", err)
			return
		}
		var m message
		if err = json.Unmarshal(plain, &m); err != nil {
			t.Errorf("payload %q is not a message: %v", plain, err)
			return
		}
		tags <- m.Tag
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(service.Close)
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, service.URL+"/send/device", phone.p256dh(), phone.authKey()); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	const topic = "wat-3m8q2k7v4c|needs_you"
	results, err := h.svc.Deliver(h.ctx, h.ada.ID, Message{Title: "Fix it", Body: "which region?", Run: "run-7k2m9q4xbd", Topic: topic})
	if err != nil || len(results) != 1 || results[0].Status != DeviceDelivered {
		t.Fatalf("Deliver = %+v, %v; want one delivered device", results, err)
	}
	if got := <-tags; got != topic {
		t.Fatalf("tag = %q, want %q, apart from the session's own notification", got, topic)
	}
}

// Inform reaches the member's device as a notice under its topic, then
// the sink, even while the member uses a dashboard.
func TestInformReachesTheDeviceThenTheSink(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	heard := noticeSink{heard: make(chan string, 1)}
	h.sink = heard
	h.start()
	phone := newBrowser(t)
	got := make(chan message, 1)
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		plain, err := phone.open(body)
		var m message
		if err == nil {
			err = json.Unmarshal(plain, &m)
		}
		if err != nil {
			t.Errorf("message %q: %v", plain, err)
		}
		got <- m
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(service.Close)
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, service.URL+"/send/device", phone.p256dh(), phone.authKey()); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	h.svc.Active(h.ada.ID)
	n := Notice{Title: "Your sign-ins were exported", Body: "At 2026-12-03 09:00 UTC"}
	if sinkErr, err := h.svc.Inform(h.ctx, h.ada.ID, "sign-ins", n); sinkErr != nil || err != nil {
		t.Fatalf("Inform: %v, %v", sinkErr, err)
	}
	if m := <-got; m.Title != "Your sign-ins were exported" || !m.Notice || m.Tag != "sign-ins" {
		t.Fatalf("device got %+v, want the notice under its topic", m)
	}
	if want := string(h.ada.ID) + " hears "; <-heard.heard != want {
		t.Fatal("the sink did not hear the notice")
	}

	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	h.sink = failingNoticeSink{}
	h.start()
	if sinkErr, err := h.svc.Inform(h.ctx, h.ada.ID, "sign-ins", n); err != nil || sinkErr == nil || sinkErr.Error() != "slack unreachable in this test" {
		t.Fatalf("Inform with a failing sink = %v, %v; want the sink's error apart", sinkErr, err)
	}
	if m := <-got; m.Title != n.Title {
		t.Fatalf("device got %+v, want the notice despite the sink", m)
	}
}

// failingNoticeSink fails every notice, as Slack does while unreachable.
type failingNoticeSink struct{ noticeSink }

func (failingNoticeSink) Notice(context.Context, domain.MemberID, Notice) error {
	return errors.New("slack unreachable in this test")
}

// A budget notice whose sink error is Final is done, as when Slack
// dropped a link that no longer works; any other sink error is tried
// again.
func TestBudgetNoticeGivesUpOnlyOnAFinalSinkError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	refusing := &refusingSink{}
	h.sink = refusing
	h.start()
	h.ada.Role = domain.RoleAdmin
	if err := h.db.UpdateMember(h.ctx, h.ada); err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if _, err := h.db.SetWorkspaceOwner(h.ctx, h.ws.ID, h.ada.ID, ""); err != nil {
		t.Fatalf("SetWorkspaceOwner: %v", err)
	}
	if _, err := h.costs.SetBudget(h.ctx, h.ws.ID, cost.Change{LimitUSD: 10, WarnUSD: 8}, h.ada.ID); err != nil {
		t.Fatalf("SetBudget: %v", err)
	}
	h.publish(h.run(h.bob, "Index the monorepo", domain.LaunchACP), events.RunCostPayload{CostUSD: 8.5, Metered: true})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, err := h.costs.Budget(h.ctx, h.ws.ID); err == nil && st.State == events.BudgetWarn {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the spend never reached the warning")
		}
	}
	k, devices := budgetKey{workspace: h.ws.ID, member: h.ada.ID}, false
	for _, c := range []struct {
		err  error
		done bool
	}{{Final{Err: errors.New("your Slack link no longer works")}, true}, {errors.New("slack is down"), false}} {
		refusing.set(c.err)
		if done, err := h.svc.sendBudget(h.ctx, k, events.BudgetWarn, &devices); done != c.done {
			t.Fatalf("a sink failing with %v: done = %v, %v; want %v", c.err, done, err, c.done)
		}
	}
}

// refusingSink fails every notice with its error.
type refusingSink struct {
	noticeSink
	mu  sync.Mutex
	err error
}

func (s *refusingSink) set(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *refusingSink) Notice(context.Context, domain.MemberID, Notice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}
