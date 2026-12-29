package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/browser"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestDesktopPreviewAgentAndMemberShareOnlyTheLiveGuest(t *testing.T) {
	e, run := developmentFixture(t)
	s := e.sched
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := control.Principal{Kind: control.PrincipalMember, MemberID: run.MemberID}
	allow := func(context.Context) error { return nil }
	server, desktop := net.Pipe()
	defer func() { _ = desktop.Close() }()
	if err := desktop.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.ServePreview(ctx, run.ID, owner, server, func(context.Context) error { return permissions.ErrDenied }); !errors.Is(err, permissions.ErrDenied) {
		t.Fatalf("unauthorized desktop: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- s.ServePreview(ctx, run.ID, owner, server, allow) }()
	decoder := json.NewDecoder(desktop)
	var ack protocol.DevStreamResponse
	if err := decoder.Decode(&ack); err != nil || !ack.OK || ack.SessionID == "" {
		t.Fatalf("connect: %+v, %v", ack, err)
	}
	if err := s.ServePreview(ctx, run.ID, owner, server, allow); !errors.Is(err, control.ErrOccupied) {
		t.Fatalf("second host replaced the first: %v", err)
	}
	page := browser.Page{SessionID: ack.SessionID, PageID: "guest", PageRevision: 1, ViewportID: "viewport", Width: 900, Height: 600, URL: "http://localhost:5173/"}
	var releases atomic.Int32
	go func() {
		var opened bool
		for {
			var cmd struct {
				ID      uint64          `json:"id"`
				Request browser.Request `json:"request"`
			}
			if decoder.Decode(&cmd) != nil {
				return
			}
			r := browser.Result{SessionID: ack.SessionID}
			switch cmd.Request.Operation {
			case "pages":
				if opened {
					r.SelectedPageID = page.PageID
					r.Pages = []browser.Page{page}
				}
			case "open":
				opened = true
				r.Page = &page
			case "inspect":
				r.Page = &page
				r.Element = &browser.Element{Selector: "button#save", Name: "Save"}
			case "release-input":
				releases.Add(1)
			case "select_option":
				if cmd.Request.Values == nil || len(cmd.Request.Values) != 0 {
					t.Error("clearing a selection requires an empty array")
				}
				r.Page = &page
			case "reset":
				opened = false
			default:
				t.Errorf("unexpected browser operation: %s", cmd.Request.Operation)
			}
			if json.NewEncoder(desktop).Encode(map[string]any{"id": cmd.ID, "result": r}) != nil {
				return
			}
		}
	}()
	opened, err := s.HandleAgent(ctx, run.ID, protocol.MethodDevBrowserOpen, json.RawMessage(`{"control_session_id":"agent-controller","url":"http://localhost:5173/"}`))
	if err != nil {
		t.Fatal(err)
	}
	result := opened.(protocol.DevBrowserOpenResult)
	if result.Page.SessionID != ack.SessionID || result.Page.PageID != page.PageID {
		t.Fatalf("agent opened another browser: %+v", result)
	}
	target := protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: ack.SessionID}, PageID: page.PageID, PageRevision: 1}
	memberCall := func(method string, params any) any {
		t.Helper()
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		value, err := s.CallDevelopment(ctx, run.ID, owner, method, raw, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	inspected := memberCall(protocol.MethodDevBrowserInspect, protocol.DevBrowserInspectParams{DevBrowserPageTarget: target, ViewportID: page.ViewportID, X: 25, Y: 10}).(protocol.DevBrowserInspectResult)
	if inspected.Element == nil || inspected.Element.Selector != "button#save" {
		t.Fatalf("annotation on agent's page: %+v", inspected)
	}
	surface := protocol.DevSurface{Kind: "browser", ID: "browser", Incarnation: ack.SessionID}
	lease := memberCall(protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{Surface: surface}, ControlSessionID: "my-desktop", Takeover: true, ExpectedGeneration: result.Control.ControlGeneration}).(protocol.DevControlAcquireResult)
	before := releases.Load()
	second := memberCall(protocol.MethodDevControlAcquire, protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{Surface: surface}, ControlSessionID: "another-device", Takeover: true, ExpectedGeneration: lease.Controller.ControlGeneration}).(protocol.DevControlAcquireResult)
	if releases.Load() == before {
		t.Fatal("native input was not revoked on takeover without an intervening action")
	}
	memberCall(protocol.MethodDevBrowserAction, protocol.DevBrowserActionParams{DevBrowserPageTarget: target, DevControlFence: second.Controller.DevControlFence, Action: "select_option", NodeID: "choice"})
	raw, marshalErr := json.Marshal(protocol.DevBrowserActionParams{DevBrowserPageTarget: target, DevControlFence: result.Control, Action: "text", Text: "stale input"})
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	var refusal *protocol.Error
	if _, err := s.HandleAgent(ctx, run.ID, protocol.MethodDevBrowserAction, raw); !errors.As(err, &refusal) || refusal.Code != protocol.CodeConflict {
		t.Fatalf("agent was not fenced after human takeover: %v", err)
	}
	reset := memberCall(protocol.MethodDevBrowserReset, protocol.DevBrowserResetParams{DevBrowserTarget: target.DevBrowserTarget, DevControlFence: second.Controller.DevControlFence}).(protocol.DevBrowserResetResult)
	if reset.SessionID == ack.SessionID {
		t.Fatal("reset retained the old partition")
	}
	if _, retryErr := s.HandleAgent(ctx, run.ID, protocol.MethodDevBrowserOpen, json.RawMessage(`{"control_session_id":"agent-controller","url":"http://localhost:5173/"}`)); retryErr == nil || !strings.Contains(retryErr.Error(), "already initialized") {
		t.Fatalf("bootstrap after reset = %v", retryErr)
	}
	_ = desktop.Close()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("preview still attached after the desktop disconnected")
	}
	if _, held := s.cfg.Control.SurfaceStatus(string(run.ID), browserSurface(ack.SessionID)); held {
		t.Fatal("disconnected desktop retained its input lease")
	}
	status := memberCall(protocol.MethodDevBrowserStatus, protocol.DevBrowserStatusParams{}).(protocol.DevBrowserStatusResult)
	if status.Running || status.SessionID == ack.SessionID {
		t.Fatalf("expected server fallback after disconnect, got %+v", status)
	}
}

