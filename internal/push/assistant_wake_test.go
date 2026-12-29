package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestAssistantWakePushOpensItsURL(t *testing.T) {
	h := newHarness(t)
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

	frees := time.Date(2026, 12, 15, 9, 12, 0, 0, time.UTC)
	if err := h.svc.AssistantWake(h.ctx, h.ada.ID, WakeBudgetReached(100, frees)); err != nil {
		t.Fatalf("AssistantWake: %v", err)
	}
	m := <-got
	want := "Your Assistant prepared picks 100 times in 24 hours. Until 09:12 UTC your sessions' questions come to you without its pick."
	if m.Title != "Assistant: daily limit reached" || m.Body != want || m.URL != AssistantLink || m.Tag != "assistant:budget:wake:over" || !m.Notice {
		t.Fatalf("push = %+v; want the limit push opening %s, tagged by its topic, as a notice, while the dashboard is open", m, AssistantLink)
	}
	if w := WakeBudgetWarning(80, 100); w.Topic != TopicWakeBudgetWarn || w.Title != "Assistant: 80% of its daily limit" || w.Body != "Your Assistant prepared picks 80 of 100 times in 24 hours." {
		t.Fatalf("warning = %+v", w)
	}
}

func TestAssistantWakePushReachesTheSinkWithNoDevice(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	heard := noticeSink{heard: make(chan string, 1)}
	h.sink = heard
	h.start()
	if err := h.svc.AssistantWake(h.ctx, h.ada.ID, WakeBudgetReached(100, time.Date(2026, 12, 15, 9, 12, 0, 0, time.UTC))); err != nil {
		t.Fatalf("AssistantWake: %v", err)
	}
	select {
	case got := <-heard.heard:
		if want := string(h.ada.ID) + " hears "; got != want {
			t.Fatalf("sink heard %q, want %q", got, want)
		}
	default:
		t.Fatal("a member with a linked sink and no device did not hear the limit notice")
	}
}

func TestStartFailurePushCarriesNoErrorText(t *testing.T) {
	t.Parallel()
	if p := WakeStartFailed(); p.Title != "Assistant could not start" || p.Body != "Open Cloudfield to see why." || p.URL != AssistantLink {
		t.Fatalf("push = %+v; want the fixed sentence", p)
	}
	if p := WakeUsageLimit(time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC)); p.Body !=
		"Your Assistant's account hit its usage limit. It tries again at 10:15 UTC; your sessions' questions come to you meanwhile." {
		t.Fatalf("usage limit push = %+v", p)
	}
	if p := WakeSignedOut(); p.Title != "Assistant signed out" || p.Body != "It cannot prepare picks until you sign it in again." {
		t.Fatalf("signed out push = %+v", p)
	}
}

// A provider's refusal is logged by its kind only: the text it answered
// with can name the subscription.
func TestAssistantWakeLogsNoProviderText(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	h := newHarness(t)
	phone := newBrowser(t)
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "subscription /send/marker-path-7f3 is unknown", http.StatusBadRequest)
	}))
	t.Cleanup(service.Close)
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, service.URL+"/send/marker-path-7f3", phone.p256dh(), phone.authKey()); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if err := h.db.PutPushSubscription(h.ctx, &store.PushSubscription{Endpoint: "https://push.invalid/send/other", MemberID: h.ada.ID,
		P256DH: "not-a-key", Auth: "not-a-secret"}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.AssistantWake(h.ctx, h.ada.ID, WakeStartFailed()); err != nil {
		t.Fatalf("AssistantWake: %v", err)
	}
	if strings.Contains(logged.String(), "marker-path-7f3") {
		t.Fatalf("log = %q; want no provider text", logged.String())
	}
	if !strings.Contains(logged.String(), "push: notification not delivered") || !strings.Contains(logged.String(), " devices=1 ") ||
		!strings.Contains(logged.String(), " invalid_subscriptions=1") {
		t.Fatalf("log = %q; want the failed delivery logged with one refusal and one invalid subscription", logged.String())
	}
}

