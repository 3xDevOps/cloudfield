package sshd

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

const feedbackArtifact = "capture-feedback-artifact"

func withActions(c *Config) { c.AssistantActions = true }

// feedbackPacket retains one 64x48 capture of run in a new packet and
// returns the packet's id.
func feedbackPacket(t *testing.T, e *testEnv, id string, run domain.RunID, expires *time.Time) string {
	t.Helper()
	packet := handlerPacket(id, e.ws.ID, run, e.member.ID)
	packet.ExpiresAt = expires
	packet.Captures = []protocol.DevArtifact{{ID: feedbackArtifact, RunID: string(run), Source: "browser", ContentType: "image/png",
		Width: 64, Height: 48, URL: "http://localhost:3000/login", CapturedAt: "2026-12-16T09:30:00Z"}}
	if err := e.store.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	return packet.ID
}

func feedback(ctx context.Context, e *testEnv, member domain.MemberID, p protocol.RunCaptureFeedbackParams) *protocol.Error {
	if p.RunID == "" {
		p.RunID = string(e.run.ID)
	}
	if p.ArtifactID == "" {
		p.ArtifactID = feedbackArtifact
	}
	if p.IdempotencyKey == "" {
		p.IdempotencyKey = "feedback-1"
	}
	raw, _ := json.Marshal(p)
	_, perr := e.srv.Local(member).Call(ctx, protocol.MethodRunCaptureFeedback, raw)
	return perr
}

func roomBodies(t *testing.T, e *testEnv) []string {
	t.Helper()
	page, err := e.store.ListRoomMessages(t.Context(), e.ws.ID, e.run.ID, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, m := range page.Items {
		bodies = append(bodies, m.Body)
	}
	return bodies
}

// TestCaptureFeedbackSendsOneMessageAsThePersonOnce: the pins and the note
// reach the session as one message from the person, with the capture's
// reference and each pin's pixel, and the same key posts once and wakes
// the session once.
func TestCaptureFeedbackSendsOneMessageAsThePersonOnce(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	p := protocol.RunCaptureFeedbackParams{EvidencePacketID: packet, Note: "Both on the login page.",
		Pins: []protocol.CapturePin{{X: 0, Y: 0, Note: "The logo is cut off."}, {X: 63, Y: 47, Note: "This button overlaps the footer."}}}
	for i := range 2 {
		if perr := feedback(t.Context(), e, e.member.ID, p); perr != nil {
			t.Fatalf("feedback: %v", perr)
		}
		e.runs.mu.Lock()
		woken := len(e.runs.woken)
		e.runs.mu.Unlock()
		if woken != 1 {
			t.Fatalf("after post %d the session was woken %d times; want once, a repeat wakes nothing", i+1, woken)
		}
	}
	want := "Notes on capture " + feedbackArtifact + " (evidence packet " + packet + ", 64x48, captured 2026-12-16T09:30:00Z, http://localhost:3000/login):\n" +
		"1. At x=0, y=0: The logo is cut off.\n" +
		"2. At x=63, y=47: This button overlaps the footer.\n" +
		"Both on the login page."
	if got := roomBodies(t, e); len(got) != 1 || got[0] != want {
		t.Fatalf("session messages = %q; want one:\n%s", got, want)
	}
}

// TestCaptureFeedbackRefusesACaptureNotRetainedInTheRun: a capture of
// another session's packet, one not in the packet, or one whose packet
// expired is not retained in this session.
func TestCaptureFeedbackRefusesACaptureNotRetainedInTheRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	other := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := e.store.CreateRun(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	otherPacket := feedbackPacket(t, e, "packet-other", other.ID, nil)
	expired := feedbackPacket(t, e, "packet-expired", e.run.ID, &past)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	pin := []protocol.CapturePin{{X: 1, Y: 1, Note: "here"}}
	for name, p := range map[string]protocol.RunCaptureFeedbackParams{
		"another session's packet": {EvidencePacketID: otherPacket, Pins: pin},
		"not in the packet":        {EvidencePacketID: packet, ArtifactID: "capture-elsewhere", Pins: pin},
		"an expired packet":        {EvidencePacketID: expired, Pins: pin},
		"no packet":                {EvidencePacketID: "packet-missing", Pins: pin},
	} {
		perr := feedback(t.Context(), e, e.member.ID, p)
		id := p.ArtifactID
		if id == "" {
			id = feedbackArtifact
		}
		if want := protocol.MethodRunCaptureFeedback + ": capture " + id + " is not retained in this session"; perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != want {
			t.Fatalf("%s = %v; want not found %q", name, perr, want)
		}
	}
	if got := roomBodies(t, e); len(got) != 0 {
		t.Fatalf("refused feedback posted %q", got)
	}
}

// TestCaptureFeedbackRefusesAPinOutsideThePicture: a pin lies on a pixel
// of the capture, from 0 to its width and height less one.
func TestCaptureFeedbackRefusesAPinOutsideThePicture(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	for _, pin := range []protocol.CapturePin{{X: 64, Y: 0}, {X: 0, Y: 48}, {X: -1, Y: 3}} {
		pin.Note = "here"
		perr := feedback(t.Context(), e, e.member.ID, protocol.RunCaptureFeedbackParams{EvidencePacketID: packet,
			Pins: []protocol.CapturePin{{X: 1, Y: 1, Note: "fine"}, pin}})
		want := protocol.MethodRunCaptureFeedback + ": pin 2 is at " + strconv.Itoa(pin.X) + "," + strconv.Itoa(pin.Y) + ", outside the 64x48 capture"
		if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
			t.Fatalf("pin %+v = %v; want %q", pin, perr, want)
		}
	}
	if got := roomBodies(t, e); len(got) != 0 {
		t.Fatalf("refused feedback posted %q", got)
	}
}

