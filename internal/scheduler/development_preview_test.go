package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/browser"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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
