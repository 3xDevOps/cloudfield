package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestPeerSuggestionOffMatchesAbsent(t *testing.T) {
	for _, memory := range []bool{false, true} {
		e := newAssistantMemoryEnv(t, memory)
		devices, err := e.db.ListDevices(t.Context(), e.member.ID)
		if err != nil || len(devices) == 0 {
			t.Fatalf("expected a signed-in device: %v", err)
		}
		ctx := withDevice(e.member.ID, devices[0])
		var info protocol.ServerInfoResult
		call := memoryCaller(t, e, e.member.ID, devices[0].ID)
		if err := call(protocol.MethodServerInfo, nil, &info); err != nil || slices.Contains(info.Features, protocol.FeatureAssistantMemoryPeerSuggestion) {
			t.Fatalf("unexpected discovery with memory %t: %v", memory, err)
		}
		var list PeerSuggestionsFunc
		var resolve PeerResolveSuggestionFunc
		if !memory {
			list = func(context.Context, peer.Device, domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
				t.Fatal("unexpected read")
				return nil, nil
			}
			resolve = func(context.Context, peer.Device, domain.WorkspaceID, string, int, string) error {
				t.Fatal("unexpected choice")
				return nil
			}
		}
		for _, method := range []string{protocol.MethodAssistantMemoryPeerSuggestions, protocol.MethodAssistantMemoryPeerResolveSuggestion} {
			var out any
			var got *protocol.Error
			if method == protocol.MethodAssistantMemoryPeerSuggestions {
				out, got = peerSuggestions(e.srv, ctx, e.member.ID, nil, list)
			} else {
				out, got = peerResolveSuggestion(e.srv, ctx, e.member.ID, nil, resolve)
			}
			_, want := e.srv.dispatch(ctx, e.member.ID, method, nil)
			if out != nil || got == nil || got.Code != protocol.CodeMethodNotFound || !reflect.DeepEqual(got, want) {
				t.Errorf("%s off = %v, want %v", method, got, want)
			}
		}
	}
}

