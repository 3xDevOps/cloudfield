package sshd

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runrepo"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestCarriedRepoResultsReachNoOutsider: run.git.push, run.pr.create and
// run.pr.merge answer with the carried session's git output and its pull
// request's title only after the use of the session's login, which the
// tree's owner shares with no outsider: each outsider is refused before the
// session's checkout is reached, and the refusal carries none of it.
func TestCarriedRepoResultsReachNoOutsider(t *testing.T) {
	fixture, expected := newNativeRepoFixture(t)
	var mu sync.Mutex
	var execs []string
	fixture.native = runrepo.New(func(ctx context.Context, id runtime.ID, argv []string, dir string) (int, string, string, error) {
		mu.Lock()
		execs = append(execs, strings.Join(argv, " "))
		mu.Unlock()
		if slices.Contains(argv, "push") {
			return 0, "", "", nil
		}
		if slices.Contains(argv, "gh") {
			return 0, `[{"number":7,"html_url":"https://github.com/acme/app/pull/7","state":"open","title":"quokkapr","draft":false,"merged_at":null,` +
				`"base":{"ref":"main","repo":{"full_name":"acme/app"}},"head":{"ref":"main","sha":"` + expected.Head + `","repo":{"full_name":"acme/app"}}}]`, "", nil
		}
		return repoLocalExec(ctx, id, argv, dir)
	})
	c := newLiftEnv(t)
	c.srv.cfg.Services.RunRepo = fixture
	run := c.run.ID
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	outsiders := carryOutsiders(t, c, run)
	target := protocol.RunPRTarget{Repository: "acme/app", BaseBranch: "main", HeadRepository: "acme/app", HeadBranch: "main"}
	calls := map[string]any{
		protocol.MethodRunGitPush:  protocol.RunGitPushParams{RunID: string(run), Expected: expected, Target: protocol.RunGitPushTarget{Remote: "origin", Repository: "https://github.com/acme/app.git", HeadBranch: "main"}},
		protocol.MethodRunPRCreate: protocol.RunPRCreateParams{RunID: string(run), Expected: expected, Target: target, Title: "a title", Body: "a body"},
		protocol.MethodRunPRMerge:  protocol.RunPRMergeParams{RunID: string(run), Method: "squash", ExpectedHead: expected.Head, Repository: "acme/app", Number: 7},
	}
	for method, params := range calls {
		for who, member := range outsiders {
			out, perr := c.srv.dispatch(t.Context(), member, method, repoParams(t, params))
			if perr == nil || perr.Code != protocol.CodeDenied {
				t.Errorf("%s calls %s = %s %v, want CodeDenied", who, method, out, perr)
				continue
			}
			if strings.Contains(perr.Message+string(perr.Data), "quokka") {
				t.Errorf("%s's refused %s reads the session's text: %v", who, method, perr)
			}
		}
	}
	mu.Lock()
	reached := slices.Clone(execs)
	mu.Unlock()
	if len(reached) != 0 {
		t.Fatalf("an outsider's call reached the session's checkout: %v", reached)
	}
	for method, params := range calls {
		res, perr := c.srv.dispatch(t.Context(), c.member.ID, method, repoParams(t, params))
		mu.Lock()
		n := len(execs)
		execs = nil
		mu.Unlock()
		if n == 0 {
			t.Errorf("the owner's %s never reached the session's checkout (%v, %+v): fix its params", method, perr, res)
		}
	}
}
