package sshd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// seedFinishedSessions puts sessions finished sessions with kids ended
// subsessions each in the store and in git's repository. A lead's branch
// holds the commits of its first subsession, main and then the lead's branch
// hold what the next two changed, and so on in turn; the last subsession of
// every tenth session is merged nowhere, and those are returned.
func seedFinishedSessions(t *testing.T, e *testEnv, git *gitengine.Engine, sessions, kids int) (leads []*domain.Run, unmerged map[string]bool) {
	t.Helper()
	repo, err := git.InitWorkspaceRepo(t.Context(), e.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	var in strings.Builder
	marks := 0
	commit := func(branch string, from, merge int, files ...string) int {
		marks++
		message := fmt.Sprintf("change %d", marks)
		fmt.Fprintf(&in, "commit refs/heads/%s\nmark :%d\ncommitter T <t@example.invalid> %d +0000\ndata %d\n%s\n", branch, marks, 1700000000+marks, len(message), message)
		if from > 0 {
			fmt.Fprintf(&in, "from :%d\n", from)
		}
		if merge > 0 {
			fmt.Fprintf(&in, "merge :%d\n", merge)
		}
		for _, file := range files {
			fmt.Fprintf(&in, "M 100644 inline %s\ndata %d\n%s\n", file, len(file), file)
		}
		in.WriteString("\n")
		return marks
	}
	type kid struct {
		branch string
		tip    int
	}
	type lead struct {
		branch     string
		start, tip int
		kids       []kid
	}
	fork := commit("main", 0, 0, "README.md")
	main := fork
	planned := make([]lead, sessions)
	for i := range planned {
		l := lead{branch: fmt.Sprintf("cloudfield/lead-%d", i)}
		work := fmt.Sprintf("lead/%d.txt", i)
		l.start = commit(l.branch, fork, 0, work)
		l.tip = l.start
		for j := range kids {
			k := kid{branch: fmt.Sprintf("cloudfield/kid-%d-%d", i, j)}
			file := fmt.Sprintf("kid/%d/%d.txt", i, j)
			k.tip = commit(k.branch, l.start, 0, file)
			switch {
			case i%10 == 0 && j == kids-1:
			case j%3 == 0:
				l.tip = commit(l.branch, l.tip, k.tip, file)
			case j%3 == 1:
				main = commit("main", main, 0, work, file)
			default:
				l.tip = commit(l.branch, l.tip, 0, file)
			}
			l.kids = append(l.kids, k)
		}
		planned[i] = l
	}
	exported := filepath.Join(t.TempDir(), "marks")
	cmd := exec.CommandContext(t.Context(), "git", "-C", repo, "fast-import", "--quiet", "--export-marks="+exported)
	cmd.Stdin, cmd.Env = strings.NewReader(in.String()), workspaceImportGitEnv()
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("git fast-import: %v: %s", runErr, out)
	}
	raw, err := os.ReadFile(exported)
	if err != nil {
		t.Fatal(err)
	}
	commits := make([]string, marks+1)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var mark int
		var sha string
		if _, err = fmt.Sscanf(line, ":%d %s", &mark, &sha); err != nil {
			t.Fatalf("mark %q: %v", line, err)
		}
		commits[mark] = sha
	}

	unmerged = map[string]bool{}
	for i, l := range planned {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: l.branch, Title: fmt.Sprintf("lead-%d", i), Harness: "claude", Mode: domain.LaunchTUI,
			Status: domain.RunCompleted, Branch: l.branch, BaseBranch: "main", BaseCommit: commits[fork], LastCommit: commits[l.tip], LastCommitAt: time.Now()}
		if err = e.db.CreateRun(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if _, _, err = e.db.SetRunReview(t.Context(), r.ID, domain.ReviewReady, ""); err != nil {
			t.Fatal(err)
		}
		for j, k := range l.kids {
			child := endedSubsession(t, e, r, fmt.Sprintf("kid-%d-%d", i, j), commits[k.tip], func(c *domain.Run) { c.BaseCommit = commits[l.start] })
			if i%10 == 0 && j == kids-1 {
				unmerged[string(child.ID)] = true
			}
		}
		leads = append(leads, r)
	}
	return leads, unmerged
}

