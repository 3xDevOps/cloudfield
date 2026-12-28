package sshd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// TestAssistantQuestionPicturesLeaveOutPreviewCaptures: a question's
// picture taken in a desktop preview reaches the Assistant without its
// packet, capture, digest, revision or size, in Needs you, in the
// question's earlier version and in the question history; the picture
// stays listed, so the question stays one a person answers. The person
// reads every picture whole.
func TestAssistantQuestionPicturesLeaveOutPreviewCaptures(t *testing.T) {
	e, svc := newQuestionEnv(t)
	clean := false
	packet := handlerPacket("preview-question", e.run.WorkspaceID, e.run.ID, e.run.MemberID)
	for _, c := range []struct{ id, incarnation string }{{"srv", "browser-1"}, {"pv", "preview-1"}} {
		packet.Captures = append(packet.Captures, protocol.DevArtifact{ID: c.id, RunID: string(e.run.ID), Source: "browser", Incarnation: c.incarnation,
			ContentType: "image/png", Bytes: 3, Width: 1280, Height: 800, GitHead: "c1", Dirty: &clean, Digest: "sha256:" + c.id})
	}
	if err := e.db.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	picture := func(artifact string) protocol.QuestionPicture {
		return protocol.QuestionPicture{PacketID: packet.ID, ArtifactID: artifact, Viewport: protocol.PictureViewportDesktop, Caption: "Merged", Alt: "The pull request merged"}
	}
	choice := func(pictures ...protocol.QuestionPicture) protocol.CoordQuestionChoice {
		return protocol.CoordQuestionChoice{Default: "wait", Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge", Pictures: pictures}}}
	}
	id := askOwner(t, svc, e.run.ID, "k1", choice(picture("pv")))
	if _, perr := svc.Ask(t.Context(), e.run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (k1)", IdempotencyKey: "k1-2", Replaces: id,
		CoordQuestionChoice: choice(picture("srv"), picture("pv"))}); perr != nil {
		t.Fatal(perr)
	}
	refs := func(options []protocol.CoordQuestionOption) string {
		var out []string
		for _, o := range options {
			for _, p := range o.Pictures {
				out = append(out, fmt.Sprintf("%s/%s/%s/%s/%dx%d/%s", p.PacketID, p.ArtifactID, p.Digest, p.Revision, p.Width, p.Height, p.Caption))
			}
		}
		return strings.Join(out, " ")
	}
	full := func(a string) string { return packet.ID + "/" + a + "/sha256:" + a + "/c1/1280x800/Merged" }
	hidden := "////0x0/Merged"
	for _, tc := range []struct {
		name          string
		local         *Local
		current, prev string
	}{
		{"Assistant", e.srv.AssistantLocal(e.member.ID), full("srv") + " " + hidden, hidden},
		{"person", e.srv.Local(e.member.ID), full("srv") + " " + full("pv"), full("pv")},
	} {
		reply, perr := tc.local.Call(t.Context(), protocol.MethodAttentionList, json.RawMessage(`{}`))
		var list protocol.AttentionListResult
		if perr != nil || json.Unmarshal(reply, &list) != nil {
			t.Fatalf("%s attention.list: %v", tc.name, perr)
		}
		i := slices.IndexFunc(list.Optional, func(it protocol.AttentionItem) bool { return it.Question != nil && it.Question.ID == id })
		if i < 0 {
			t.Fatalf("%s Needs you has question %s at %d of %d; want its pictures %q", tc.name, id, i, len(list.Optional), tc.current)
		}
		if got := refs(list.Optional[i].Question.Options); got != tc.current {
			t.Fatalf("%s Needs you pictures = %q, want %q", tc.name, got, tc.current)
		}
	}
	if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: id, To: protocol.QuestionDefaulted, Kind: "default", OptionID: "wait", Answer: "wait", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		local         *Local
		current, prev string
	}{
		{"Assistant", e.srv.AssistantLocal(e.member.ID), full("srv") + " " + hidden, hidden},
		{"person", e.srv.Local(e.member.ID), full("srv") + " " + full("pv"), full("pv")},
	} {
		reply, perr := tc.local.Call(t.Context(), protocol.MethodQuestionHistory, json.RawMessage(`{}`))
		var history protocol.QuestionHistoryResult
		if perr != nil || json.Unmarshal(reply, &history) != nil || len(history.Items) != 1 || len(history.Items[0].Earlier) != 1 {
			t.Fatalf("%s question.history = %+v, %v", tc.name, history, perr)
		}
		if got := refs(history.Items[0].Question.Options); got != tc.current {
			t.Fatalf("%s history pictures = %q, want %q", tc.name, got, tc.current)
		}
		if got := refs(history.Items[0].Earlier[0].Options); got != tc.prev {
			t.Fatalf("%s earlier version pictures = %q, want %q", tc.name, got, tc.prev)
		}
	}
}

