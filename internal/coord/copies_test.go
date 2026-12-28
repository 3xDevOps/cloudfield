package coord

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type fakeCopies struct {
	can   bool
	added []protocol.RunCopyAddParams
}

func (f *fakeCopies) CanCopy(context.Context, domain.RunID) bool { return f.can }

func (f *fakeCopies) AddCopy(_ context.Context, _ domain.RunID, p protocol.RunCopyAddParams) (protocol.RunCopy, error) {
	f.added = append(f.added, p)
	if p.Name == "taken" {
		return protocol.RunCopy{}, &protocol.Error{Code: protocol.CodeConflict, Message: `copy "taken" exists`}
	}
	return protocol.RunCopy{Name: p.Name, Path: "/workspace-copies/" + p.Name, Branch: p.Branch}, nil
}

func (f *fakeCopies) ListCopies(context.Context, domain.RunID) (protocol.RunCopyListResult, error) {
	return protocol.RunCopyListResult{Copies: []protocol.RunCopy{{Name: "a"}}}, nil
}

func (f *fakeCopies) RemoveCopy(_ context.Context, _ domain.RunID, p protocol.RunCopyRemoveParams) (protocol.RunCopyRemoveResult, error) {
	return protocol.RunCopyRemoveResult{Kept: []protocol.RunCopyKept{{Branch: p.Name, Ref: "refs/heads/" + p.Name}}}, nil
}

// Status lists run.copy only while the session's sandbox can make copies,
// and the socket's run.copy.* reach its own session's, with a refusal in
// the method's words.
func TestRunCopyServesTheSocketsSession(t *testing.T) {
	copies := &fakeCopies{}
	h := newHarness(t, 2, func(c *Config) { c.Copies = copies })
	h.start()
	run := h.run(1)
	if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	client := h.dial(t, run)
	listed := func() bool {
		var status protocol.CoordStatusResult
		if err := client.Call(protocol.MethodCoordStatus, nil, &status); err != nil {
			t.Fatal(err)
		}
		return slices.Contains(status.Capabilities, protocol.CapabilityRunCopy)
	}
	if listed() {
		t.Fatal("status lists run.copy for a sandbox that cannot copy")
	}
	copies.can = true
	if !listed() {
		t.Fatal("status does not list run.copy for a sandbox that can copy")
	}
	var added protocol.RunCopy
	if err := client.Call(protocol.MethodRunCopyAdd, protocol.RunCopyAddParams{Name: "review", Branch: "fix-review"}, &added); err != nil {
		t.Fatal(err)
	}
	if added.Path != "/workspace-copies/review" || added.Branch != "fix-review" {
		t.Fatalf("run.copy.add = %+v", added)
	}
	var perr *protocol.Error
	if err := client.Call(protocol.MethodRunCopyAdd, protocol.RunCopyAddParams{Name: "taken"}, nil); !errors.As(err, &perr) ||
		perr.Code != protocol.CodeConflict || perr.Message != `run.copy.add: copy "taken" exists` {
		t.Fatalf("refused run.copy.add = %v", err)
	}
	var list protocol.RunCopyListResult
	var removed protocol.RunCopyRemoveResult
	if err := client.Call(protocol.MethodRunCopyList, nil, &list); err != nil || len(list.Copies) != 1 {
		t.Fatalf("run.copy.list = %+v, %v", list, err)
	}
	if err := client.Call(protocol.MethodRunCopyRemove, protocol.RunCopyRemoveParams{Name: "review"}, &removed); err != nil || len(removed.Kept) != 1 {
		t.Fatalf("run.copy.remove = %+v, %v", removed, err)
	}
}
