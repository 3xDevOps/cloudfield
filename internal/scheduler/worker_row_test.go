package scheduler

import (
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
)

// A session whose row names a worker, or says that no machine holds its
// VM, is given no sandbox by this server, which has no sessions on
// workers switched on: the start is refused before the runtime is asked.
func TestASessionOnWorkersGetsNoSandboxOfThisServer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	creates := func() int {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.seq
	}
	before := creates()
	for _, machine := range []string{"worker-a", "workers:none"} {
		run := &domain.Run{ID: "run-0000000001", Machine: machine}
		_, err := e.sched.startRunContainer(t.Context(), nil, run, nil, nil, harness.Profile{}, nil, nil, nil)
		if err == nil || !strings.Contains(err.Error(), machine) {
			t.Fatalf("start of a session on %q: %v; want a refusal that names the machine", machine, err)
		}
	}
	if made := creates() - before; made != 0 {
		t.Fatalf("the runtime made %d sandboxes for sessions on workers; want none", made)
	}
}
