package sshd

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type fakeParks struct {
	RunController
	mu    sync.Mutex
	on    bool
	calls []string
}

const (
	fakeParkManifest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fakeParkImage    = "raw image bytes"
)

func (f *fakeParks) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeParks) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeParks) ParksOn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on
}

func (f *fakeParks) ParkStatus(_ context.Context, run domain.RunID) (protocol.RunParksResult, error) {
	f.note("status " + string(run))
	return protocol.RunParksResult{Parked: []protocol.ParkedCheckout{{Checkout: string(run), Manifest: fakeParkManifest, Size: int64(len(fakeParkImage)), Reason: "why", Readable: true}}}, nil
}

func (f *fakeParks) DiscardParks(_ context.Context, run domain.RunID, shown []protocol.ParkRef, actor domain.MemberID) error {
	f.note("discard " + string(run) + " by " + string(actor))
	return f.shown(shown[0])
}

func (f *fakeParks) RetryPark(run domain.RunID) error {
	f.note("retry " + string(run))
	return nil
}

func (f *fakeParks) shown(ref protocol.ParkRef) error {
	if ref.Manifest != fakeParkManifest {
		return &protocol.Error{Code: protocol.CodeConflict, Message: "the parked checkout changed since it was shown"}
	}
	return nil
}

func (f *fakeParks) CheckPark(_ context.Context, run domain.RunID, ref protocol.ParkRef) (protocol.ParkExport, error) {
	f.note("describe " + string(run))
	return protocol.ParkExport{Size: int64(len(fakeParkImage))}, f.shown(ref)
}

func (f *fakeParks) OpenPark(_ context.Context, run domain.RunID, _ protocol.ParkRef) (io.ReadCloser, error) {
	f.note("open " + string(run))
	return io.NopCloser(strings.NewReader(fakeParkImage)), nil
}