func TestShareSuggestionChecksDeviceAndVersion(t *testing.T) {
	e := newAccessEnv(t, func(c *Config) { c.AssistantMemory = true })
	ws := e.wsA.ID
	for _, m := range []domain.MemberID{e.u.ID, e.v.ID} {
		if err := e.db.GrantWorkspace(t.Context(), ws, m, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	list := json.RawMessage(fmt.Sprintf(`{"workspace_id":%q}`, ws))
	choice := func(action string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"workspace_id":%q,"id":"mem-a","expected_version":3,"action":%q}`, ws, action))
	}
	ctxFor := func(id connIdentity) context.Context {
		return context.WithValue(t.Context(), connIdentityKey{}, id)
	}
	device := func(member domain.MemberID) domain.DeviceID {
		t.Helper()
		devices, err := e.db.ListDevices(t.Context(), member)
		if err != nil || len(devices) != 1 {
			t.Fatalf("expected one device: %v", err)
		}
		return devices[0].ID
	}
	dev := device(e.u.ID)
	ctx := ctxFor(connIdentity{member: e.u.ID, device: dev})
	var calls int
	check := func(ctx context.Context, d peer.Device, workspace domain.WorkspaceID) {
		t.Helper()
		calls++
		end, ok := ctx.Deadline()
		if !ok || time.Until(end) > 5*time.Second || workspace != ws || d != (peer.Device{Member: e.u.ID, ID: dev}) {
			t.Fatal("expected a scoped call with a five-second deadline")
		}
	}
	item := protocol.PeerSuggestion{Workspace: ws, Topic: "release", Quote: protocol.PeerPreviewQuote{ID: "mem-a", Version: 3, Body: "Whole note"}}
	read := func(ctx context.Context, d peer.Device, workspace domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
		check(ctx, d, workspace)
		return []protocol.PeerSuggestion{item}, nil
	}
	var chosen string
	resolve := func(ctx context.Context, d peer.Device, workspace domain.WorkspaceID, id string, version int, action string) error {
		check(ctx, d, workspace)
		if id != item.Quote.ID || version != 3 {
			t.Error("choice must name the displayed version")
		}
		chosen = action
		return nil
	}
	for _, tc := range []struct {
		ctx    context.Context
		member domain.MemberID
	}{
		{t.Context(), e.u.ID},
		{context.WithValue(t.Context(), tailnetNodeKey{}, "node"), e.u.ID},
		{context.WithValue(ctx, assistantCallKey{}, true), e.u.ID},
		{domain.WithVia(ctx, "connector"), e.u.ID},
		{ctxFor(connIdentity{member: e.u.ID, device: dev, connector: "connector"}), e.u.ID},
		{ctxFor(connIdentity{member: e.u.ID, device: dev, connectorClient: "client"}), e.u.ID},
		{ctx, e.a.ID},
		{ctxFor(connIdentity{member: e.a.ID, device: dev}), e.a.ID},
		{ctxFor(connIdentity{member: e.v.ID, device: device(e.v.ID)}), e.v.ID},
		{ctxFor(connIdentity{member: e.b.ID, device: device(e.b.ID)}), e.b.ID},
	} {
		if out, err := peerSuggestions(e.srv, tc.ctx, tc.member, list, read); out != nil || err == nil || err.Code != protocol.CodeDenied {
			t.Errorf("read requires an eligible device: %v", err)
		}
		if out, err := peerResolveSuggestion(e.srv, tc.ctx, tc.member, choice("share"), resolve); out != nil || err == nil || err.Code != protocol.CodeDenied {
			t.Errorf("choice requires an eligible device: %v", err)
		}
	}
	if _, err := peerSuggestions(e.srv, ctx, e.u.ID, choice("share"), read); err == nil || err.Code != protocol.CodeInvalidParams {
		t.Errorf("list params: %v", err)
	}
	if _, err := peerResolveSuggestion(e.srv, ctx, e.u.ID, list, resolve); err == nil || err.Code != protocol.CodeInvalidParams {
		t.Errorf("choice params: %v", err)
	}
	if calls != 0 {
		t.Fatal("only authorized requests can reach the store")
	}
	out, err := peerSuggestions(e.srv, ctx, e.u.ID, list, read)
	if err != nil || !reflect.DeepEqual(out, protocol.PeerSuggestionsResult{Suggestions: []protocol.PeerSuggestion{item}}) {
		t.Fatal("expected the exact proposed quote")
	}
	for _, action := range []string{"dismiss", "share"} {
		if _, err := peerResolveSuggestion(e.srv, ctx, e.u.ID, choice(action), resolve); err != nil || chosen != action {
			t.Errorf("choice %s: %v", action, err)
		}
	}
	if calls != 3 {
		t.Fatalf("store calls = %d, want one per request", calls)
	}

	admin := ctxFor(connIdentity{member: e.a.ID, device: device(e.a.ID)})
	for _, failure := range []error{errors.New("synthetic detail"), context.DeadlineExceeded, nil} {
		out, err := peerSuggestions(e.srv, admin, e.a.ID, list, func(_ context.Context, d peer.Device, _ domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
			if d.Member != e.a.ID {
				t.Fatal("admin reads as self")
			}
			result := item
			if failure == nil {
				result.Workspace = e.wsB.ID
			}
			return []protocol.PeerSuggestion{result}, failure
		})
		if out != nil || err == nil || err.Code != protocol.CodeUnavailable || err.Message != "Unavailable" {
			t.Error("expected only Unavailable")
		}
	}
	out, err = peerResolveSuggestion(e.srv, ctx, e.u.ID, choice("share"), func(context.Context, peer.Device, domain.WorkspaceID, string, int, string) error {
		return peer.ErrUnavailable
	})
	if out != nil || err == nil || err.Code != protocol.CodeUnavailable || err.Message != "Unavailable" {
		t.Error("expected only Unavailable for a declined change")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out, err = peerResolveSuggestion(e.srv, cancelCtx, e.u.ID, choice("share"), func(context.Context, peer.Device, domain.WorkspaceID, string, int, string) error {
		cancel()
		return nil
	})
	if out != nil || err == nil || err.Code != protocol.CodeUnavailable {
		t.Error("expected Unavailable on cancellation")
	}
}

func TestPeerSuggestionDiscoveryAndDispatch(t *testing.T) {
	e := newAssistantMemoryEnv(t, true)
	devs, err := e.db.ListDevices(t.Context(), e.member.ID)
	if err != nil || len(devs) == 0 {
		t.Fatalf("devices %v", err)
	}
	device := peer.Device{Member: e.member.ID, ID: devs[0].ID}
	calls := 0
	e.srv.cfg.PeerSuggestions = func(_ context.Context, d peer.Device, ws domain.WorkspaceID) ([]protocol.PeerSuggestion, error) {
		if d != device || ws != e.ws.ID {
			t.Fatal("wrong owner or workspace")
		}
		calls++
		return []protocol.PeerSuggestion{{Workspace: ws, Topic: "review", Quote: protocol.PeerPreviewQuote{ID: "mem-review", Version: 1, Body: "Release notes"}}}, nil
	}
	e.srv.cfg.PeerResolveSuggestion = func(_ context.Context, d peer.Device, ws domain.WorkspaceID, id string, v int, action string) error {
		if d != device || ws != e.ws.ID || id != "mem-review" || v != 1 || action != "dismiss" {
			t.Fatal("wrong suggestion")
		}
		calls++
		return nil
	}
	for _, dev := range []domain.DeviceID{"", "another", device.ID} {
		call := memoryCaller(t, e, device.Member, dev)
		var info protocol.ServerInfoResult
		if er := call(protocol.MethodServerInfo, nil, &info); er != nil || slices.Contains(info.Features, protocol.FeatureAssistantMemoryPeerSuggestion) != (dev == device.ID) {
			t.Fatalf("discovery %q: %v, %v", dev, info.Features, er)
		}
		var result protocol.PeerSuggestionsResult
		p := protocol.PeerSuggestionParams{Workspace: e.ws.ID}
		er := call(protocol.MethodAssistantMemoryPeerSuggestions, p, &result)
		if dev != device.ID {
			if er == nil || len(result.Suggestions) != 0 {
				t.Fatal("expected a signed-in device")
			}
			continue
		}
		if er != nil || len(result.Suggestions) != 1 {
			t.Fatalf("suggestions %+v, %v", result, er)
		}
		p.ID, p.ExpectedVersion, p.Action = "mem-review", 1, "dismiss"
		if er := call(protocol.MethodAssistantMemoryPeerResolveSuggestion, p, nil); er != nil {
			t.Fatal(er)
		}
	}
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}
