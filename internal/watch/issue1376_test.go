package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestAChecksWaitOnAConflictingHeadSaysNothingUntilItExpires(t *testing.T) {
	h, gh := newWaitPRHarness(t)
	gh.set(func(f *fakeGitHub) { f.conflict = true })
	owner := h.run(h.ada, "Ship")
	h.mustReport(owner, "pr:acme/app#7:checks@"+shaOne)
	h.eventually("the first read", func() bool { return h.only(owner.ID).SourceCheckedAt != "" })
	for hour := 1; hour <= 6; hour++ {
		before := h.only(owner.ID).SourceCheckedAt
		h.clock.advance(time.Hour)
		h.eventually("a read an hour later", func() bool { return h.only(owner.ID).SourceCheckedAt != before })
		w := h.only(owner.ID)
		t.Logf("after %dh: state=%s outcome=%q summary=%q detail=%q observed=%+v", hour, w.State, w.Outcome, w.Summary, w.Detail, w.Observed)
		if w.State != protocol.WaitPending || w.Summary != "no checks on head commit "+shaOne[:7]+" yet" {
			t.Fatalf("wait = %+v, want pending with the no-checks summary", w)
		}
	}
	if n := len(h.inbox.messages(owner.ID)); n != 0 {
		t.Fatalf("%d messages before the expiry, want none", n)
	}
	h.clock.advance(WaitExpiry)
	h.awaitWake(owner.ID)
	w := h.only(owner.ID)
	body := h.inbox.messages(owner.ID)[0].body
	t.Logf("at expiry: state=%s summary=%q\nmessage:\n%s", w.State, w.Summary, body)
	if w.State != protocol.WaitExpired {
		t.Fatalf("wait = %+v, want expired", w)
	}
	for _, word := range []string{"conflict", "merge", "dirty"} {
		if strings.Contains(strings.ToLower(w.Summary+body), word) && word != "merge" {
			t.Fatalf("the wait names %q: %q", word, body)
		}
	}
}

func TestAChecksWaitOnAConflictingHeadWithARequiredCheckMissing(t *testing.T) {
	h, gh := newWaitPRHarness(t)
	gh.set(func(f *fakeGitHub) {
		f.conflict = true
		f.required = []string{"CI gate"}
		f.checks[shaOne] = []fakeCheck{{ID: 1, Name: "Proof", Status: "completed", Conclusion: "skipped", Completed: "2026-10-27T00:00:00Z"}}
	})
	owner := h.run(h.ada, "Ship")
	h.mustReport(owner, "pr:acme/app#7:checks@"+shaOne)
	h.eventually("the first read", func() bool { return h.only(owner.ID).SourceCheckedAt != "" })
	before := h.only(owner.ID).SourceCheckedAt
	h.clock.advance(6 * time.Hour)
	h.eventually("a read later", func() bool { return h.only(owner.ID).SourceCheckedAt != before })
	w := h.only(owner.ID)
	t.Logf("after 6h: state=%s summary=%q", w.State, w.Summary)
	if w.State != protocol.WaitPending {
		t.Fatalf("wait = %+v, want pending", w)
	}
}