// TestCaptureFeedbackLimits: at most 20 pins, each note 1 to 500 bytes, the
// overall note at most 2,000 bytes, and at least one pin or the note.
func TestCaptureFeedbackLimits(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	pins := make([]protocol.CapturePin, protocol.CaptureFeedbackMaxPins+1)
	for i := range pins {
		pins[i] = protocol.CapturePin{X: i, Y: i, Note: "here"}
	}
	method := protocol.MethodRunCaptureFeedback
	for want, p := range map[string]protocol.RunCaptureFeedbackParams{
		method + ": at most 20 pins":                      {Pins: pins},
		method + ": note 1 is 501 bytes; at most 500":     {Pins: []protocol.CapturePin{{X: 1, Y: 1, Note: strings.Repeat("a", 501)}}},
		method + ": note 2 is empty":                      {Pins: []protocol.CapturePin{{X: 1, Y: 1, Note: "a"}, {X: 2, Y: 2}}},
		method + ": the note is 2001 bytes; at most 2000": {Note: strings.Repeat("a", 2001)},
		method + ": add a pin or a note":                  {},
	} {
		p.EvidencePacketID = packet
		if perr := feedback(t.Context(), e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want {
			t.Fatalf("feedback = %v; want %q", perr, want)
		}
	}
	full := protocol.RunCaptureFeedbackParams{EvidencePacketID: packet, Pins: pins[:protocol.CaptureFeedbackMaxPins], Note: strings.Repeat("a", 2000)}
	for i := range full.Pins {
		full.Pins[i].Note = strings.Repeat("b", 500)
	}
	if perr := feedback(t.Context(), e, e.member.ID, full); perr != nil {
		t.Fatalf("feedback at every limit: %v", perr)
	}
}

// TestCaptureFeedbackIsPersonOnly: neither the Assistant nor a connector
// sends notes on a capture; a member who may not message the session
// cannot either.
func TestCaptureFeedbackIsPersonOnly(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	p := protocol.RunCaptureFeedbackParams{EvidencePacketID: packet, Note: "look"}
	raw, _ := json.Marshal(protocol.RunCaptureFeedbackParams{RunID: string(e.run.ID), EvidencePacketID: packet, ArtifactID: feedbackArtifact, Note: "look", IdempotencyKey: "k"})
	if _, perr := e.srv.AssistantLocal(e.member.ID).Call(t.Context(), protocol.MethodRunCaptureFeedback, raw); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("feedback by the Assistant = %v; want denied", perr)
	}
	connector := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, connector: "conn-1", connectorClient: "ChatGPT"})
	if perr := feedback(connector, e, e.member.ID, p); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("feedback by a connector = %v; want denied", perr)
	}
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	if perr := feedback(t.Context(), e, viewer.ID, p); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("feedback by a viewer = %v; want denied", perr)
	}
	if got := roomBodies(t, e); len(got) != 0 {
		t.Fatalf("refused feedback posted %q", got)
	}
}

// TestCaptureFeedbackRefusesAnEndedSession: an ended session takes no
// notes, as it takes no message.
func TestCaptureFeedbackRefusesAnEndedSession(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, withActions)
	packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
	if _, err := e.store.UpdateRunStatus(t.Context(), e.run.ID, domain.RunMerged, "closed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	perr := feedback(t.Context(), e, e.member.ID, protocol.RunCaptureFeedbackParams{EvidencePacketID: packet, Note: "look"})
	if want := endedRefusal(protocol.MethodRunCaptureFeedback, e.run.ID); perr == nil || perr.Code != want.Code || perr.Message != want.Message {
		t.Fatalf("feedback to an ended session = %v; want %v", perr, want)
	}
	if got := roomBodies(t, e); len(got) != 0 {
		t.Fatalf("refused feedback posted %q", got)
	}
}

// TestCaptureFeedbackNeedsAssistantActions: notes on a capture are part of
// the server option assistant-actions; while it is off the method is
// refused and server.info does not list the feature.
func TestCaptureFeedbackNeedsAssistantActions(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		e := newTestEnv(t, func(c *Config) { c.AssistantActions = on })
		packet := feedbackPacket(t, e, "packet-1", e.run.ID, nil)
		perr := feedback(t.Context(), e, e.member.ID, protocol.RunCaptureFeedbackParams{EvidencePacketID: packet, Note: "look"})
		want := protocol.MethodRunCaptureFeedback + ": notes on a capture need the server option assistant-actions, which is off"
		if on != (perr == nil) || (!on && (perr.Code != protocol.CodeDenied || perr.Message != want)) {
			t.Fatalf("feedback with assistant-actions %v = %v; want refused %q only while off", on, perr, want)
		}
		var info protocol.ServerInfoResult
		if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodServerInfo, struct{}{}, &info); err != nil || slices.Contains(info.Features, protocol.FeatureAssistantActions) != on {
			t.Fatalf("server.info features with assistant-actions %v = %v, %v", on, info.Features, err)
		}
	}
}