// TestAssistantCallsNeverReachADesktopPreview: while a member shares a
// desktop preview, every browser call of their Assistant is refused before
// any command reaches the preview, and the member's own calls still do.
func TestAssistantCallsNeverReachADesktopPreview(t *testing.T) {
	e, run := developmentFixture(t)
	s := e.sched
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := control.Principal{Kind: control.PrincipalMember, MemberID: run.MemberID}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: run.MemberID}
	server, desktop := net.Pipe()
	defer func() { _ = desktop.Close() }()
	go func() { _ = s.ServePreview(ctx, run.ID, owner, server, func(context.Context) error { return nil }) }()
	decoder := json.NewDecoder(desktop)
	var ack protocol.DevStreamResponse
	if err := decoder.Decode(&ack); err != nil || !ack.OK {
		t.Fatalf("connect: %+v, %v", ack, err)
	}
	received := make(chan string, 64)
	go func() {
		for {
			var cmd struct {
				ID      uint64          `json:"id"`
				Request browser.Request `json:"request"`
			}
			if decoder.Decode(&cmd) != nil {
				return
			}
			received <- cmd.Request.Operation
			if json.NewEncoder(desktop).Encode(map[string]any{"id": cmd.ID, "result": browser.Result{SessionID: ack.SessionID}}) != nil {
				return
			}
		}
	}()
	surface := protocol.DevSurface{Kind: "browser", ID: "browser", Incarnation: ack.SessionID}
	target := protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: ack.SessionID}, PageID: "guest", PageRevision: 1}
	calls := map[string]any{
		protocol.MethodDevBrowserStatus:   protocol.DevBrowserStatusParams{},
		protocol.MethodDevBrowserPages:    protocol.DevBrowserPagesParams{DevBrowserTarget: target.DevBrowserTarget},
		protocol.MethodDevBrowserOpen:     protocol.DevBrowserOpenParams{URL: "http://localhost:5173/"},
		protocol.MethodDevBrowserNavigate: protocol.DevBrowserNavigateParams{DevBrowserPageTarget: target, URL: "http://localhost:5173/"},
		protocol.MethodDevControlStatus:   protocol.DevControlStatusParams{Surface: surface},
		protocol.MethodDevControlAcquire:  protocol.DevControlAcquireParams{DevControlStatusParams: protocol.DevControlStatusParams{Surface: surface}, ControlSessionID: "card"},
	}
	for method, params := range calls {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CallDevelopment(ctx, run.ID, assistant, method, raw, func() error { return nil }); !errors.Is(err, ErrDesktopPreview) {
			t.Errorf("Assistant %s with a desktop preview shared = %v, want %v", method, err, ErrDesktopPreview)
		}
	}
	select {
	case op := <-received:
		t.Fatalf("an Assistant call reached the desktop preview as %q", op)
	default:
	}
	raw, err := json.Marshal(calls[protocol.MethodDevBrowserPages])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CallDevelopment(ctx, run.ID, owner, protocol.MethodDevBrowserPages, raw, func() error { return nil }); err != nil {
		t.Fatalf("member's page list with a desktop preview shared: %v", err)
	}
	if op := <-received; op != "pages" {
		t.Fatalf("member's page list reached the preview as %q", op)
	}
}

