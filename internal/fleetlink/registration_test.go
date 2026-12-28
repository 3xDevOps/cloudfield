package fleetlink

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
)

func (f *fakeFleet) joinsSeen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.joins)
}

func writeHostFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "host", name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// refusedUnsent joins dir and wants the join refused with want in its
// error, before anything reached the service.
func refusedUnsent(t *testing.T, f *fakeFleet, dir, want string) {
	t.Helper()
	_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Join = %v, want a refusal with %q", err, want)
	}
	if n := f.joinsSeen(); n != 0 {
		t.Errorf("the service received %d joins, want none", n)
	}
	if _, err = ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
		t.Errorf("after the refusal ReadJoined = %v, want ErrNotJoined", err)
	}
}

func TestOneJoinOfADirectoryAtATime(t *testing.T) {
	f := newFakeFleet(t)
	dir := t.TempDir()
	writeHostFile(t, dir, "join.lock", "")
	lock, err := os.OpenFile(filepath.Join(dir, "host", "join.lock"), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close() //nolint:errcheck // held for the lock only
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	refusedUnsent(t, f, dir, "join.lock")
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if _, err = Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now()); err != nil {
		t.Fatalf("Join once the other join ended = %v", err)
	}
}

func TestAHostOfAServerJoinsNoFleet(t *testing.T) {
	f := newFakeFleet(t)
	dir := t.TempDir()
	writeHostFile(t, dir, "link.json", "{}")
	refusedUnsent(t, f, dir, "link.json")

	unreadable := t.TempDir()
	writeHostFile(t, unreadable, "link.json", "not a link")
	refusedUnsent(t, f, unreadable, "link.json")
}

func TestASecondJoinNamesTheFirst(t *testing.T) {
	f := newFakeFleet(t)
	dir := joinTest(t, f)
	_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "another"}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "already joined the fleet at "+f.srv.URL+" as worker "+testWorker) {
		t.Fatalf("a second join = %v, want it refused with the fleet and the worker", err)
	}
	if strings.Contains(err.Error(), "remove") {
		t.Errorf("a second join = %v, want no file named to remove", err)
	}
	if n := f.joinsSeen(); n != 1 {
		t.Errorf("the service received %d joins, want the first only", n)
	}
}

func TestAJoinBesideAnOrderedDrainIsRefused(t *testing.T) {
	f := newFakeFleet(t)
	dir := t.TempDir()
	ordered := Drain{Since: time.Now().UTC().Truncate(time.Second), OrderID: "order-before", Deadline: time.Now().Add(time.Hour).UTC().Truncate(time.Second)}
	if _, err := StartDrain(dir, ordered); err != nil {
		t.Fatal(err)
	}
	refusedUnsent(t, f, dir, "order-before")
	if mark, err := ReadDrain(dir); err != nil || mark == nil || mark.OrderID != ordered.OrderID || !mark.Since.Equal(ordered.Since) || !mark.Deadline.Equal(ordered.Deadline) {
		t.Fatalf("drain mark after the refusal = %+v, %v; want it as it was", mark, err)
	}

	unreadable := t.TempDir()
	writeHostFile(t, unreadable, "drain.json", "not a mark")
	refusedUnsent(t, f, unreadable, "drain.json")

	// A drain a person started on the machine stays, and does not stop a
	// join.
	local := t.TempDir()
	if _, err := StartDrain(local, Drain{Since: ordered.Since}); err != nil {
		t.Fatal(err)
	}
	if _, err := Join(context.Background(), local, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now()); err != nil {
		t.Fatalf("Join beside a drain started on the machine = %v", err)
	}
	if mark, err := ReadDrain(local); err != nil || mark == nil || mark.OrderID != "" {
		t.Fatalf("drain mark after the join = %+v, %v; want it as it was", mark, err)
	}
}

func TestAnotherDrainOrderIsNotAcknowledged(t *testing.T) {
	f := newFakeFleet(t)
	first := f.drainOrder(f.placement, "order-1", nil)
	second := f.drainOrder(f.placement, "order-2", nil)
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq == 1 {
			return http.StatusOK, fleet.ReportReply{Orders: []string{first}}
		}
		return http.StatusOK, fleet.ReportReply{Orders: []string{second}}
	}
	dir := joinTest(t, f)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 1)
	waitFor(t, "the second order in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Unapplied, "order-2")
	})
	waitFor(t, "five reports", func() bool { return len(f.seen()) >= 5 })
	for _, r := range f.seen() {
		if r.AckSeq > 1 {
			t.Fatalf("report %d acknowledges %d: a reply whose order was not applied", r.Seq, r.AckSeq)
		}
		if r.OrderID != "" && r.OrderID != "order-1" {
			t.Fatalf("report %d names order %q, want the first", r.Seq, r.OrderID)
		}
	}
	mark, err := ReadDrain(dir)
	if err != nil || mark == nil || mark.OrderID != "order-1" {
		t.Fatalf("drain mark = %+v, %v; want the first order's", mark, err)
	}
	s, err := ReadStatus(dir)
	if err != nil || !s.Accepted || s.Error != "" {
		t.Fatalf("status = %+v, %v; want the report taken", s, err)
	}
}

