package codexapp_test

import (
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/codexapp/codexmock"
)

// A steer the app-server took but did not answer in time may have reached
// the turn: Send must not submit the text again, and must say it does not
// know whether the text arrived.
func TestSendWhoseSteerAnswersLateSubmitsTheTextOnce(t *testing.T) {
	srv := codexmock.New()
	c, _ := dial(t, srv, "")
	srv.StartThread("main", false, "")
	waitThread(t, c)
	if err := c.Send(t.Context(), "first"); err != nil {
		t.Fatal(err)
	}
	srv.SilentSteers()
	err := c.Send(t.Context(), "steered")
	// An answered request orders the reads below after everything Send wrote.
	if _, _, readErr := c.LastMessage(t.Context(), c.Thread()); readErr != nil {
		t.Fatal(readErr)
	}
	steers := texts(t, srv.Requests("turn/steer"))
	starts := texts(t, srv.Requests("turn/start"))
	got := 0
	for _, text := range slices.Concat(steers, starts) {
		if text == "steered" {
			got++
		}
	}
	if got != 1 {
		t.Errorf("the app-server received %q %d times (turn/steer %q, turn/start %q), want once", "steered", got, steers, starts)
	}
	if err == nil {
		t.Errorf("Send whose steer was never answered = nil, want an error saying delivery is uncertain")
	}
}
