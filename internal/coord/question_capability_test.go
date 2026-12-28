package coord

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// coord.status lists coord.ask.pictures only while the workspace has
// questions on and the server takes picture questions.
func TestStatusOffersPictureQuestionsOnlyWhenTaken(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name         string
		on, pictures bool
		want         bool
	}{
		{"off", false, true, false},
		{"no pictures", true, false, false},
		{"on", true, true, true},
	} {
		opts := []func(*Config){withQuestions(wakes)}
		if tc.pictures {
			opts = append(opts, withPictureQuestions)
		}
		h := newHarness(t, 1, opts...)
		h.questionsOn(tc.on)
		h.start()
		status, err := h.svc.Status(ctx, h.run(0))
		if err != nil || slices.Contains(status.Capabilities, protocol.CapabilityAskPictures) != tc.want {
			t.Fatalf("%s: status = %v, %v; want %s %v", tc.name, status.Capabilities, err, protocol.CapabilityAskPictures, tc.want)
		}
	}
}
