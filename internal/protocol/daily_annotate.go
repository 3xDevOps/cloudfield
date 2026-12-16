package protocol

// MethodRunCaptureFeedback sends a person's numbered pin notes on a
// capture retained in a session's evidence to that session, as one message
// from them. Its result is a RunRoomPostResult.
const MethodRunCaptureFeedback = "run.capture.feedback"

// Limits of a capture feedback message.
const (
	CaptureFeedbackMaxPins      = 20
	CaptureFeedbackMaxPinNote   = 500
	CaptureFeedbackMaxNoteBytes = 2000
)

// CapturePin is a note at a pixel of the capture, origin top left.
type CapturePin struct {
	X    int    `json:"x"`
	Y    int    `json:"y"`
	Note string `json:"note"`
}

// RunCaptureFeedbackParams names a capture by its run, evidence packet and
// artifact, and carries at least one pin or the note.
type RunCaptureFeedbackParams struct {
	RunID            string       `json:"run_id"`
	EvidencePacketID string       `json:"evidence_packet_id"`
	ArtifactID       string       `json:"artifact_id"`
	Pins             []CapturePin `json:"pins,omitempty"`
	Note             string       `json:"note,omitempty"`
	IdempotencyKey   string       `json:"idempotency_key"`
}