// A parked checkout is its session member's alone. Another member whatever
// their role, the member's own Assistant and a connector are refused the
// status, the discard, the retry and the export before the scheduler is
// asked, with one answer that does not say whether anything is parked. The
// member's own calls reach it, a stale manifest is refused, and a server
// that parks nothing serves none of it and does not announce it.
func TestParkedCheckoutIsItsMembersAlone(t *testing.T) {
	t.Parallel()
	parks := &fakeParks{on: true}
	e := newTestEnv(t, func(c *Config) {
		parks.RunController = c.Runs
		c.Runs = parks
	})
	ctx := context.Background()
	_, admin := addMember(t, e, "Ana", domain.RoleSuperAdmin, false)
	_, viewer := addMember(t, e, "Vera", domain.RoleViewer, false)
	run := string(e.run.ID)
	ref := protocol.ParkRef{Checkout: run, Manifest: fakeParkManifest}
	params := map[string]any{
		protocol.MethodRunParks:        protocol.RunIDParams{RunID: run},
		protocol.MethodRunParksRetry:   protocol.RunIDParams{RunID: run},
		protocol.MethodRunParksDiscard: protocol.RunParksDiscardParams{RunID: run, Parked: []protocol.ParkRef{ref}},
	}
	call := func(caller *Local, method string, p any) (json.RawMessage, *protocol.Error) {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return caller.Call(ctx, method, raw)
	}
	others := map[string]*Local{
		"a super admin":         e.srv.Local(admin.ID),
		"a viewer":              e.srv.Local(viewer.ID),
		"the owner's Assistant": e.srv.AssistantLocal(e.member.ID),
		"the owner's connector": e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-1", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}),
	}
	for name, caller := range others {
		for method, p := range params {
			if _, perr := call(caller, method, p); perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("%s by %s = %v; want it denied", method, name, perr)
			}
		}
		if source, _, err := caller.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: ref}); err == nil {
			_ = source.Close()
			t.Fatalf("park export by %s opened", name)
		}
	}
	if made := parks.made(); len(made) != 0 {
		t.Fatalf("the refused calls reached the scheduler: %v", made)
	}

	owner := e.srv.Local(e.member.ID)
	raw, perr := call(owner, protocol.MethodRunParks, params[protocol.MethodRunParks])
	var status protocol.RunParksResult
	if perr != nil || json.Unmarshal(raw, &status) != nil || len(status.Parked) != 1 || status.Parked[0].Manifest != fakeParkManifest {
		t.Fatalf("run.parks by the owner = %s, %v", raw, perr)
	}
	for _, method := range []string{protocol.MethodRunParksRetry, protocol.MethodRunParksDiscard} {
		if raw, perr = call(owner, method, params[method]); perr != nil || string(raw) != `{}` {
			t.Fatalf("%s by the owner = %s, %v", method, raw, perr)
		}
	}
	stale := protocol.ParkRef{Checkout: run, Manifest: strings.Repeat("b", 64)}
	if _, perr = call(owner, protocol.MethodRunParksDiscard, protocol.RunParksDiscardParams{RunID: run, Parked: []protocol.ParkRef{stale}}); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("discard of a park that was not shown = %v; want a conflict", perr)
	}
	if source, _, err := owner.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: stale}); err == nil {
		_ = source.Close()
		t.Fatal("export of a park that was not shown opened")
	}
	source, meta, err := owner.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: ref})
	if err != nil {
		t.Fatalf("park export by the owner: %v", err)
	}
	image, err := io.ReadAll(source)
	_ = source.Close()
	if err != nil || string(image) != fakeParkImage || meta.Size != int64(len(fakeParkImage)) {
		t.Fatalf("park export = %q, %+v, %v", image, meta, err)
	}
	want := []string{"status " + run, "retry " + run, "discard " + run + " by " + string(e.member.ID), "discard " + run + " by " + string(e.member.ID),
		"describe " + run, "describe " + run, "open " + run}
	if made := parks.made(); !slices.Equal(made, want) {
		t.Fatalf("the scheduler saw %v, want %v", made, want)
	}

	features := func() []string {
		t.Helper()
		var info protocol.ServerInfoResult
		infoRaw, infoErr := owner.Call(ctx, protocol.MethodServerInfo, nil)
		if infoErr != nil || json.Unmarshal(infoRaw, &info) != nil {
			t.Fatalf("server.info = %s, %v", infoRaw, infoErr)
		}
		return info.Features
	}
	if !slices.Contains(features(), protocol.FeatureParkedCheckouts) {
		t.Fatalf("server.info lacks %q while the server parks checkouts", protocol.FeatureParkedCheckouts)
	}
	parks.mu.Lock()
	parks.on = false
	parks.mu.Unlock()
	if slices.Contains(features(), protocol.FeatureParkedCheckouts) {
		t.Fatalf("server.info has %q on a server that parks nothing", protocol.FeatureParkedCheckouts)
	}
	for method, p := range params {
		if _, perr = call(owner, method, p); perr == nil || perr.Code != protocol.CodeMethodNotFound {
			t.Fatalf("%s on a server that parks nothing = %v", method, perr)
		}
	}
	if source, _, err = owner.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: ref}); err == nil {
		_ = source.Close()
		t.Fatal("park export opened on a server that parks nothing")
	}
}

