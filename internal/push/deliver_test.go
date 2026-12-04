package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
