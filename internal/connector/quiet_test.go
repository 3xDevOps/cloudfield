package connector

import (
	"testing"
	"time"
)

// An authorization a member approved holds the server until its client
// exchanges the code or the code expires.
func TestSleepHoldsAnAuthorizationWaitingForItsClient(t *testing.T) {
	now := time.Now()
	h := &handler{now: func() time.Time { return now }, codes: map[string]authCode{}}
	if holds := h.SleepHolds(t.Context()); len(holds) != 0 {
		t.Fatalf("with no authorization: %q", holds)
	}
	code, hash, err := newToken("p")
	if err != nil {
		t.Fatal(err)
	}
	h.codes[hash] = authCode{expires: now.Add(authCodeTTL)}
	if holds := h.SleepHolds(t.Context()); len(holds) != 1 || holds[0] != "a connector's authorization waits for its client" {
		t.Fatalf("with a code to exchange: %q", holds)
	}
	now = now.Add(authCodeTTL)
	if holds := h.SleepHolds(t.Context()); len(holds) != 0 {
		t.Fatalf("with an expired code: %q", holds)
	}
	now = now.Add(-authCodeTTL)
	if _, ok := h.takeCode(code); !ok {
		t.Fatal("the code was not taken")
	}
	if holds := h.SleepHolds(t.Context()); len(holds) != 0 {
		t.Fatalf("with the code exchanged: %q", holds)
	}
}