// TestCloseCheckOfManyFinishedSessions reads real commits. It logs how long
// each check takes; CLOSE_CHECK_TIMING=100x4 sets the sessions and the
// subsessions of each, and then a check may leave some work unread in time.
func TestCloseCheckOfManyFinishedSessions(t *testing.T) {
	sessions, kids := 3, 4
	timing := os.Getenv("CLOSE_CHECK_TIMING")
	if timing != "" {
		if _, err := fmt.Sscanf(timing, "%dx%d", &sessions, &kids); err != nil {
			t.Fatalf("CLOSE_CHECK_TIMING=%q: %v", timing, err)
		}
	}
	root := t.TempDir()
	engine := func() *gitengine.Engine {
		git, err := gitengine.New(gitengine.Config{ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts")})
		if err != nil {
			t.Fatal(err)
		}
		return git
	}
	git := engine()
	e := newTestEnv(t, func(c *Config) { c.Git = git })
	leads, unmerged := seedFinishedSessions(t, e, git, sessions, kids)
	// A new engine remembers nothing, as after a restart.
	restart := func() {
		if err := git.Close(); err != nil {
			t.Fatal(err)
		}
		git = engine()
		e.srv.cfg.Git = git
	}
	t.Cleanup(func() { _ = git.Close() })
	report := func(what string, took time.Duration, warnings []protocol.CloseWarning, want map[string]bool) {
		t.Helper()
		warned, wrong := 0, 0
		for _, w := range warnings {
			if w.Kind == protocol.CloseWarningUnmergedWork && w.Subsession != "" {
				warned++
				if !want[w.Subsession] {
					wrong++
				}
			}
		}
		t.Logf("%s: %s, %d subsessions with an unmerged_work warning, %d of them merged", what, took.Round(time.Millisecond), warned, wrong)
		if timing == "" && (wrong > 0 || warned != len(want)) {
			t.Errorf("%s: %d warned and %d of them merged, want the %d that are merged nowhere", what, warned, wrong, len(want))
		}
	}

	for _, pass := range []string{"cold", "warm", "warm again"} {
		started := time.Now()
		rows := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})
		took := time.Since(started)
		var warnings []protocol.CloseWarning
		for _, row := range rows {
			if row.Error != nil {
				t.Fatalf("%s: %+v", row.RunID, row.Error)
			}
			warnings = append(warnings, row.Warnings...)
		}
		if len(rows) != sessions {
			t.Fatalf("run.review_finished lists %d sessions, want %d", len(rows), sessions)
		}
		report("run.review_finished "+pass, took, warnings, unmerged)
	}

	restart()
	leads = leads[:min(len(leads), protocol.MaxCloseCheckRuns)]
	p := protocol.RunCloseCheckParams{}
	want := map[string]bool{}
	for _, lead := range leads {
		p.RunIDs = append(p.RunIDs, string(lead.ID))
		children, err := e.db.CloseDependents(t.Context(), lead.ID, time.Now(), false)
		if err != nil {
			t.Fatal(err)
		}
		for _, child := range children.Children {
			if unmerged[string(child)] {
				want[string(child)] = true
			}
		}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, pass := range []string{"cold", "warm"} {
		started := time.Now()
		res, perr := e.srv.runCloseCheck(t.Context(), e.member.ID, raw)
		took := time.Since(started)
		if perr != nil {
			t.Fatal(perr)
		}
		var warnings []protocol.CloseWarning
		for _, check := range res.(protocol.RunCloseCheckResult).Runs {
			if check.Error != nil {
				t.Fatalf("%s: %+v", check.RunID, check.Error)
			}
			warnings = append(warnings, check.Warnings...)
		}
		report(fmt.Sprintf("run.close_check of %d %s", len(leads), pass), took, warnings, want)
	}
}