// TestAssistantBrowserReadsNeverReachADesktopPreview: while a member shares a
// desktop preview, every browser call of their Assistant is refused before
// any command reaches the preview, and the member's own calls still do.
func TestAssistantBrowserReadsNeverReachADesktopPreview(t *testing.T) {
	e, run := developmentFixture(t)
	s := e.sched
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := control.Principal{Kind: control.PrincipalMember, MemberID: run.MemberID}
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: run.MemberID}
	allow := func() error { return nil }
	server, desktop := net.Pipe()
	defer func() { _ = desktop.Close() }()
	go func() { _ = s.ServePreview(ctx, run.ID, owner, server, func(context.Context) error { return nil }) }()
	decoder := json.NewDecoder(desktop)
	var ack protocol.DevStreamResponse
	if err := decoder.Decode(&ack); err != nil || !ack.OK {
		t.Fatalf("connect: %+v, %v", ack, err)
	}
	received := make(chan string, 64)
	go func() {
		for {
			var cmd struct {
				ID      uint64          `json:"id"`
				Request browser.Request `json:"request"`
			}
			if decoder.Decode(&cmd) != nil {
				return
			}
			received <- cmd.Request.Operation
			if json.NewEncoder(desktop).Encode(map[string]any{"id": cmd.ID, "result": browser.Result{SessionID: ack.SessionID}}) != nil {
				return
			}
		}
	}()
	surface := protocol.DevSurface{Kind: "browser", ID: "browser", Incarnation: ack.SessionID}
	target := protocol.DevBrowserPageTarget{DevBrowserTarget: protocol.DevBrowserTarget{SessionID: ack.SessionID}, PageID: "guest", PageRevision: 1}
	calls := map[string]any{
		protocol.MethodDevBrowserStatus:   protocol.DevBrowserStatusParams{},
		protocol.MethodDevBrowserPages:    protocol.DevBrowserPagesParams{DevBrowserTarget: target.DevBrowserTarget},
		protocol.MethodDevBrowserConsole:  protocol.DevBrowserConsoleParams{DevBrowserPageTarget: target},
		protocol.MethodDevBrowserNetwork:  protocol.DevBrowserNetworkParams{DevBrowserPageTarget: target},
		protocol.MethodDevBrowserOpen:     protocol.DevBrowserOpenParams{URL: "http://localhost:5173/"},
		protocol.MethodDevBrowserNavigate: protocol.DevBrowserNavigateParams{DevBrowserPageTarget: target, URL: "http://localhost:5173/"},
		protocol.MethodDevControlStatus:   protocol.DevControlStatusParams{Surface: surface},
	}
	for method, params := range calls {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CallDevelopment(ctx, run.ID, assistant, method, raw, allow); !errors.Is(err, ErrDesktopPreview) {
			t.Errorf("Assistant %s with a desktop preview shared = %v, want %v", method, err, ErrDesktopPreview)
		}
	}
	if _, _, err := s.DevelopmentBrowserFrames(ctx, run.ID, assistant, target, allow); !errors.Is(err, ErrDesktopPreview) {
		t.Errorf("Assistant browser frames with a desktop preview shared = %v, want %v", err, ErrDesktopPreview)
	}
	select {
	case op := <-received:
		t.Fatalf("an Assistant call reached the desktop preview as %q", op)
	default:
	}
	raw, err := json.Marshal(calls[protocol.MethodDevBrowserPages])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CallDevelopment(ctx, run.ID, owner, protocol.MethodDevBrowserPages, raw, allow); err != nil {
		t.Fatalf("member's page list with a desktop preview shared: %v", err)
	}
	if op := <-received; op != "pages" {
		t.Fatalf("member's page list reached the preview as %q", op)
	}
}