// The server always wraps the scheduler in the budget gate. The parked
// checkout controls reach the scheduler through it, with a cost service
// and without one: server.info announces them, the owner's status, retry,
// discard and export go through, and a scheduler that parks nothing
// answers each as not served.
func TestParkedCheckoutControlsPassTheBudgetGate(t *testing.T) {
	t.Parallel()
	gates := map[string]func(*testing.T, *Config){
		"a cost service":  guardWithCosts,
		"no cost service": func(_ *testing.T, c *Config) { c.Runs = GuardRuns(c.Runs, nil, c.Store) },
	}
	for name, gate := range gates {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			parks := &fakeParks{on: true}
			e := newTestEnv(t, func(c *Config) {
				parks.RunController = c.Runs
				c.Runs = parks
				gate(t, c)
			})
			ctx := context.Background()
			owner := e.srv.Local(e.member.ID)
			run := string(e.run.ID)
			ref := protocol.ParkRef{Checkout: run, Manifest: fakeParkManifest}
			params := map[string]any{
				protocol.MethodRunParks:        protocol.RunIDParams{RunID: run},
				protocol.MethodRunParksRetry:   protocol.RunIDParams{RunID: run},
				protocol.MethodRunParksDiscard: protocol.RunParksDiscardParams{RunID: run, Parked: []protocol.ParkRef{ref}},
			}
			call := func(method string) (json.RawMessage, *protocol.Error) {
				t.Helper()
				raw, err := json.Marshal(params[method])
				if err != nil {
					t.Fatal(err)
				}
				return owner.Call(ctx, method, raw)
			}
			announced := func() bool {
				t.Helper()
				var info protocol.ServerInfoResult
				raw, perr := owner.Call(ctx, protocol.MethodServerInfo, nil)
				if perr != nil || json.Unmarshal(raw, &info) != nil {
					t.Fatalf("server.info = %s, %v", raw, perr)
				}
				return slices.Contains(info.Features, protocol.FeatureParkedCheckouts)
			}

			if !announced() {
				t.Fatalf("server.info lacks %q while the scheduler parks checkouts", protocol.FeatureParkedCheckouts)
			}
			raw, perr := call(protocol.MethodRunParks)
			var status protocol.RunParksResult
			if perr != nil || json.Unmarshal(raw, &status) != nil || len(status.Parked) != 1 || status.Parked[0].Manifest != fakeParkManifest {
				t.Fatalf("run.parks = %s, %v", raw, perr)
			}
			for _, method := range []string{protocol.MethodRunParksRetry, protocol.MethodRunParksDiscard} {
				if raw, perr = call(method); perr != nil || string(raw) != `{}` {
					t.Fatalf("%s = %s, %v", method, raw, perr)
				}
			}
			source, meta, err := owner.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: ref})
			if err != nil {
				t.Fatalf("park export: %v", err)
			}
			image, err := io.ReadAll(source)
			_ = source.Close()
			if err != nil || string(image) != fakeParkImage || meta.Size != int64(len(fakeParkImage)) {
				t.Fatalf("park export = %q, %+v, %v", image, meta, err)
			}
			want := []string{"status " + run, "retry " + run, "discard " + run + " by " + string(e.member.ID), "describe " + run, "open " + run}
			if made := parks.made(); !slices.Equal(made, want) {
				t.Fatalf("the scheduler saw %v, want %v", made, want)
			}

			parks.mu.Lock()
			parks.on = false
			parks.mu.Unlock()
			if announced() {
				t.Fatalf("server.info has %q on a server that parks nothing", protocol.FeatureParkedCheckouts)
			}
			for method := range params {
				if _, perr = call(method); perr == nil || perr.Code != protocol.CodeMethodNotFound {
					t.Fatalf("%s on a server that parks nothing = %v", method, perr)
				}
			}
			if source, _, err = owner.ParkExport(ctx, protocol.ParkExportRequest{RunID: run, ParkRef: ref}); err == nil {
				_ = source.Close()
				t.Fatal("park export opened on a server that parks nothing")
			}
			if made := parks.made(); !slices.Equal(made, want) {
				t.Fatalf("the refused calls reached the scheduler: %v", made)
			}
		})
	}
}

// A scheduler with no parked checkout controls stays one behind the budget
// gate.
func TestBudgetGateAddsNoParkedCheckoutControls(t *testing.T) {
	t.Parallel()
	e := costEnv(t)
	if e.srv.parkControls() != nil {
		t.Fatal("the budget gate serves parked checkout controls its scheduler lacks")
	}
	if _, perr := e.srv.Local(e.member.ID).Call(context.Background(), protocol.MethodRunParks, json.RawMessage(`{"run_id":"`+string(e.run.ID)+`"}`)); perr == nil || perr.Code != protocol.CodeMethodNotFound {
		t.Fatalf("run.parks with a scheduler that has no park controls = %v", perr)
	}
}
