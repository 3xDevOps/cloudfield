package edge

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// An enrollment whose write cannot get the database's writer within the
// store's wait is refused with edgeproto.RefusalBusy, not an internal
// error. DeleteAccount calls its clock while it holds the writer, which
// holds it here until the enrollment has been answered.
func TestEnrollmentBusyWriterIsRefusedBusy(t *testing.T) {
	h := newHarness(t)
	held, release := make(chan struct{}), make(chan struct{})
	deleted := make(chan struct{})
	go func() {
		defer close(deleted)
		_, _ = h.svc.store.DeleteAccount(context.Background(), "github", "nobody", func() time.Time {
			close(held)
			<-release
			return h.clock.Now()
		})
	}()
	t.Cleanup(func() { close(release); <-deleted })
	<-held

	_, _, err := h.svc.ServerConnected(context.Background(), testServerID(t), "alpha", edgeproto.PolicyAccount, testRelay, "v0.0.0-test", false)
	if !errors.Is(err, edgeproto.RefusalBusy) {
		t.Fatalf("ServerConnected while the writer is held = %v, want %q", err, edgeproto.RefusalBusy)
	}
	if got := edgeproto.RefusalBusy.Status(); got != http.StatusServiceUnavailable {
		t.Fatalf("RefusalBusy status = %d, want 503", got)
	}
}