// TestAssistantCaptureListLeavesOutPreviewCaptures: the Assistant's capture
// list holds no capture taken in a desktop preview, page by page, while the
// member's list holds every capture.
func TestAssistantCaptureListLeavesOutPreviewCaptures(t *testing.T) {
	e, run := developmentFixture(t)
	s := e.sched
	png := captureFixture(t, s, run.ID)
	saved := map[string]protocol.DevArtifact{}
	for i, incarnation := range []string{"server-1", "preview-1", "preview-2", "server-2", "preview-3"} {
		capture := browser.Capture{Bytes: make([]byte, png.Bytes), Metadata: browser.Metadata{Page: browser.Page{SessionID: incarnation, PageID: "page", PageRevision: 1, ViewportID: "viewport", URL: "http://localhost:5173/" + incarnation, Width: png.Width, Height: png.Height},
			ContentType: "image/png", CapturedAt: time.Now().UTC().Add(time.Duration(i+1) * time.Second)}}
		artifact, err := s.saveDevelopmentCapture(t.Context(), run.ID, "browser", "", capture, 0, checkoutSeen{})
		if err != nil {
			t.Fatal(err)
		}
		saved[incarnation] = artifact
	}
	list := func(p control.Principal) []string {
		var got []string
		after := ""
		for {
			raw, _ := json.Marshal(protocol.DevArtifactListParams{After: after, Limit: 1})
			res, err := s.CallDevelopment(t.Context(), run.ID, p, protocol.MethodDevArtifactList, raw, func() error { return nil })
			if err != nil {
				t.Fatalf("%s capture list: %v", p.Kind, err)
			}
			page := res.(protocol.DevArtifactListResult)
			for _, a := range page.Artifacts {
				got = append(got, a.Incarnation)
			}
			if page.Next == "" {
				return got
			}
			if len(page.Artifacts) == 0 {
				t.Fatalf("%s capture list gave an empty page with next %q", p.Kind, page.Next)
			}
			after = page.Next
		}
	}
	assistant := list(control.Principal{Kind: control.PrincipalAssistant, MemberID: run.MemberID})
	if strings.Join(assistant, ",") != "session-1,server-1,server-2" {
		t.Fatalf("Assistant capture list = %v, want only the server browser's captures", assistant)
	}
	member := list(control.Principal{Kind: control.PrincipalMember, MemberID: run.MemberID})
	if strings.Join(member, ",") != "session-1,server-1,preview-1,preview-2,server-2,preview-3" {
		t.Fatalf("member capture list = %v, want every capture", member)
	}
	if !PreviewCapture(saved["preview-1"]) || PreviewCapture(saved["server-1"]) || PreviewCapture(png) {
		t.Fatal("PreviewCapture does not tell a preview capture by its incarnation")
	}
	allow := func() error { return nil }
	for kind, want := range map[control.PrincipalKind]bool{control.PrincipalAssistant: false, control.PrincipalMember: true} {
		p := control.Principal{Kind: kind, MemberID: run.MemberID}
		for _, incarnation := range []string{"preview-1", "server-1"} {
			id := saved[incarnation].ID
			shown := want || incarnation == "server-1"
			raw, _ := json.Marshal(protocol.DevArtifactGetParams{ArtifactID: id})
			res, err := s.CallDevelopment(t.Context(), run.ID, p, protocol.MethodDevArtifactGet, raw, allow)
			if got := err == nil; got != shown || !shown && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("%s dev.artifact.get of %s = %+v, %v; want shown %v", kind, incarnation, res, err, shown)
			}
			artifact, reader, err := s.OpenDevelopmentArtifact(t.Context(), run.ID, p, id, allow)
			if reader != nil {
				_ = reader.Close()
			}
			if got := err == nil; got != shown || !shown && (!errors.Is(err, fs.ErrNotExist) || artifact.URL != "") {
				t.Fatalf("%s open of %s = %+v, %v; want shown %v", kind, incarnation, artifact, err, shown)
			}
		}
	}
}

