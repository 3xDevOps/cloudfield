package ops

import (
	"context"
	"errors"
	"os"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type viewCaptureInput struct {
	Action           string `json:"action"`
	RunID            string `json:"run_id"`
	ArtifactID       string `json:"artifact_id,omitempty" jsonschema:"for show: a capture id from list, or from cloudfield_session_evidence get"`
	EvidencePacketID string `json:"evidence_packet_id,omitempty" jsonschema:"for show of a retained capture: its packet id"`
	After            string `json:"after,omitempty" jsonschema:"for list: next"`
}

var captureOps = []Op{
	opOf("cloudfield_view_capture", "View a session capture", "", true,
		"call list for the session's captures, or cloudfield_session_evidence list for its retained ones",
		"Use this when the user asks what a session's terminal or browser showed: list gives the screenshots the session already took, "+
			"show gives one as a picture. It takes no new screenshot."+untrustedRule, viewCapture).
		enum("action", "list", "show").
		offer(TierRead).behindAccess().calling(protocol.MethodDevArtifactList, protocol.MethodCaptureImage, protocol.MethodServerInfo,
		protocol.MethodRunGet, protocol.MethodRunEvidenceGet),
}

// pictured is a result the op's text and structured content hold, and a
// PNG only its image content holds.
type pictured struct {
	result map[string]any
	png    []byte
}

const cannotSee = "this agent cannot see pictures; ask the member to open it"

func viewCapture(ctx context.Context, c calls, in viewCaptureInput) (string, any, error) {
	switch in.Action {
	case "list":
		var res protocol.DevArtifactListResult
		if err := c.read(ctx, protocol.MethodDevArtifactList, protocol.DevArtifactListParams{DevRunParams: protocol.DevRunParams{RunID: in.RunID}, After: in.After}, &res); err != nil {
			return "", nil, err
		}
		captures := make([]map[string]any, 0, len(res.Artifacts))
		for _, a := range res.Artifacts {
			captures = append(captures, captureFacts(a))
		}
		out := map[string]any{"captures": captures, "truncated": res.Truncated}
		if res.Next != "" {
			out["next"] = res.Next
		}
		return "", out, nil
	case "show":
		if in.ArtifactID == "" {
			return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "show needs artifact_id"}
		}
		return showCapture(ctx, c, in)
	}
	return "", nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: "action must be list or show"}
}

func showCapture(ctx context.Context, c calls, in viewCaptureInput) (string, any, error) {
	var res protocol.CaptureImageResult
	err := c.read(ctx, protocol.MethodCaptureImage, protocol.CaptureImageParams{RunID: in.RunID, ArtifactID: in.ArtifactID, EvidencePacketID: in.EvidencePacketID}, &res)
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeInvalidState && in.EvidencePacketID != "" {
		return expiredCapture(ctx, c, in, perr.Message)
	}
	if err != nil {
		return "", nil, err
	}
	out := map[string]any{"capture": captureFacts(res.Artifact), "shown": false}
	if res.SHA256 != "" {
		out["sha256"] = res.SHA256
	}
	switch {
	case res.Refusal != "":
		out["why_not"] = res.Refusal + "; ask the member to open it"
	case os.Getenv(coordtransport.AssistantImagesEnv) != "1":
		out["why_not"] = cannotSee
	default:
		out["shown"] = true
		return "", pictured{result: out, png: res.Data}, nil
	}
	l, err := dashboardLinks(ctx, c.read)
	if err != nil {
		return "", nil, err
	}
	out["open"] = l.run(in.RunID)
	if out["open"] == "" {
		out["open"] = "open session " + in.RunID + " in the dashboard"
	}
	return "", out, nil
}

// expiredCapture is what the packet record keeps of a retained capture
// whose picture capture.image refused with why.
func expiredCapture(ctx context.Context, c calls, in viewCaptureInput, why string) (string, any, error) {
	var got protocol.RunResult
	if err := c.read(ctx, protocol.MethodRunGet, protocol.RunIDParams{RunID: in.RunID}, &got); err != nil {
		return "", nil, err
	}
	var res protocol.RunEvidenceGetResult
	if err := c.read(ctx, protocol.MethodRunEvidenceGet, protocol.RunEvidenceGetParams{WorkspaceID: got.Run.WorkspaceID, PacketID: in.EvidencePacketID}, &res); err != nil {
		return "", nil, err
	}
	out := map[string]any{"shown": false, "why_not": why, "expires_at": res.Packet.ExpiresAt, "availability": res.Packet.Availability}
	for _, a := range res.Packet.Captures {
		if a.ID == in.ArtifactID && res.Packet.RunID == in.RunID {
			out["capture"] = captureFacts(a)
		}
	}
	return "", out, nil
}

func captureFacts(a protocol.DevArtifact) map[string]any {
	facts := map[string]any{"id": a.ID, "source": a.Source, "captured_at": a.CapturedAt, "bytes": a.Bytes, "width": a.Width, "height": a.Height}
	if a.TerminalID != "" {
		facts["terminal_id"] = a.TerminalID
	}
	if a.URL != "" {
		facts["untrusted"] = map[string]any{"url": a.URL}
	}
	return facts
}
