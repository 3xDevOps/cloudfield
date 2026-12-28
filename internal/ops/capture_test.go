package ops

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

var (
	testPicture = bytes.Repeat([]byte("\x89PNG picture bytes "), 8)
	testDigest  = "5d41402a bc4b2a76 b9719d91 1017c592 0a1b2c3d 4e5f6071 8293a4b5 c6d7e8f9"
	testCapture = protocol.DevArtifact{ID: "0123456789abcdef0123456789abcdef", RunID: "run-1", Source: "browser", ContentType: "image/png",
		Bytes: int64(len(testPicture)), Width: 4, Height: 3, URL: "https://app.example/settings", CapturedAt: "2026-12-15T10:00:00Z"}
)

// callViewCapture calls cloudfield_view_capture show of testCapture and returns its
// text and its pictures.
func callViewCapture(t *testing.T, f *fakeServer, args map[string]any) (string, []*mcp.ImageContent, *mcp.CallToolResult) {
	t.Helper()
	res, err := accessSession(t, f.call).CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_view_capture", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var pictures []*mcp.ImageContent
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			text += c.Text
		case *mcp.ImageContent:
			pictures = append(pictures, c)
		}
	}
	return text, pictures, res
}

func showArgs() map[string]any {
	return map[string]any{"action": "show", "run_id": "run-1", "artifact_id": testCapture.ID}
}

// TestPictureBytesAreOnlyInTheImageContent: for an agent that sees
// pictures, show returns the PNG as image content, and neither its text
// nor its structured result holds the bytes.
func TestPictureBytesAreOnlyInTheImageContent(t *testing.T) {
	t.Setenv(coordtransport.AssistantImagesEnv, "1")
	f := newFake(t)
	f.answers[protocol.MethodCaptureImage] = returns(protocol.CaptureImageResult{Artifact: testCapture, SHA256: testDigest, Data: testPicture})
	text, pictures, res := callViewCapture(t, f, showArgs())
	if res.IsError || len(pictures) != 1 || !bytes.Equal(pictures[0].Data, testPicture) || pictures[0].MIMEType != "image/png" {
		t.Fatalf("show = %q with %d pictures; want the PNG as image content", text, len(pictures))
	}
	structured, _ := json.Marshal(res.StructuredContent)
	encoded := base64.StdEncoding.EncodeToString(testPicture)
	for _, s := range []string{text, string(structured)} {
		if strings.Contains(s, encoded) || strings.Contains(s, `"data"`) || !strings.Contains(s, `"shown":true`) || !strings.Contains(s, testDigest) {
			t.Errorf("show's text or result = %s; want shown, the sha256 and no picture bytes", s)
		}
	}
}

// TestImageForAnAgentWithoutPicturesIsATextFallback: for an agent that
// does not see pictures, show returns text only: the metadata, the
// sha256, where the member opens it and that the agent cannot see it.
func TestImageForAnAgentWithoutPicturesIsATextFallback(t *testing.T) {
	t.Setenv(coordtransport.AssistantImagesEnv, "")
	for name, tc := range map[string]struct{ dashboard, open string }{
		"with a dashboard address":    {"https://cf.example", "https://cf.example/?run=run-1"},
		"without a dashboard address": {"", "open session run-1 in the dashboard"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{DashboardURL: tc.dashboard})
			f.answers[protocol.MethodCaptureImage] = returns(protocol.CaptureImageResult{Artifact: testCapture, SHA256: testDigest, Data: testPicture})
			text, pictures, res := callViewCapture(t, f, showArgs())
			if res.IsError || len(pictures) != 0 || strings.Contains(text, base64.StdEncoding.EncodeToString(testPicture)) {
				t.Fatalf("show = %q with %d pictures; want text only", text, len(pictures))
			}
			for _, want := range []string{`"shown":false`, testDigest, testCapture.ID, tc.open, "this agent cannot see pictures; ask the member to open it"} {
				if !strings.Contains(text, want) {
					t.Errorf("show = %s; want %q", text, want)
				}
			}
		})
	}
}

// TestExpiredCaptureReturnsMetadataAndNoImage: show of a capture whose
// evidence packet expired returns the capture's metadata from the packet
// record, when it expired, and no picture.
func TestExpiredCaptureReturnsMetadataAndNoImage(t *testing.T) {
	t.Setenv(coordtransport.AssistantImagesEnv, "1")
	expires := "2026-12-01T00:00:00Z"
	f := newFake(t)
	f.errs[protocol.MethodCaptureImage] = &protocol.Error{Code: protocol.CodeInvalidState, Message: "evidence packet expired"}
	f.answers[protocol.MethodRunEvidenceGet] = returns(protocol.RunEvidenceGetResult{Packet: protocol.EvidencePacket{ID: "packet-1", RunID: "run-1",
		Availability: "expired", ExpiresAt: &expires, Captures: []protocol.DevArtifact{testCapture}}})
	args := showArgs()
	args["evidence_packet_id"] = "packet-1"
	text, pictures, res := callViewCapture(t, f, args)
	if res.IsError || len(pictures) != 0 {
		t.Fatalf("show of an expired capture = %q with %d pictures; want its metadata and no picture", text, len(pictures))
	}
	for _, want := range []string{`"shown":false`, testCapture.ID, `"width":4`, expires, "evidence packet expired"} {
		if !strings.Contains(text, want) {
			t.Errorf("show = %s; want %q", text, want)
		}
	}
}

// TestCaptureOpDeclaresNoTakingOrNavigation: the op reaches no method that
// takes a capture, navigates or starts a browser.
func TestCaptureOpDeclaresNoTakingOrNavigation(t *testing.T) {
	for _, o := range captureOps {
		for _, m := range o.Methods {
			if strings.HasSuffix(m, ".screenshot") || strings.HasPrefix(m, "dev.browser.") || strings.HasPrefix(m, "dev.terminal.") || m == protocol.MethodDevArtifactRetain || m == protocol.MethodDevArtifactDelete {
				t.Errorf("%s calls %s", o.Name, m)
			}
		}
	}
}
