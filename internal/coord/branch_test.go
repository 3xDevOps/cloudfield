package coord

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type fakeNamer struct {
	mu     sync.Mutex
	named  []string
	refuse *protocol.Error
}

func (f *fakeNamer) NameBranch(_ context.Context, run domain.RunID, name string, source domain.BranchSource) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.named = append(f.named, string(run)+" "+name+" "+string(source))
	if f.refuse != nil {
		return "", f.refuse
	}
	return "cloudfield/" + name, nil
}

// run.branch.name names the socket's own session's branch, as its agent's,
// and answers with the full name or the refusal's reason.
func TestRunBranchNameNamesTheSocketsSession(t *testing.T) {
	namer := &fakeNamer{}
	h := newHarness(t, 2, func(c *Config) { c.Branches = namer })
	h.start()
	run := h.run(1)
	if _, err := h.svc.Provision(context.Background(), run, nil); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	client := h.dial(t, run)
	var got protocol.RunBranchNameResult
	if err := client.Call(protocol.MethodRunBranchName, protocol.RunBranchNameParams{Name: "fix-login"}, &got); err != nil {
		t.Fatalf("run.branch.name: %v", err)
	}
	if got.Branch != "cloudfield/fix-login" {
		t.Fatalf("branch = %q, want cloudfield/fix-login", got.Branch)
	}

	const refusal = "Cannot rename cloudfield/fix-login because the agent already named it. Keep the name and describe the change in the pull request title."
	namer.mu.Lock()
	namer.refuse = &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal}
	namer.mu.Unlock()
	err := client.Call(protocol.MethodRunBranchName, protocol.RunBranchNameParams{Name: "other"}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState ||
		perr.Message != "run.branch.name: "+refusal {
		t.Fatalf("refused run.branch.name = %v", err)
	}
	namer.mu.Lock()
	defer namer.mu.Unlock()
	if want := []string{string(run) + " fix-login agent", string(run) + " other agent"}; len(namer.named) != 2 || namer.named[0] != want[0] || namer.named[1] != want[1] {
		t.Fatalf("named %q, want %q", namer.named, want)
	}
}
