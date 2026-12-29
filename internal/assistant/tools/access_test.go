package tools

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// testRead is a read only accessTiers lists, for the tests.
const testRead = "test.read"

var testReadShape = secretscreen.Shape{Fields: []string{"title", "items[].name", "notes"}}

func withTestRead(t *testing.T) {
	t.Helper()
	t.Cleanup(AccessMethodForTest(testRead, false, testReadShape))
}

// allowReads lets every call of accessTiers through, as a turn the member
// started does.
func allowReads(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }

// serveServer serves s on a new tool socket and returns its path.
func serveServer(t *testing.T, s *Server) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return sock
}

// TestNewReadsAreNotFoundWhileAccessIsOff: with assistant-access off, a
// method only accessTiers lists answers as one the socket does not serve,
// through the raw socket, and the allowed methods leave it out.
func TestNewReadsAreNotFoundWhileAccessIsOff(t *testing.T) {
	withTestRead(t)
	fc := &fakeCaller{}
	off := serveServer(t, &Server{Caller: fc, Member: "m1"})
	err := coordtransport.Call(t.Context(), off, testRead, struct{}{}, nil)
	if rpcCode(t, err) != protocol.CodeMethodNotFound || strings.Contains(err.Error(), "allowed methods: "+testRead) || strings.Contains(err.Error(), ", "+testRead) {
		t.Fatalf("%s with access off = %v, want method not found, not listed", testRead, err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("caller reached with access off: %v", got)
	}
	on := serveServer(t, &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads})
	if err := coordtransport.Call(t.Context(), on, testRead, struct{}{}, nil); err != nil {
		t.Fatalf("%s with access on = %v", testRead, err)
	}
	if got := fc.called(); !slices.Equal(got, []string{testRead}) {
		t.Fatalf("calls with access on = %v, want %s", got, testRead)
	}
}

// TestAccessMethodsAreTiered: a method is in tiers or accessTiers, never
// both; a confirmed or reversible one outlasts its card; an op that calls
// a method only accessTiers lists is behind the option, so the bridge never
// lists a tool that fails while it is off.
func TestAccessMethodsAreTiered(t *testing.T) {
	for method, tier := range accessTiers {
		if _, ok := tiers[method]; ok {
			t.Errorf("%s is in both tiers and accessTiers", method)
		}
		if tier == tierConfirmed && !slices.Contains(coordtransport.ConfirmedMethods, method) {
			t.Errorf("%s is confirmed, but a call of it gives up before the member decides its card: add it to coordtransport.ConfirmedMethods", method)
		}
	}
	for method, tier := range tiers {
		if tier == tierReversible && !slices.Contains(coordtransport.ConfirmedMethods, method) && !slices.Contains(coordtransport.MarkedMethods, method) {
			t.Errorf("%s is reversible, so a marked conversation shows its card, but a call of it gives up before the member decides: add it to coordtransport.MarkedMethods", method)
		}
	}
	for _, o := range ops.Ops {
		if o.Tier == ops.TierNone {
			continue
		}
		reads := slices.ContainsFunc(o.Methods, func(m string) bool { _, ok := accessTiers[m]; return ok })
		if reads && !o.Access {
			t.Errorf("%s calls a method behind assistant-access but is listed while it is off", o.Name)
		}
	}
}

// A confirmed method with no summary is refused before any card is raised
// and before it runs.
func TestConfirmedMethodWithoutASummaryNeverRuns(t *testing.T) {
	t.Cleanup(AccessMethodForTest("test.unsummarized", true, secretscreen.Shape{Fields: []string{"ok"}}))
	fc := &fakeCaller{}
	confirmed := false
	s := &Server{Caller: fc, Member: "m1", Access: true, AdmitRead: allowReads,
		Confirm: func(context.Context, protocol.AssistantConfirmation) error { confirmed = true; return nil }}
	_, perr := call(t, s, "test.unsummarized", struct{}{})
	if perr == nil || perr.Code != protocol.CodeInternal || confirmed || slices.Contains(fc.called(), "test.unsummarized") {
		t.Fatalf("call with no summary = %v, card raised %v, calls %v; want refused before it runs", perr, confirmed, fc.called())
	}
}
