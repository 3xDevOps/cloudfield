package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func previewDevice(t *testing.T, e *testEnv, member domain.MemberID) domain.DeviceID {
	t.Helper()
	devices, err := e.db.ListDevices(t.Context(), member)
	if err != nil || len(devices) != 1 || devices[0].Status != domain.DeviceApproved {
		t.Fatalf("expected one approved device: %v", err)
	}
	return devices[0].ID
}

func TestPeerPreviewRequiresOwnersDeviceAndWorkspace(t *testing.T) {
	w := newScopedWorld(t, func(c *Config) { c.AssistantMemory = true })
	signer, m := w.granted(t, "Member A", domain.RoleCollaborator, w.ws.ID)
	device := connIdentity{member: m.ID, device: previewDevice(t, w.testEnv, m.ID), direct: true}
	ctx := context.WithValue(t.Context(), connIdentityKey{}, device)
	raw := json.RawMessage(fmt.Sprintf(`{"workspace_id":%q,"id":"mem-a","expected_version":2}`, w.ws.ID))
	quote := protocol.PeerPreviewQuote{ID: "mem-a", Version: 2, Body: "Two lines\nnext line", SourceKind: "settings", WrittenBy: "person", UpdatedAt: time.Now().UTC()}
	var calls int
	var resultErr error
	result := &quote
	var preview PeerPreviewFunc = func(ctx context.Context, d peer.Device, ws domain.WorkspaceID, id string, version int) (*protocol.PeerPreviewQuote, error) {
		calls++
		if d.Member != m.ID || d.ID != device.device || ws != w.ws.ID || id != "mem-a" || version != 2 {
			t.Fatalf("preview as %+v for %q %q version %d", d, ws, id, version)
		}
		if until, ok := ctx.Deadline(); !ok || time.Until(until) > 5*time.Second {
			t.Fatalf("preview deadline = %v, %v", until, ok)
		}
		return result, resultErr
	}
	h := guarded(protocol.MethodAssistantMemoryPeerPreview, permissions.View, nil, peerPreview(func(*Server) PeerPreviewFunc { return preview }))
	for name, caller := range map[string]context.Context{
		"local":            t.Context(),
		"node":             context.WithValue(t.Context(), tailnetNodeKey{}, "node-a"),
		"other member":     context.WithValue(ctx, connIdentityKey{}, connIdentity{member: w.member.ID, device: device.device}),
		"device owner":     context.WithValue(ctx, connIdentityKey{}, connIdentity{member: m.ID, device: previewDevice(t, w.testEnv, w.member.ID)}),
		"connector client": context.WithValue(ctx, connIdentityKey{}, connIdentity{member: m.ID, device: device.device, connectorClient: "app"}),
		"connector":        context.WithValue(ctx, connIdentityKey{}, connIdentity{member: m.ID, device: device.device, connector: "con-a"}),
		"via":              domain.WithVia(ctx, "app"),
		"assistant":        context.WithValue(ctx, assistantCallKey{}, true),
	} {
		if out, err := h(w.srv, caller, m.ID, raw); out != nil || err == nil || err.Code != protocol.CodeDenied {
			t.Errorf("%s = %+v, %v", name, out, err)
		}
	}
	if _, err := h(w.srv, ctx, m.ID, append(json.RawMessage(`{"owner":"mem-b",`), raw[1:]...)); err == nil || err.Code != protocol.CodeInvalidParams {
		t.Fatalf("params = %v", err)
	}
	other := json.RawMessage(fmt.Sprintf(`{"workspace_id":%q,"id":"mem-a","expected_version":2}`, w.foreign.ID))
	if out, err := h(w.srv, ctx, m.ID, other); err != nil || out != (protocol.PeerPreviewResult{}) {
		t.Fatalf("outside workspace = %+v, %v", out, err)
	}
	_, viewer := w.granted(t, "Member B", domain.RoleViewer, w.ws.ID)
	viewCtx := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: viewer.ID, device: previewDevice(t, w.testEnv, viewer.ID)})
	if out, err := h(w.srv, viewCtx, viewer.ID, raw); err != nil || out != (protocol.PeerPreviewResult{}) {
		t.Fatalf("viewer = %+v, %v", out, err)
	}
	if calls != 0 {
		t.Fatalf("preview calls = %d", calls)
	}

	out, err := h(w.srv, ctx, m.ID, raw)
	if err != nil || out != (protocol.PeerPreviewResult{Quote: &quote}) || calls != 1 {
		t.Fatalf("preview = %+v, %v, calls = %d", out, err, calls)
	}
	for _, tc := range []struct {
		q   *protocol.PeerPreviewQuote
		err error
	}{
		{nil, nil}, {&quote, peer.ErrUnavailable}, {&quote, context.DeadlineExceeded},
		{&protocol.PeerPreviewQuote{ID: quote.ID, Version: 3}, nil}, {&protocol.PeerPreviewQuote{ID: "mem-b", Version: 2}, nil},
	} {
		result, resultErr = tc.q, tc.err
		if out, err := h(w.srv, ctx, m.ID, raw); err != nil || out != (protocol.PeerPreviewResult{}) {
			t.Errorf("unavailable = %+v, %v", out, err)
		}
	}
	result, resultErr = &quote, errors.New("read failed")
	if out, err := h(w.srv, ctx, m.ID, raw); out != nil || err == nil || err.Code != protocol.CodeUnavailable || err.Message != "Unavailable" {
		t.Fatalf("read error = %+v, %v", out, err)
	}

	before := calls
	dev := expireLease(t, w.testEnv, signer)
	if out, err := h(w.srv, ctx, m.ID, raw); out != nil || err == nil || err.Code != protocol.CodeDenied || calls != before {
		t.Fatalf("direct lease required: %+v, %v, calls = %d", out, err, calls)
	}
	if err := w.db.RevokeDevice(ctx, dev.ID, domain.DeviceApproved); err != nil {
		t.Fatal(err)
	}
	if out, err := h(w.srv, withDevice(m.ID, dev), m.ID, raw); out != nil || err == nil || err.Code != protocol.CodeDenied || calls != before {
		t.Fatalf("approved device required: %+v, %v, calls = %d", out, err, calls)
	}
}

