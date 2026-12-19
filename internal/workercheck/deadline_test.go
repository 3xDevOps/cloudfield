package workercheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wantEnd(t *testing.T, what string, rec VMRecord, err error, want time.Time) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if rec.EndsAt != want.UTC() {
		t.Errorf("%s: generation %d ends at %#v, want %s", what, rec.Generation, rec.EndsAt, want.UTC().Format(time.RFC3339Nano))
	}
}

func fileOf(t *testing.T, store FileStore) string {
	t.Helper()
	b, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The end a grant's create asks for is stored as asked, to the nanosecond
// and in UTC, however much later the grant would allow.
func TestCreateStoresTheEndItAskedFor(t *testing.T) {
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	l := s.link(t, w)
	grant := s.grant(t, 1, "s1")
	r := ask("s1")
	r.EndsAt = t0.Add(20*time.Minute + 123456789).In(time.FixedZone("", 5*3600))
	if _, err := w.Create(l, grant, r, t0); err != nil {
		t.Fatal(err)
	}
	rec, err := w.VM(l, "s1")
	wantEnd(t, "a create that ends before its grant does", rec, err, r.EndsAt)
	stored := fileOf(t, store)
	if !strings.Contains(stored, `"ends_at":"2026-12-18T12:20:00.123456789Z"`) {
		t.Errorf("stored as %s", stored)
	}

	// The same create again, later, is the first one: its end stays.
	if made, err := w.Create(l, grant, r, t0.Add(30*time.Second)); err != nil || !made.Repeat {
		t.Fatalf("the create again: %+v, %v", made, err)
	}
	later := r
	later.EndsAt = t0.Add(time.Hour)
	if _, err := w.Create(l, grant, later, t0); err == nil {
		t.Fatal("the grant was used for another end")
	}
	rec, err = w.VM(l, "s1")
	wantEnd(t, "after the create came again", rec, err, r.EndsAt)
	if got := fileOf(t, store); got != stored {
		t.Errorf("a repeat changed the stored state from\n%s\nto\n%s", stored, got)
	}

	w = reopen(t, store, s)
	l = s.link(t, w)
	rec, err = w.VM(l, "s1")
	wantEnd(t, "after a restart", rec, err, r.EndsAt)
	if made, err := w.Create(l, grant, r, t0.Add(30*time.Second)); err != nil || !made.Repeat {
		t.Fatalf("the create again after a restart: %+v, %v", made, err)
	}
	rec, err = w.VM(l, "s1")
	wantEnd(t, "the create again after a restart", rec, err, r.EndsAt)
}

// A record stored before ends were kept has none, and its create coming
// again gives it none.
func TestRecordStoredWithoutAnEndKeepsNone(t *testing.T) {
	store := FileStore{Path: filepath.Join(t.TempDir(), "worker.json")}
	s := keys(t)
	w := reopen(t, store, s)
	s.serve(t, w)
	l := s.link(t, w)
	grant := s.grant(t, 1, "s1")
	if _, err := w.Create(l, grant, ask("s1"), t0); err != nil {
		t.Fatal(err)
	}
	before := strings.Replace(fileOf(t, store), `,"ends_at":"2026-12-18T13:00:00Z"`, "", 1)
	if strings.Contains(before, "ends_at") {
		t.Fatalf("the end is stored in another form: %s", before)
	}
	if err := os.WriteFile(store.Path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	w = reopen(t, store, s)
	l = s.link(t, w)
	rec, err := w.VM(l, "s1")
	wantEnd(t, "a record stored with no end", rec, err, time.Time{})
	if made, err := w.Create(l, grant, ask("s1"), t0); err != nil || !made.Repeat {
		t.Fatalf("its create again: %+v, %v", made, err)
	}
	rec, err = w.VM(l, "s1")
	wantEnd(t, "after its create came again", rec, err, time.Time{})
	if _, err := w.Create(l, s.grant(t, 2, "s2"), ask("s2"), t0); err != nil {
		t.Fatal(err)
	}
	if got := fileOf(t, store); strings.Count(got, "ends_at") != 1 {
		t.Errorf("after another session's create the state holds %s", got)
	}
	rec, err = w.VM(l, "s1")
	wantEnd(t, "after another session's create", rec, err, time.Time{})
}

// Each generation made under an order or a lease keeps the end its own
// create asked for, also once it is replaced.
func TestEachGenerationKeepsItsOwnEnd(t *testing.T) {
	one := vectors(t)["lease_one_cap"]
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	allowed := vectorAsk("s1", "standard")
	ends := func(d time.Duration) Request {
		r := allowed
		r.EndsAt = vectorNow.Add(d)
		return r
	}
	first, second, third := ends(5*time.Minute+500*time.Millisecond), ends(7*time.Minute+1), ends(3*time.Minute)

	made, _ := v.made(UnderOrder, 4, allowed, 1, 1)
	if _, err := w.CreateUnderOrder(l, made, first, vectorNow); err != nil {
		t.Fatal(err)
	}
	rec, err := w.VM(l, "s1")
	wantEnd(t, "under the order", rec, err, first.EndsAt)
	if again, err := w.CreateUnderOrder(l, made, first, vectorNow.Add(time.Second)); err != nil || !again.Repeat {
		t.Fatalf("the create under the order again: %+v, %v", again, err)
	}

	made, _ = v.made(UnderLease, 13, allowed, 2, 2)
	if _, err = w.CreateUnderLease(l, one.Envelope, made, second, vectorNow); err != nil {
		t.Fatal(err)
	}
	made, _ = v.made(UnderLease, 13, allowed, 3, 3)
	if _, err = w.CreateUnderLease(l, one.Envelope, made, third, vectorNow); err != nil {
		t.Fatal(err)
	}
	if again, err := w.CreateUnderLease(l, one.Envelope, made, third, vectorNow.Add(time.Second)); err != nil || !again.Repeat {
		t.Fatalf("the create under the lease again: %+v, %v", again, err)
	}

	for _, when := range []string{"", ", after a restart"} {
		rec, err = w.VM(l, "s1")
		wantEnd(t, "the generation that stands"+when, rec, err, third.EndsAt)
		w.mu.Lock()
		ended := w.state.Ended
		w.mu.Unlock()
		if len(ended) != 2 || ended[0].Generation != 1 || ended[1].Generation != 2 {
			t.Fatalf("ended generations%s: %+v", when, ended)
		}
		wantEnd(t, "the first generation"+when, ended[0], nil, first.EndsAt)
		wantEnd(t, "the second generation"+when, ended[1], nil, second.EndsAt)
		w = v.open()
		l = v.link(w)
	}
}