// A notice no device took only for now, with no sink, is ErrNotTaken and
// carries no provider text; sent again, it arrives once.
// unlinked is a sink installed for the server that has no way to reach
// any member.
type unlinked struct{}

func (unlinked) Need(context.Context, *domain.Run, Need) error         { return nil }
func (unlinked) Clear(context.Context, domain.RunID, string) error     { return nil }
func (unlinked) Notice(context.Context, domain.MemberID, Notice) error { return ErrNoRecipient }

// A notice nothing took, where nothing was sent, is ErrNotTaken: a sole
// device that answered 503 beside a sink with no link for the member, or a
// device that could not be connected to.
func TestAssistantWakeThatNothingTookIsSentAgain(t *testing.T) {
	t.Run("busy device, sink with no link", func(t *testing.T) {
		h := newHarness(t)
		h.svc.UseSink(unlinked{})
		phone := newBrowser(t)
		var tries, taken atomic.Int32
		service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tries.Add(1) == 1 {
				http.Error(w, "busy at /send/marker-path-4d2", http.StatusServiceUnavailable)
				return
			}
			taken.Add(1)
			w.WriteHeader(http.StatusCreated)
		}))
		t.Cleanup(service.Close)
		if err := h.svc.Subscribe(h.ctx, h.ada.ID, service.URL+"/send/marker-path-4d2", phone.p256dh(), phone.authKey()); err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		err := h.svc.AssistantWake(h.ctx, h.ada.ID, WakeSignedOut())
		if !errors.Is(err, ErrNotTaken) || strings.Contains(err.Error(), "marker-path-4d2") {
			t.Fatalf("AssistantWake on a busy device beside an unlinked sink = %v; want ErrNotTaken with no provider text", err)
		}
		if err = h.svc.AssistantWake(h.ctx, h.ada.ID, WakeSignedOut()); err != nil || taken.Load() != 1 {
			t.Fatalf("AssistantWake again = %v, taken %d times; want nil, once", err, taken.Load())
		}
	})
	t.Run("no connection", func(t *testing.T) {
		h := newHarness(t)
		phone := newBrowser(t)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		_ = l.Close()
		if err = h.svc.Subscribe(h.ctx, h.ada.ID, "https://"+addr+"/send/marker-path-7e3", phone.p256dh(), phone.authKey()); err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		if err = h.svc.AssistantWake(h.ctx, h.ada.ID, WakeSignedOut()); !errors.Is(err, ErrNotTaken) {
			t.Fatalf("AssistantWake on a device that could not be connected to = %v; want ErrNotTaken", err)
		}
	})
}

func TestAssistantWakeOnABusyDeviceIsSentAgain(t *testing.T) {
	h := newHarness(t)
	phone := newBrowser(t)
	var tries, taken atomic.Int32
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if tries.Add(1) == 1 {
			http.Error(w, "busy at /send/marker-path-9c1", http.StatusServiceUnavailable)
			return
		}
		taken.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(service.Close)
	if err := h.svc.Subscribe(h.ctx, h.ada.ID, service.URL+"/send/marker-path-9c1", phone.p256dh(), phone.authKey()); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	err := h.svc.AssistantWake(h.ctx, h.ada.ID, WakeSignedOut())
	if !errors.Is(err, ErrNotTaken) || strings.Contains(err.Error(), "marker-path-9c1") {
		t.Fatalf("AssistantWake on a busy device = %v; want ErrNotTaken with no provider text", err)
	}
	if err = h.svc.AssistantWake(h.ctx, h.ada.ID, WakeSignedOut()); err != nil {
		t.Fatalf("AssistantWake again: %v", err)
	}
	if n := taken.Load(); n != 1 {
		t.Fatalf("the device took the notice %d times; want once", n)
	}
}