func TestPeerPreviewOffMatchesAbsentMethod(t *testing.T) {
	for _, memory := range []bool{false, true} {
		e := newAssistantMemoryEnv(t, memory)
		dev := previewDevice(t, e, e.member.ID)
		ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, device: dev})
		call := memoryCaller(t, e, e.member.ID, dev)
		for _, screens := range []bool{false, true} {
			e.srv.cfg.AssistantScreens = screens
			var info protocol.ServerInfoResult
			if err := call(protocol.MethodServerInfo, nil, &info); err != nil || slices.Contains(info.Features, protocol.FeatureAssistantTeam) ||
				slices.Contains(info.Features, protocol.FeatureAssistantMemoryPeerPreview) || slices.Contains(info.Features, protocol.FeatureAssistantMemoryPeerSuggestion) ||
				slices.Contains(info.Features, protocol.FeatureAssistantMemory) != memory || slices.Contains(info.Features, protocol.FeatureAssistantScreens) != (memory && screens) {
				t.Fatalf("memory %v screens %v: features = %v, %v", memory, screens, info.Features, err)
			}
		}
		var preview PeerPreviewFunc
		if !memory {
			preview = func(context.Context, peer.Device, domain.WorkspaceID, string, int) (*protocol.PeerPreviewQuote, error) {
				t.Fatal("preview called")
				return nil, nil
			}
		}
		h := peerPreview(func(*Server) PeerPreviewFunc { return preview })
		out, err := h(e.srv, ctx, e.member.ID, nil)
		_, baseline := e.srv.dispatch(ctx, e.member.ID, protocol.MethodAssistantMemoryPeerPreview, nil)
		if out != nil || !sameError(err, baseline) || err.Code != protocol.CodeMethodNotFound {
			t.Fatalf("memory %v: got %+v, %v, want %v", memory, out, err, baseline)
		}
	}
}

func TestPeerPreviewDiscoveryAndDispatch(t *testing.T) {
	e := newAssistantMemoryEnv(t, true)
	dev := previewDevice(t, e, e.member.ID)
	e.srv.cfg.PeerPreview = func(_ context.Context, d peer.Device, ws domain.WorkspaceID, id string, v int) (*protocol.PeerPreviewQuote, error) {
		if d.Member != e.member.ID || d.ID != dev || ws != e.ws.ID || id != "mem-a" || v != 3 {
			t.Fatal("wrong preview scope")
		}
		return &protocol.PeerPreviewQuote{ID: id, Version: v, Body: "Queue"}, nil
	}
	tailnet := e.srv.TailnetLocal(e.member.ID, "node-a")
	raw, perr := tailnet.Call(t.Context(), protocol.MethodServerInfo, nil)
	if perr != nil {
		t.Fatal(perr)
	}
	var tailnetInfo protocol.ServerInfoResult
	if err := json.Unmarshal(raw, &tailnetInfo); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tailnetInfo.Features, protocol.FeatureAssistantTeam) || slices.Contains(tailnetInfo.Features, protocol.FeatureAssistantMemoryPeerPreview) {
		t.Fatalf("tailnet features %v", tailnetInfo.Features)
	}
	p := protocol.PeerPreviewParams{WorkspaceID: string(e.ws.ID), ID: "mem-a", ExpectedVersion: 3}
	for _, device := range []domain.DeviceID{"", "dev-other", dev} {
		var info protocol.ServerInfoResult
		call := memoryCaller(t, e, e.member.ID, device)
		if perr := call(protocol.MethodServerInfo, nil, &info); perr != nil || !slices.Contains(info.Features, protocol.FeatureAssistantTeam) ||
			slices.Contains(info.Features, protocol.FeatureAssistantMemoryPeerPreview) != (device == dev) {
			t.Fatalf("device %q: features %v, %v", device, info.Features, perr)
		}
		var result protocol.PeerPreviewResult
		perr := call(protocol.MethodAssistantMemoryPeerPreview, p, &result)
		if device != dev {
			if perr == nil || perr.Code != protocol.CodeDenied || result.Quote != nil {
				t.Fatalf("signed-in device required: %+v, %v", result, perr)
			}
		} else if perr != nil || result.Quote == nil || result.Quote.Body != "Queue" {
			t.Fatalf("preview %+v, %v", result, perr)
		}
	}
}
