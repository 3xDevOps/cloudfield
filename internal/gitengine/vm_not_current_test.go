package gitengine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// A snapshot the VM reports as failed marks the diff not current from the
// server's own clock, with only the guest's cleaned text taken from it, and
// the next recorded tree clears that.
func TestAFailedVMSnapshotMarksTheDiffNotCurrent(t *testing.T) {
	r := newBaseReceive(t)
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	r.e.cfg.Bus = bus
	if _, err = r.e.registerWatch("ws", baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	next := func() events.RunDiffPayload {
		t.Helper()
		select {
		case ev := <-sub.Events():
			return ev.Payload.(events.RunDiffPayload)
		case <-time.After(10 * time.Second):
			t.Fatal("no run.diff published")
		}
		return events.RunDiffPayload{}
	}
	w := r.watch(t)
	failed, err := json.Marshal(events.RunDiffPayload{
		Files:      []events.FileDiffStat{{Path: "made-up.txt"}},
		NotCurrent: &events.DiffNotCurrent{Since: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC), Error: "git add:\x1b[31m disk full\n\u202eevil"},
	})
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if err = w.record(failed); err != nil {
		t.Fatal(err)
	}
	got := next()
	switch state := got.NotCurrent; {
	case state == nil:
		t.Fatalf("a failed VM snapshot published %+v, want the diff not current", got)
	case state.Since.Before(before) || state.Since.After(time.Now()):
		t.Fatalf("not current since %v, want the server's time of the failure, after %v", state.Since, before)
	case state.Reported != "git add:[31m disk full evil" || strings.Contains(state.Error, "disk full"):
		t.Fatalf("not current with error %q and reported %q, want the server's error and the guest's text cleaned", state.Error, state.Reported)
	case len(got.Files) != 0 || got.Tree != "":
		t.Fatalf("a failed VM snapshot published files %+v and tree %q", got.Files, got.Tree)
	}
	store := r.store(t)
	if _, err = os.Stat(filepath.Join(store, notCurrentFile)); err != nil {
		t.Fatalf("the not-current state was not kept for a restart: %v", err)
	}

	tree, data := r.reportedSnapshot(t)
	if err = w.record(data); err != nil {
		t.Fatal(err)
	}
	if got = next(); got.NotCurrent != nil || got.Tree != tree {
		t.Fatalf("the next recorded tree published %+v, want tree %s and no not-current state", got, tree)
	}
	if _, err = os.Stat(filepath.Join(store, notCurrentFile)); !os.IsNotExist(err) {
		t.Fatalf("the not-current state stayed after a recorded tree: %v", err)
	}
}

func TestSessionTextIsPlainText(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "git add: exit status 128", "git add: exit status 128"},
		{"control", "a\x1b[31mred\x07\x00", "a[31mred"},
		{"newlines", "one\r\ntwo\n\n\tthree  ", "one two three"},
		{"direction", "\u202eevil\u2066x\u2069\u200f", "evilx"},
		{"invisible", "zero\u200bwidth\ufeff\u00ad\u2060\U000E0041\u3164\ufe0f", "zerowidth"},
		{"invalid UTF-8", "bad\xff\xfeutf8", "badutf8"},
		{"markup stays text", "<a href=\"x\">link</a>", "<a href=\"x\">link</a>"},
	} {
		if got := sessionText(tc.in); got != tc.want {
			t.Errorf("%s: sessionText(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
	long := sessionText(strings.Repeat("é", 1000))
	if len(long) > maxSessionTextBytes || !utf8.ValidString(long) || long != strings.Repeat("é", maxSessionTextBytes/2) {
		t.Errorf("a long text kept %d bytes, valid %v; want at most %d whole characters", len(long), utf8.ValidString(long), maxSessionTextBytes)
	}
}
