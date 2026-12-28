package workerinventory

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	inventoryv1 "github.com/cloudfield-ai/cloudfield/wire/inventory/v1"
)

const (
	requestPath = "/test/inventory/request"
	partPath    = "/test/inventory/part"
)

// turns orders what the test reads and writes of its service with what the
// handlers do: the service is not made for two goroutines. A handler holds
// it for a whole message, and the sender takes it before and after each.
type turns struct {
	Exchange
	mu *sync.Mutex
}

func (t turns) wait() {
	t.mu.Lock()
	t.mu.Unlock() //nolint:staticcheck // taken only to wait for the handler
}

func (t turns) Request(ctx context.Context, body inventoryv1.RequestBody) (inventoryv1.Reply, error) {
	t.wait()
	defer t.wait()
	return t.Exchange.Request(ctx, body)
}

func (t turns) Part(ctx context.Context, body inventoryv1.PartBody) (inventoryv1.Settlement, error) {
	t.wait()
	defer t.wait()
	return t.Exchange.Part(ctx, body)
}

// answered serves call as a fleet service does: a 200 with the answer, an
// empty object for an answer that says nothing, and a refusal for an error.
// While w.service loses answers, an error cuts the connection instead.
func answered[B any, R comparable](w *world, mu *sync.Mutex, call func(context.Context, B) (R, error)) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body B
		raw, err := io.ReadAll(r.Body)
		if err == nil {
			err = json.Unmarshal(raw, &body)
		}
		if err != nil {
			w.t.Errorf("%s: %v", r.URL.Path, err)
			return
		}
		var none R
		answer, err := call(r.Context(), body)
		switch {
		case err != nil && (w.service.lose != nil || w.service.down != nil):
			conn, _, hijackErr := rw.(http.Hijacker).Hijack()
			if hijackErr != nil {
				w.t.Error(hijackErr)
				return
			}
			_ = conn.Close()
		case err != nil:
			rw.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(rw).Encode(fleet.ErrorBody{Error: "refused", Reason: err.Error()})
		case answer == none:
			_, _ = io.WriteString(rw, "{}")
		default:
			_ = json.NewEncoder(rw).Encode(answer)
		}
	}
}

// served is w's service behind TLS: where it is and the key it is known
// by.
type served struct {
	fleetlink.Endpoint
	mu *sync.Mutex
}

func (w *world) serve() served {
	w.t.Helper()
	mu := &sync.Mutex{}
	mux := http.NewServeMux()
	mux.HandleFunc(requestPath, answered(w, mu, w.service.Request))
	mux.HandleFunc(partPath, answered(w, mu, w.service.Part))
	srv := httptest.NewTLSServer(mux)
	w.t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	return served{fleetlink.Endpoint{URL: srv.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])}, mu}
}

// over is a sender of worker that reaches w's service at s.
func (w *world) over(worker *workercheck.Worker, s served) *Sender {
	w.t.Helper()
	exchange, err := s.Inventory(requestPath, partPath)
	if err != nil {
		w.t.Fatal(err)
	}
	return New(worker, turns{exchange, s.mu}, func() time.Time { return w.clock })
}

func TestPublishOverAPinnedServiceSettlesAndStages(t *testing.T) {
	w := newWorld(t, &memory{})
	worker, _ := w.boot()
	sender := w.over(worker, w.serve())
	last := w.backlog(worker)
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if w.service.batches < 1 || w.service.snapshots != 1 || w.service.posted <= w.service.batches+w.service.snapshots {
		t.Fatalf("%d batches staged and %d snapshots settled in %d parts", w.service.batches, w.service.snapshots, w.service.posted)
	}
	w.service.through(last)
	w.forgot(worker, last)
}

func TestPublishOverAPinnedServiceReadsTheCursorAfterACutAnswer(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, _ := w.boot()
	sender := w.over(worker, w.serve())
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	w.service.lose = func(inventoryv1.Header) bool { return w.service.snapshots == 1 && w.service.count("cursor") == 0 }
	if err := sender.Publish(context.Background(), enrolled()); err != nil {
		t.Fatal(err)
	}
	if w.service.snapshots != 1 || fmt.Sprint(w.service.asked) != "[challenge snapshot cursor]" {
		t.Fatalf("%d snapshots settled after %v", w.service.snapshots, w.service.asked)
	}
	w.service.through(1)
	w.forgot(worker, 1)
}

func TestPublishOverAPinnedServiceKeepsEveryEventWhenRefused(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, _ := w.boot()
	sender := w.over(worker, w.serve())
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	w.service.refuse = func(inventoryv1.Request) error { return errors.New("not this worker") }
	err := sender.Publish(context.Background(), enrolled())
	var refusal *fleetlink.Refusal
	if !errors.As(err, &refusal) || refusal.Status != http.StatusConflict || refusal.Reason != "not this worker" {
		t.Fatalf("Publish to a service that refuses: %v", err)
	}
	if n := w.kept(worker, 0); n != 1 || w.service.posted != 0 {
		t.Fatalf("the journal keeps %d events after %d parts", n, w.service.posted)
	}
}

func TestPublishSendsNothingToAServiceWithAnotherKey(t *testing.T) {
	w := newWorld(t, onDisk(t))
	worker, _ := w.boot()
	e := w.serve()
	e.Pin = "sha256:" + base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size))
	sender := w.over(worker, e)
	w.create(worker, w.link(worker, teamA), "run-1", 1)
	if err := sender.Publish(context.Background(), enrolled()); err == nil {
		t.Fatal("Publish settled with a service that has another key")
	}
	if n := w.kept(worker, 0); n != 1 || len(w.service.asked) != 0 {
		t.Fatalf("the journal keeps %d events and the service was asked %v", n, w.service.asked)
	}
}
