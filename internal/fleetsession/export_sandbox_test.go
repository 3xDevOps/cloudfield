package fleetsession

import (
	"errors"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
)

func TestWorkerDraftExportOnlyReadsAQuiescedTerminal(t *testing.T) {
	const terminal = "terminal-0123456789abcdef0123456789abcdef"
	h := newExportHouse(t)
	ctx, l := h.on(teamA, firstOfA)
	for _, kind := range []ExportKind{ExportLive, ExportParked, ExportQuiesced} {
		_, err := h.export(ctx, teamA+"-"+terminal, request(terminal, 1, l.Epoch, kind))
		if !errors.Is(err, ErrExportRefused) {
			t.Fatalf("accepted export kind %d", kind)
		}
	}
	state, err := os.Open(h.e.disks[teamA+"-run-1"])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	req := request(terminal, 1, l.Epoch, ExportFrozen)
	held := hostvm.Exported{Held: hostvm.Held{Instance: "editor", Booted: true, Wake: 1, State: state}}
	if _, err = h.x.read(l, req, held); !errors.Is(err, ErrExportRefused) {
		t.Fatal("unfrozen draft")
	}
	held.Frozen = true
	held.Checkouts = []string{"run-1"}
	if _, err = h.x.read(l, req, held); !errors.Is(err, ErrExportRefused) {
		t.Fatal("draft with a checkout")
	}
	held.Checkouts = nil
	for _, kind := range []ExportKind{ExportFrozen, ExportStopped} {
		req.Kind, held.Stopped, held.Frozen = kind, kind == ExportStopped, kind == ExportFrozen
		if _, err = state.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		got, readErr := h.x.read(l, req, held)
		if readErr != nil || got.StateName != "draft" || got.StateTarget != "/draft" || got.Checkout != nil || got.Inventory.Wake != 1 || got.Inventory.Stopped != held.Stopped {
			t.Fatalf("incorrect draft export: %v", readErr)
		}
	}
}
