package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// principalRecorder is a development service that records the principal
// each call arrives as, and refuses the Assistant's browser reads as the
// scheduler does while a desktop preview is shared.
type principalRecorder struct {
	*developmentTestService
	kinds map[string]control.PrincipalKind
}

func (r *principalRecorder) Call(ctx context.Context, _ domain.Run, p control.Principal, method string, _ json.RawMessage, authorize func(context.Context) error) (any, error) {
	if err := authorize(ctx); err != nil {
		return nil, err
	}
	r.kinds[method] = p.Kind
	if p.Kind == control.PrincipalAssistant && (strings.HasPrefix(method, "dev.browser.") || method == protocol.MethodDevControlStatus) {
		return nil, scheduler.ErrDesktopPreview
	}
	return protocol.DevTerminalListResult{Terminals: []protocol.DevTerminal{}}, nil
}

func (r *principalRecorder) OpenArtifact(ctx context.Context, _ domain.Run, p control.Principal, _ string, authorize func(context.Context) error) (protocol.DevArtifact, io.ReadCloser, error) {
	if err := authorize(ctx); err != nil {
		return protocol.DevArtifact{}, nil, err
	}
	r.kinds[protocol.MethodCaptureImage] = p.Kind
	return protocol.DevArtifact{}, nil, io.ErrUnexpectedEOF
}

// TestAssistantDevelopmentReadsGoOutAsTheAssistant: every development read
// the Assistant's tools make reaches the development service as the
// Assistant, which gets the desktop preview refusal in its fixed words; the
// person's same reads go out as the member.
func TestAssistantDevelopmentReadsGoOutAsTheAssistant(t *testing.T) {
	e := newTestEnv(t, nil)
	installDevelopmentTestService(e)
	methods := []string{protocol.MethodDevTerminalList, protocol.MethodDevTerminalOutput, protocol.MethodDevTerminalScreen, protocol.MethodDevTerminalWait,
		protocol.MethodDevBrowserStatus, protocol.MethodDevBrowserPages, protocol.MethodDevBrowserConsole, protocol.MethodDevBrowserNetwork,
		protocol.MethodDevControlStatus, protocol.MethodDevPortList, protocol.MethodDevArtifactList, protocol.MethodCaptureImage}
	raw, _ := json.Marshal(map[string]string{"run_id": string(e.run.ID)})
	image, _ := json.Marshal(protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: strings.Repeat("a", 32)})
	for _, tc := range []struct {
		name  string
		local *Local
		want  control.PrincipalKind
	}{
		{"Assistant", e.srv.AssistantLocal(e.member.ID), control.PrincipalAssistant},
		{"person", e.srv.Local(e.member.ID), control.PrincipalMember},
	} {
		rec := &principalRecorder{developmentTestService: e.srv.cfg.Services.Development.(*developmentTestService), kinds: map[string]control.PrincipalKind{}}
		e.srv.cfg.Services.Development = rec
		for _, method := range methods {
			params := raw
			if method == protocol.MethodCaptureImage {
				params = image
			}
			_, err := tc.local.Call(t.Context(), method, params)
			if got := rec.kinds[method]; got != tc.want {
				t.Errorf("%s %s reached the development service as %q (%v), want %q", tc.name, method, got, err, tc.want)
			}
			refused := tc.want == control.PrincipalAssistant && (strings.HasPrefix(method, "dev.browser.") || method == protocol.MethodDevControlStatus)
			if refused && (err == nil || err.Code != protocol.CodeInvalidState || err.Message != scheduler.ErrDesktopPreview.Error()) {
				t.Errorf("%s %s with a desktop preview shared = %v, want %q", tc.name, method, err, scheduler.ErrDesktopPreview)
			}
		}
		e.srv.cfg.Services.Development = rec.developmentTestService
	}
}

