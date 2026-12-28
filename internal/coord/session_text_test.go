package coord

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestEverySocketMethodSaysHowItReadsCarriedText: each method the run
// socket serves reads a carried session's text for its caller in exactly
// one way, and the socket serves no method that does not say how.
func TestEverySocketMethodSaysHowItReadsCarriedText(t *testing.T) {
	for method, text := range socketMethods {
		ways := 0
		for _, set := range []bool{text.project != nil, text.reads != "", text.none != ""} {
			if set {
				ways++
			}
		}
		if ways != 1 {
			t.Errorf("%s reads a carried session's text in %d ways, want exactly one: project, reads or none", method, ways)
		}
	}
	h := newHarness(t, 1)
	listed := socketMethods[protocol.MethodRunTerminal]
	delete(socketMethods, protocol.MethodRunTerminal)
	t.Cleanup(func() { socketMethods[protocol.MethodRunTerminal] = listed })
	resp := h.svc.handleParsed(t.Context(), h.run(0), protocol.Request{Method: protocol.MethodRunTerminal}, protocol.Response{})
	if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
		t.Fatalf("run.terminal, once socketMethods does not list it = %+v, want method not found", resp.Error)
	}
}

// listedChild is a ChildService whose only subsession is child.
type listedChild struct {
	familyOf
	child protocol.Child
}

func (l listedChild) HandleAgent(_ context.Context, _ domain.RunID, method string, _ json.RawMessage) (any, error) {
	switch method {
	case protocol.MethodChildStart:
		return protocol.ChildReceipt{Child: l.child, Next: "wait for its report"}, nil
	case protocol.MethodChildCancel:
		return l.child, nil
	}
	return protocol.ChildListResult{Children: []protocol.Child{l.child}}, nil
}

// TestADetachedCarriedChildReadsAsTheLineToItsParent: a subsession
// detached from its parent is a tree of its own, so once carried its
// parent reads the line in place of its report and its error, and no
// branch its agent named, in child.list, child.start and child.cancel
// over the socket; the purpose the parent wrote reads as written.
func TestADetachedCarriedChildReadsAsTheLineToItsParent(t *testing.T) {
	h := newHarness(t, 2)
	ctx := t.Context()
	parent, child := h.run(0), h.run(1)
	h.svc.cfg.CarriedReads = carry.NewService(h.db, &carrytest.Marks{}, nil)
	const reason = domain.BlockedReasonPrefix + "quokka tests fail"
	if _, err := h.db.UpdateRunStatus(ctx, child, domain.RunNeedsAttention, reason, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetRunBranch(ctx, child, "cloudfield/quokka-tests", domain.BranchByAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.AdoptCarriedTrees(ctx, h.runs[1].MemberID, []domain.RunID{child}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the detached subsession's tree: %v", err)
	}
	h.svc.cfg.Children = listedChild{familyOf: familyOf{parent, child}, child: protocol.Child{
		RunID: string(child), ParentRunID: string(parent), RootRunID: string(child), Purpose: "run the tests", Detached: true,
		Branch: "cloudfield/quokka-tests", Error: reason, Report: &protocol.ChildReport{Outcome: "failure", Summary: "quokka summary"},
	}}
	h.start()
	if _, err := h.svc.Provision(ctx, parent, nil); err != nil {
		t.Fatal(err)
	}
	client := h.dial(t, parent)
	check := func(method string, c protocol.Child) {
		t.Helper()
		if c.Report == nil || c.Report.Summary != carry.HiddenLineNoName || !c.Report.SummaryRedacted ||
			c.Error != carry.HiddenLineNoName || !c.ErrorRedacted || c.Branch != "" || !c.BranchRedacted {
			t.Errorf("the parent reads the detached carried subsession in %s as %+v (report %+v), want the line in its report and error and no branch",
				method, c, c.Report)
		}
		if c.Purpose != "run the tests" || c.PurposeRedacted {
			t.Errorf("the parent reads the purpose it wrote in %s as %q, want it as written", method, c.Purpose)
		}
	}
	var list protocol.ChildListResult
	if err := client.Call(protocol.MethodChildList, nil, &list); err != nil || len(list.Children) != 1 {
		t.Fatalf("child.list = %+v, %v", list, err)
	}
	check(protocol.MethodChildList, list.Children[0])
	var receipt protocol.ChildReceipt
	if err := client.Call(protocol.MethodChildStart, protocol.ChildStartParams{}, &receipt); err != nil {
		t.Fatalf("child.start: %v", err)
	}
	check(protocol.MethodChildStart, receipt.Child)
	var cancelled protocol.Child
	if err := client.Call(protocol.MethodChildCancel, protocol.ChildRunParams{RunID: string(child)}, &cancelled); err != nil {
		t.Fatalf("child.cancel: %v", err)
	}
	check(protocol.MethodChildCancel, cancelled)
}