// TestAssistantPreviewCaptureReadsAsMissing: for the Assistant, getting or
// opening a capture taken in a desktop preview fails exactly as for a
// capture that does not exist.
func TestAssistantPreviewCaptureReadsAsMissing(t *testing.T) {
	e, run := developmentFixture(t)
	s := e.sched
	png := captureFixture(t, s, run.ID)
	capture := browser.Capture{Bytes: make([]byte, png.Bytes), Metadata: browser.Metadata{Page: browser.Page{SessionID: "preview-1", PageID: "page", PageRevision: 1, ViewportID: "viewport", Width: png.Width, Height: png.Height},
		ContentType: "image/png", CapturedAt: time.Now().UTC()}}
	hidden, err := s.saveDevelopmentCapture(t.Context(), run.ID, "browser", "", capture, 0, checkoutSeen{})
	if err != nil {
		t.Fatal(err)
	}
	missing := strings.Repeat("0", 32)
	assistant := control.Principal{Kind: control.PrincipalAssistant, MemberID: run.MemberID}
	allow := func() error { return nil }
	get := func(id string) error {
		raw, _ := json.Marshal(protocol.DevArtifactGetParams{ArtifactID: id})
		_, err := s.CallDevelopment(t.Context(), run.ID, assistant, protocol.MethodDevArtifactGet, raw, allow)
		return err
	}
	open := func(id string) error {
		_, _, err := s.OpenDevelopmentArtifact(t.Context(), run.ID, assistant, id, allow)
		return err
	}
	for name, read := range map[string]func(string) error{"get": get, "open": open} {
		gone, shown := read(missing), read(hidden.ID)
		if gone == nil || shown == nil {
			t.Fatalf("%s: missing = %v, preview capture = %v; want both refused", name, gone, shown)
		}
		var goneType, shownType *fs.PathError
		if want := strings.ReplaceAll(gone.Error(), missing, hidden.ID); shown.Error() != want || errors.As(gone, &goneType) != errors.As(shown, &shownType) ||
			DevelopmentErrorCode(gone) != DevelopmentErrorCode(shown) {
			t.Fatalf("%s of a preview capture = %T %q, want it read as a missing one: %T %q", name, shown, shown, gone, want)
		}
	}
}
