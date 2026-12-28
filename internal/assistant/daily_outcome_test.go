package assistant

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// testDailyPartial is a daily write whose reply says it was made and then
// failed, as an import whose mirror could not fetch does.
const testDailyPartial = "test.daily.partial"

const partialFailure = "mirror: the source refused the fetch"

func partialWorld(t *testing.T) *cardWorld {
	t.Helper()
	head := &headFact{head: "abc123"}
	t.Cleanup(tools.DailyMethodForTest(testDailyPartial, secretscreen.Shape{Params: protocol.RunIDParams{}, Fields: []string{"created", "error"}}, head.read))
	w := newCardWorld(t)
	w.access, w.actions = true, true
	w.restart()
	return w
}

// TestADailyWriteThatFailedAfterItsWriteIsRecordedFailed: a daily write
// whose reply carries an error is recorded failed with that error, both
// when its call waited for the card and when the card ran after the call
// stopped waiting.
func TestADailyWriteThatFailedAfterItsWriteIsRecordedFailed(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		w := partialWorld(t)
		c, done := w.callDailyMethod(t.Context(), testDailyPartial)
		w.approve(c.ID)
		_ = wait(t, done)
		if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != partialFailure {
			t.Fatalf("card = %s %q, want failed: %q", got.State, got.Error, partialFailure)
		}
	})
	t.Run("parked", func(t *testing.T) {
		w := partialWorld(t)
		ctx, hangUp := context.WithCancel(t.Context())
		c, done := w.callDailyMethod(ctx, testDailyPartial)
		hangUp()
		_ = wait(t, done)
		w.detached(c.ID)
		w.approve(c.ID)
		if got := w.settled(c.ID); got.State != protocol.AssistantCardFailed || got.Error != partialFailure {
			t.Fatalf("parked card = %s %q, want failed: %q", got.State, got.Error, partialFailure)
		}
	})
}

// TestDailyFailureReadsEveryDailyWrite: the reply error of any daily write
// is its failure, and a method outside the daily writes keeps its own
// reading.
func TestDailyFailureReadsEveryDailyWrite(t *testing.T) {
	for _, c := range [][2]string{
		{protocol.MethodWorkspaceImport, `{"created":true,"error":"mirror: the source refused the fetch"}`},
		{protocol.MethodLinearDisconnect, `{"error":"Nothing was removed: your saved Linear key changed while it was being removed."}`},
		{protocol.MethodDailyEnvironment, `{"installed":false,"error":"the install command exited 1"}`},
		{protocol.MethodDailyCheckoutChange, `{"commit":{"committed":false,"error":"nothing to commit"}}`},
		{protocol.MethodDailyCheckoutChange, `{"push":{"pushed":false,"error":"the remote refused the push"}}`},
	} {
		method, reply := c[0], c[1]
		if got := failureIn(method, []byte(reply)); got == "" {
			t.Errorf("%s %s read as done", method, reply)
		}
	}
	if got := failureIn(protocol.MethodRunPRCreate, []byte(`{"created":true,"error":"GitHub answered 502"}`)); got != "" {
		t.Errorf("a pull request created after a retry read as failed: %q", got)
	}
}
