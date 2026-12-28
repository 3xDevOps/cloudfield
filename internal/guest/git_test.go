package guest

import (
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

type heldEvents struct {
	grpc.BidiStreamingClient[guestpb.WatchAck, guestpb.WatchEvent]
	ids []string
}

func (h heldEvents) Recv() (*guestpb.WatchEvent, error) {
	return &guestpb.WatchEvent{Seq: 1, Kind: &guestpb.WatchEvent_Held{Held: &guestpb.HeldQuery{Ids: h.ids, Start: true}}}, nil
}

func TestWatchRefusesAnEmptyHeldQuestion(t *testing.T) {
	if _, err := (&Watch{stream: heldEvents{}}).Next(); err == nil || !strings.Contains(err.Error(), "asked about 0 blobs") {
		t.Fatalf("a held question about no blobs = %v, want a refusal", err)
	}
	ev, err := (&Watch{stream: heldEvents{ids: []string{"a"}}}).Next()
	if err != nil || len(ev.Held) != 1 || !ev.HeldStart {
		t.Fatalf("a held question about one blob = %+v, %v", ev, err)
	}
}