func TestADeniedReportWaitsBeforeTheNext(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(fleet.Report) (int, any) {
		return http.StatusForbidden, fleet.ErrorBody{Error: "denied", Reason: "this worker's certificate was denied"}
	}
	dir := joinTest(t, f)
	shortIntervals(t)
	deniedInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, dir, Options{Machine: testMachine(t, dir, time.Millisecond), VMs: func(context.Context) (int, error) { return 0, nil }, Capacity: func() (int, uint64, uint64) { return 1, 1, 1 }})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	waitFor(t, "the denial in the status file", func() bool {
		s, err := ReadStatus(dir)
		return err == nil && strings.Contains(s.Error, "HTTP 403")
	})
	// The machine passes its checks meanwhile: its state changes from
	// testing to ready, and that is not reported before the wait is over.
	time.Sleep(500 * time.Millisecond)
	var states []string
	for _, r := range f.seen() {
		states = append(states, r.State)
	}
	if len(states) != 1 || states[0] != fleet.StateTesting {
		t.Fatalf("the service received %d reports (%s) after it denied the first, want that one only", len(states), strings.Join(states, ", "))
	}
}

// statusFile is the status as `host serve` wrote it, member by member.
func statusFile(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(statusPath(dir))
	if err != nil {
		return nil
	}
	var m map[string]any
	if err = json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

func TestTheLastReportTakenIsKeptThroughAFailure(t *testing.T) {
	f := newFakeFleet(t)
	f.answer = func(r fleet.Report) (int, any) {
		if r.Seq > 2 {
			return http.StatusServiceUnavailable, fleet.ErrorBody{Error: "retry", Reason: "try again"}
		}
		return http.StatusOK, fleet.ReportReply{}
	}
	dir := joinTest(t, f)
	before := time.Now().Add(-time.Second)
	serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
	var status map[string]any
	waitFor(t, "a report the service did not take in the status file", func() bool {
		status = statusFile(t, dir)
		message, _ := status["error"].(string)
		return strings.Contains(message, "HTTP 503")
	})
	if status["accepted"] != false {
		t.Errorf("accepted = %v after a report the service did not take", status["accepted"])
	}
	stamp, _ := status["accepted_at"].(string)
	taken, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || taken.Before(before) {
		t.Fatalf("accepted_at = %q (%v), want when the service took the second report: %v", stamp, err, status)
	}
	updated, err := time.Parse(time.RFC3339Nano, status["updated_at"].(string))
	if err != nil || updated.Before(taken) {
		t.Errorf("updated_at = %v (%v), want the failed report's time, at or after accepted_at %v", updated, err, taken)
	}
}

func TestAnAnswerThatCannotBeDecoded(t *testing.T) {
	t.Run("join", func(t *testing.T) {
		f := newFakeFleet(t)
		f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"worker_id":"` + testWorker + `","settings":{"max_rtt_us":"3000"}}`))
		})
		dir := t.TempDir()
		_, err := Join(context.Background(), dir, f.endpoint(), Credential{Token: "token-for-tests"}, time.Now())
		if err == nil || !strings.Contains(err.Error(), "is spent") || !strings.Contains(err.Error(), "max_rtt_us") {
			t.Fatalf("Join = %v, want a refusal that says the proof is spent and names the member that did not decode", err)
		}
		if _, err = ReadJoined(dir); !errors.Is(err, ErrNotJoined) {
			t.Errorf("an answer that did not decode left the machine joined: %v", err)
		}
	})
	t.Run("report", func(t *testing.T) {
		f := newFakeFleet(t)
		f.answer = func(fleet.Report) (int, any) {
			return http.StatusOK, map[string]any{"orders": map[string]any{}}
		}
		dir := joinTest(t, f)
		serveTest(t, dir, testMachine(t, dir, time.Millisecond), 0)
		waitFor(t, "three reports", func() bool { return len(f.seen()) >= 3 })
		var s Status
		waitFor(t, "the status file", func() bool {
			var err error
			s, err = ReadStatus(dir)
			return err == nil
		})
		if !s.Accepted || s.Error != "" || !strings.Contains(s.Unapplied, "orders") {
			t.Fatalf("status = %+v; want the report taken, no error from the service and why the reply did not decode", s)
		}
		for _, r := range f.seen() {
			if r.AckSeq != 0 {
				t.Fatalf("report %d acknowledges %d: a reply this machine could not decode", r.Seq, r.AckSeq)
			}
		}
	})
}
