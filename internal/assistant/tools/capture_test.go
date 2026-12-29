package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// capturePNG is a 16 by 16 PNG in base64, a run the text rule blanks.
var capturePNG = func() string {
	img := image.NewGray(image.Rect(0, 0, 16, 16))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 37)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}()

// TestAPictureReadMarksTheConversation: capture.image through dispatch
// returns the picture byte for byte and marks the conversation as every
// new read does.
func TestAPictureReadMarksTheConversation(t *testing.T) {
	marked := false
	s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, Pictures: func() bool { return true },
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() { marked = true }, nil }}
	raw, _ := json.Marshal(protocol.CaptureImageParams{RunID: "run-1", ArtifactID: "a"})
	out, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodCaptureImage, Params: raw})
	if perr != nil || !marked || !strings.Contains(string(out), `"data":"`+capturePNG+`"`) {
		t.Fatalf("capture.image = %s, %v, marked %v; want the picture whole and the conversation marked", out, perr, marked)
	}
}

// TestNoPictureLeavesTheSocketForAnAgentWithoutPictures: for an agent
// that passes no picture to its model, capture.image through the socket
// returns the capture's details without its picture.
func TestNoPictureLeavesTheSocketForAnAgentWithoutPictures(t *testing.T) {
	for _, pictures := range []func() bool{nil, func() bool { return false }} {
		s := &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads, Pictures: pictures}
		raw, _ := json.Marshal(protocol.CaptureImageParams{RunID: "run-1", ArtifactID: "a"})
		out, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodCaptureImage, Params: raw})
		if perr != nil || strings.Contains(string(out), "data") || !strings.Contains(string(out), "artifact") {
			t.Fatalf("capture.image without pictures = %s, %v; want the details and no picture", out, perr)
		}
	}
}
