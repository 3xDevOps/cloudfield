package protocol

// MethodCaptureImage returns the picture of a capture that already exists:
// a live one with Steer on its session, a retained one with View. It takes
// no capture, opens no room image and never wakes a sandbox. It is named
// outside dev.*, whose replies a bridge cuts at 64 KiB.
const MethodCaptureImage = "capture.image"

// The largest picture capture.image returns; a larger capture returns its
// metadata and a refusal.
const (
	MaxCaptureImageBytes = 3584 << 10
	MaxCaptureImageEdge  = 8000
)

type CaptureImageParams struct {
	RunID            string `json:"run_id"`
	ArtifactID       string `json:"artifact_id"`
	EvidencePacketID string `json:"evidence_packet_id,omitempty"`
}

// CaptureImageResult holds Data, the PNG, and its SHA256 in hex, in
// groups of eight digits, or a Refusal saying why it does not.
type CaptureImageResult struct {
	Artifact DevArtifact `json:"artifact"`
	SHA256   string      `json:"sha256,omitempty"`
	Data     []byte      `json:"data,omitempty"`
	Refusal  string      `json:"refusal,omitempty"`
}