// TestAssistantEvidenceLeavesOutPreviewCaptures: the Assistant's evidence
// reads hold no capture taken in a desktop preview, and it cannot open one;
// the person reads and opens every retained capture.
func TestAssistantEvidenceLeavesOutPreviewCaptures(t *testing.T) {
	e := newTestEnv(t, nil)
	data := testPNG(t, 4, 4)
	packet := handlerPacket("preview-pictures", e.ws.ID, e.run.ID, e.member.ID)
	server := protocol.DevArtifact{ID: strings.Repeat("c", 32), RunID: string(e.run.ID), Source: "browser", Incarnation: "browser-1", ContentType: "image/png",
		Bytes: int64(len(data)), Width: 4, Height: 4, URL: "http://localhost:5173/server"}
	preview := server
	preview.ID, preview.Incarnation, preview.URL = strings.Repeat("d", 32), "preview-1", "http://localhost:5173/preview"
	terminal := protocol.DevArtifact{ID: strings.Repeat("e", 32), RunID: string(e.run.ID), Source: "terminal", Incarnation: "terminal-1", TerminalID: "shell",
		ContentType: "image/png", Bytes: int64(len(data)), Width: 4, Height: 4}
	packet.Captures = []protocol.DevArtifact{server, preview, terminal}
	if err := e.store.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	stored, err := e.store.GetEvidencePacket(t.Context(), packet.ID)
	if err != nil {
		t.Fatal(err)
	}
	fake := &retainedArtifactTestService{artifact: preview}
	fake.packet = protocol.EvidencePacket{ID: packet.ID, RunID: string(e.run.ID), Captures: stored.Captures}
	fake.list = protocol.EvidencePacketListResult{Packets: []protocol.EvidencePacket{fake.packet}}
	e.srv.cfg.Services.Evidence = fake
	ids := func(captures []protocol.DevArtifact) string {
		var out []string
		for _, c := range captures {
			out = append(out, c.Incarnation)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		name  string
		local *Local
		want  string
	}{
		{"Assistant", e.srv.AssistantLocal(e.member.ID), "browser-1,terminal-1"},
		{"person", e.srv.Local(e.member.ID), "browser-1,preview-1,terminal-1"},
	} {
		var got protocol.RunEvidenceGetResult
		raw, _ := json.Marshal(protocol.RunEvidenceGetParams{WorkspaceID: string(e.ws.ID), PacketID: packet.ID})
		reply, perr := tc.local.Call(t.Context(), protocol.MethodRunEvidenceGet, raw)
		if perr != nil || json.Unmarshal(reply, &got) != nil || ids(got.Packet.Captures) != tc.want {
			t.Fatalf("%s run.evidence.get captures = %q, %v; want %q", tc.name, ids(got.Packet.Captures), perr, tc.want)
		}
		var list protocol.EvidencePacketListResult
		raw, _ = json.Marshal(protocol.RunEvidenceListParams{WorkspaceID: string(e.ws.ID), RunID: string(e.run.ID)})
		reply, perr = tc.local.Call(t.Context(), protocol.MethodRunEvidenceList, raw)
		if perr != nil || json.Unmarshal(reply, &list) != nil || len(list.Packets) != 1 || ids(list.Packets[0].Captures) != tc.want {
			t.Fatalf("%s run.evidence.list = %+v, %v; want one packet with %q", tc.name, list, perr, tc.want)
		}
		fake.source = io.NopCloser(bytes.NewReader(data))
		var image protocol.CaptureImageResult
		raw, _ = json.Marshal(protocol.CaptureImageParams{RunID: string(e.run.ID), ArtifactID: preview.ID, EvidencePacketID: packet.ID})
		reply, perr = tc.local.Call(t.Context(), protocol.MethodCaptureImage, raw)
		shown := perr == nil && json.Unmarshal(reply, &image) == nil && bytes.Equal(image.Data, data)
		if want := tc.name == "person"; shown != want || !want && (perr == nil || perr.Code != protocol.CodeNotFound || strings.Contains(perr.Message, "localhost")) {
			t.Fatalf("%s capture.image of a retained preview capture = %+v, %v; want shown %v", tc.name, image.Artifact, perr, want)
		}
	}
}
