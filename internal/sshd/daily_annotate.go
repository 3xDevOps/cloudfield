package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodRunCaptureFeedback, permissions.Steer, runTarget, (*Server).runCaptureFeedback)
}

// runCaptureFeedback posts a person's pin notes on a capture retained in
// the session's evidence to the session, as one message from them, through
// run.inject's path, while the server's assistant-actions option is on.
func (s *Server) runCaptureFeedback(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunCaptureFeedback
	if !s.assistantActions() {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": notes on a capture need the server option assistant-actions, which is off"}
	}
	if caller := notAPerson(ctx); caller != "" {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: only a person sends notes on a capture, never %s", method, caller)}
	}
	p, perr := decodeParams[protocol.RunCaptureFeedbackParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" || p.EvidencePacketID == "" || p.ArtifactID == "" || p.IdempotencyKey == "" {
		return nil, invalidParams("run_id, evidence_packet_id, artifact_id and idempotency_key are required")
	}
	if perr = feedbackLimits(p); perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	if run.Status.Terminal() {
		return nil, endedRefusal(method, run.ID)
	}
	capture, perr := s.retainedCapture(ctx, p)
	if perr != nil {
		return nil, perr
	}
	for i, pin := range p.Pins {
		if pin.X < 0 || pin.Y < 0 || pin.X >= capture.Width || pin.Y >= capture.Height {
			return nil, invalidParams(fmt.Sprintf("%s: pin %d is at %d,%d, outside the %dx%d capture", method, i+1, pin.X, pin.Y, capture.Width, capture.Height))
		}
	}
	inject, err := json.Marshal(protocol.RunInjectParams{RunID: p.RunID, Message: feedbackMessage(p, capture), IdempotencyKey: p.IdempotencyKey})
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
	}
	return s.runInject(ctx, member, inject)
}

func feedbackLimits(p protocol.RunCaptureFeedbackParams) *protocol.Error {
	const method = protocol.MethodRunCaptureFeedback
	switch {
	case len(p.Pins) == 0 && p.Note == "":
		return invalidParams(method + ": add a pin or a note")
	case len(p.Pins) > protocol.CaptureFeedbackMaxPins:
		return invalidParams(fmt.Sprintf("%s: at most %d pins", method, protocol.CaptureFeedbackMaxPins))
	case len(p.Note) > protocol.CaptureFeedbackMaxNoteBytes:
		return invalidParams(fmt.Sprintf("%s: the note is %d bytes; at most %d", method, len(p.Note), protocol.CaptureFeedbackMaxNoteBytes))
	}
	for i, pin := range p.Pins {
		switch {
		case pin.Note == "":
			return invalidParams(fmt.Sprintf("%s: note %d is empty", method, i+1))
		case len(pin.Note) > protocol.CaptureFeedbackMaxPinNote:
			return invalidParams(fmt.Sprintf("%s: note %d is %d bytes; at most %d", method, i+1, len(pin.Note), protocol.CaptureFeedbackMaxPinNote))
		}
	}
	return nil
}

// retainedCapture is p's capture, retained in p's packet of p's run and not
// expired. The guard has checked Steer on the run, which covers View.
func (s *Server) retainedCapture(ctx context.Context, p protocol.RunCaptureFeedbackParams) (protocol.DevArtifact, *protocol.Error) {
	notRetained := &protocol.Error{Code: protocol.CodeNotFound,
		Message: fmt.Sprintf("%s: capture %s is not retained in this session", protocol.MethodRunCaptureFeedback, p.ArtifactID)}
	packet, err := s.cfg.Store.GetEvidencePacket(ctx, p.EvidencePacketID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.DevArtifact{}, notRetained
	}
	if err != nil {
		return protocol.DevArtifact{}, rpcError(err)
	}
	if packet.RunID != domain.RunID(p.RunID) || packet.Expired(time.Now()) {
		return protocol.DevArtifact{}, notRetained
	}
	for _, capture := range packet.Captures {
		if capture.ID == p.ArtifactID {
			return capture, nil
		}
	}
	return protocol.DevArtifact{}, notRetained
}

func feedbackMessage(p protocol.RunCaptureFeedbackParams, c protocol.DevArtifact) string {
	about := []string{"evidence packet " + p.EvidencePacketID, fmt.Sprintf("%dx%d", c.Width, c.Height)}
	if c.CapturedAt != "" {
		about = append(about, "captured "+c.CapturedAt)
	}
	// The page address is the captured page's text, not the server's, so
	// it stays out of the message.
	if c.TerminalID != "" {
		about = append(about, "terminal "+c.TerminalID)
	}
	var b strings.Builder
	for i, pin := range p.Pins {
		fmt.Fprintf(&b, "%d. At x=%d, y=%d: %s\n", i+1, pin.X, pin.Y, pin.Note)
	}
	if p.Note != "" {
		b.WriteString(p.Note + "\n")
	}
	fmt.Fprintf(&b, "On capture %s (%s).", c.ID, strings.Join(about, ", "))
	return b.String()
}
