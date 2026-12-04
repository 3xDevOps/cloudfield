package edge

import (
	"net/http"
	"net/url"
	"slices"
	"sync"
	"testing"
)

// A first `cloudfield login` from a browser with no edge session takes the
// writer 11 times plus once per poll, and commits at synchronous FULL only
// SignIn, which can take a GitHub login from another account. A write
// added to a sign-in, or made full, queues every sign-in behind more
// fsyncs on the one writer connection (#1975).
func TestSignInWriterHolds(t *testing.T) {
	h := newHarness(t)
	h.setGitHubUser(1, "owner", "owner@example.test", true)
	var mu sync.Mutex
	var writes, full []string
	h.svc.store.TraceWrites(func(name string, isFull bool) {
		mu.Lock()
		defer mu.Unlock()
		writes = append(writes, name)
		if isFull {
			full = append(full, name)
		}
	})

	start := startDevice(t, h)
	const pendingPolls = 2
	for range pendingPolls {
		if _, status, msg := pollDevice(t, h, start.DeviceCode); status != http.StatusBadRequest {
			t.Fatalf("poll before approval = %d %s", status, msg)
		}
		h.clock.Advance(pollInterval)
	}
	b := h.browser(t)
	b.signIn(t)
	if resp, page := b.post(t, "/device", url.Values{"user_code": {start.UserCode}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("enter code: %s\n%s", resp.Status, page)
	}
	if resp, page := b.post(t, "/device/confirm", url.Values{"user_code": {start.UserCode}, "decision": {"approve"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %s\n%s", resp.Status, page)
	}
	if _, status, msg := pollDevice(t, h, start.DeviceCode); status != http.StatusOK {
		t.Fatalf("poll after approval = %d %s", status, msg)
	}

	mu.Lock()
	defer mu.Unlock()
	polls := pendingPolls + 1
	if limit := 11 + polls; len(writes) > limit {
		t.Errorf("a sign-in with %d polls took the writer %d times, want at most %d: %v", polls, len(writes), limit, writes)
	}
	if !slices.Equal(full, []string{"SignIn"}) {
		t.Errorf("a sign-in committed %v at synchronous FULL, want only [SignIn]; all writes: %v", full, writes)
	}
}