// TestAssistantEvidenceOfOnlyPreviewCapturesNamesNoCaptures: a packet that
// retained only captures taken in a desktop preview reaches the Assistant,
// from every evidence read, with no capture, no development captures
// source and no capture selection provenance; the person reads it whole.
func TestAssistantEvidenceOfOnlyPreviewCapturesNamesNoCaptures(t *testing.T) {
	e := newTestEnv(t, nil)
	packet := protocol.EvidencePacket{ID: "preview-only", RunID: string(e.run.ID), Provenance: "development-capture-selection",
		Sources:  []protocol.EvidenceSourceFact{{Name: "git", Available: true}, {Name: "development_captures", Available: true}},
		Captures: []protocol.DevArtifact{{ID: strings.Repeat("d", 32), RunID: string(e.run.ID), Source: "browser", Incarnation: "preview-1", URL: "http://localhost:5173/preview"}}}
	stored := handlerPacket(packet.ID, e.ws.ID, e.run.ID, e.member.ID)
	if err := e.store.CreateEvidencePacket(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	packet.ID = stored.ID
	fake := &handlerEvidenceService{packet: packet, list: protocol.EvidencePacketListResult{Packets: []protocol.EvidencePacket{packet}}, transcript: []byte("shell")}
	e.srv.cfg.Services.Evidence = fake
	shape := func(p protocol.EvidencePacket) string {
		var sources []string
		for _, s := range p.Sources {
			sources = append(sources, s.Name)
		}
		return fmt.Sprintf("captures=%d sources=%s provenance=%s", len(p.Captures), strings.Join(sources, ","), p.Provenance)
	}
	ws := string(e.ws.ID)
	reads := map[string]any{
		protocol.MethodRunEvidenceGet:        protocol.RunEvidenceGetParams{WorkspaceID: ws, PacketID: packet.ID},
		protocol.MethodRunEvidenceList:       protocol.RunEvidenceListParams{WorkspaceID: ws, RunID: string(e.run.ID)},
		protocol.MethodRunEvidencePatch:      protocol.RunEvidencePatchParams{WorkspaceID: ws, PacketID: packet.ID, MaxBytes: 128},
		protocol.MethodRunEvidenceTranscript: protocol.RunEvidenceTranscriptParams{WorkspaceID: ws, PacketID: packet.ID, MaxBytes: 128},
	}
	for _, tc := range []struct {
		name  string
		local *Local
		want  string
	}{
		{"Assistant", e.srv.AssistantLocal(e.member.ID), "captures=0 sources=git provenance="},
		{"person", e.srv.Local(e.member.ID), shape(packet)},
	} {
		for method, params := range reads {
			raw, _ := json.Marshal(params)
			reply, perr := tc.local.Call(t.Context(), method, raw)
			var got struct {
				Packet  protocol.EvidencePacket   `json:"packet"`
				Packets []protocol.EvidencePacket `json:"packets"`
			}
			if perr != nil || json.Unmarshal(reply, &got) != nil {
				t.Fatalf("%s %s: %v", tc.name, method, perr)
			}
			if method == protocol.MethodRunEvidenceList {
				got.Packet = got.Packets[0]
			}
			if s := shape(got.Packet); s != tc.want {
				t.Errorf("%s %s packet = %s, want %s", tc.name, method, s, tc.want)
			}
		}
	}
	if shape(fake.packet) != "captures=1 sources=git,development_captures provenance=development-capture-selection" {
		t.Fatalf("the Assistant's read changed the stored packet: %s", shape(fake.packet))
	}
}
