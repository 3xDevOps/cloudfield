package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const keptSession = "dd6af2e5-4b03-4b80-88cf-53a2b8b4cb54"

// movedOut makes an open run of agent with a recorded conversation and no
// sandbox, as a subsession a handoff moved out is, and the guest of the
// VM it was beside, quiesced.
func movedOut(t *testing.T, agent string, opts ...func(*Config)) (e *testEnv, vms *fakeHelperVMs, run *domain.Run, entry *supervised) {
	t.Helper()
	e, _, vms = newHelperEnv(t, opts...)
	run = &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Mode: domain.LaunchACP, Status: domain.RunRunning, Harness: agent, Permission: domain.PermissionIsolated}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunAgentSession(t.Context(), run.ID, keptSession); err != nil {
		t.Fatal(err)
	}
	run, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	vms.guest.mu.Lock()
	vms.guest.quiesced = true
	vms.guest.conversation = []sentFile{
		{".claude/projects/-workspace/" + keptSession + ".jsonl", "first "},
		{"", "second"},
		{".claude/file-history/" + keptSession + "/a", ""},
	}
	vms.guest.mu.Unlock()
	return e, vms, run, &supervised{runID: run.ID, workspaceID: e.ws.ID}
}

func keptFiles(t *testing.T, e *testEnv, run domain.RunID) map[string]string {
	t.Helper()
	root := filepath.Join(e.sched.keptConversationDir(run), keptFilesDir)
	got := map[string]string{}
	err := filepath.WalkDir(root, func(at string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Errorf("kept file %s has mode %v, want a regular file with 0600", at, info.Mode())
		}
		data, err := os.ReadFile(at)
		rel, _ := filepath.Rel(root, at)
		got[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return got
}

// The files of a moved subsession's conversation are read from its layer
// with the agent's patterns for that conversation and kept beneath a
// directory named by the run alone, and a second read takes the place of
// the first.
func TestAMovedSubsessionsConversationIsKept(t *testing.T) {
	t.Parallel()
	e, vms, run, entry := movedOut(t, "claude")
	e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})

	vms.guest.mu.Lock()
	asked := vms.guest.asked
	vms.guest.mu.Unlock()
	patterns := []string{".claude/projects/*/" + keptSession + ".jsonl", ".claude/projects/*/" + keptSession, ".claude/file-history/" + keptSession}
	if !slices.Equal(asked, patterns) {
		t.Fatalf("patterns asked of the guest = %v, want %v", asked, patterns)
	}
	want := map[string]string{".claude/projects/-workspace/" + keptSession + ".jsonl": "first second", ".claude/file-history/" + keptSession + "/a": ""}
	if got := keptFiles(t, e, run.ID); len(got) != len(want) || got[".claude/projects/-workspace/"+keptSession+".jsonl"] != "first second" {
		t.Fatalf("kept files = %v, want %v", got, want)
	}
	if dir, root := e.sched.keptConversationDir(run.ID), filepath.Join(e.cfg.StateDir, keptConversationsDirName, string(run.ID)); dir != root {
		t.Fatalf("kept directory = %s, want %s", dir, root)
	}
	if info, err := os.Stat(e.sched.keptConversationDir(run.ID)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("kept directory = %v, %v; want mode 0700", info, err)
	}
	if !e.sched.conversationKept(run, keptSession) {
		t.Fatal("the conversation does not read as kept for the run's home, account and login")
	}

	vms.guest.mu.Lock()
	vms.guest.conversation = []sentFile{{".claude/projects/-workspace/" + keptSession + ".jsonl", "later"}}
	vms.guest.mu.Unlock()
	e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})
	if got := keptFiles(t, e, run.ID); len(got) != 1 || got[".claude/projects/-workspace/"+keptSession+".jsonl"] != "later" {
		t.Fatalf("kept files after a second read = %v, want only what it sent", got)
	}
}

// Nothing is kept, and the conversation does not read as kept, when the
// read fails, sends what the host does not take, or is not for an agent
// whose conversation is files.
func TestAConversationThatCannotBeReadIsNotKept(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 1<<20)
	over := make([]sentFile, 0, guest.MaxConversationBytes>>20+1)
	for i := range cap(over) {
		name := ""
		if i == 0 {
			name = ".claude/projects/-workspace/" + keptSession + ".jsonl"
		}
		over = append(over, sentFile{name, big})
	}
	for name, c := range map[string]struct {
		agent string
		sends []sentFile
		fails error
		reads bool
	}{
		"a guest without the call":        {agent: "claude", fails: status.Error(codes.Unimplemented, "unknown method ReadHelperConversation"), reads: true},
		"a path above the directory":      {agent: "claude", sends: []sentFile{{"../" + keptSession + ".jsonl", "x"}}, reads: true},
		"an absolute path":                {agent: "claude", sends: []sentFile{{"/etc/" + keptSession + ".jsonl", "x"}}, reads: true},
		"a path that is not clean":        {agent: "claude", sends: []sentFile{{".claude/./a", "x"}}, reads: true},
		"data before a path":              {agent: "claude", sends: []sentFile{{"", "x"}}, reads: true},
		"the same file twice":             {agent: "claude", sends: []sentFile{{".claude/a", "x"}, {".claude/a", "y"}}, reads: true},
		"more bytes than a conversation":  {agent: "claude", sends: over, reads: true},
		"no file":                         {agent: "claude", sends: []sentFile{}, reads: true},
		"an agent that keeps a database":  {agent: "opencode"},
		"an agent Cloudfield cannot name": {agent: "fake"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, vms, run, entry := movedOut(t, c.agent)
			vms.guest.mu.Lock()
			if c.sends != nil {
				vms.guest.conversation = c.sends
			}
			if c.fails != nil {
				vms.guest.fail = func(call string, _ int) error {
					if call == "read" {
						return c.fails
					}
					return nil
				}
			}
			vms.guest.mu.Unlock()
			e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})
			if got := slices.Contains(vms.guest.made(), "read"); got != c.reads {
				t.Fatalf("the guest was asked for the files: %v, want %v", got, c.reads)
			}
			if _, err := os.Stat(e.sched.keptConversationDir(run.ID)); !os.IsNotExist(err) || e.sched.conversationKept(run, keptSession) {
				t.Fatalf("kept directory after the read: %v; want none, and the conversation not kept", err)
			}
		})
	}
}

// Kept files go into the home of the run's own sandbox, and the start
// reads as having them, only when all of them were written there and the
// run is on the home, account, login and conversation they were kept for.
// Otherwise they are removed and nothing says the sandbox has them.
func TestKeptFilesGoOnlyIntoTheSandboxTheyWereKeptFor(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change  func(e *testEnv, vms *fakeHelperVMs, run *domain.Run, entry *supervised)
		written bool
		asked   bool
	}{
		"the same home, account and login": {change: func(*testEnv, *fakeHelperVMs, *domain.Run, *supervised) {}, written: true, asked: true},
		"another account":                  {change: func(_ *testEnv, _ *fakeHelperVMs, run *domain.Run, _ *supervised) { run.AccountMemberID = "mem-other" }},
		"another login":                    {change: func(_ *testEnv, _ *fakeHelperVMs, run *domain.Run, _ *supervised) { run.AccountLogin = "lgn-other" }},
		"another home":                     {change: func(_ *testEnv, _ *fakeHelperVMs, run *domain.Run, _ *supervised) { run.HomeMemberID = "mem-other" }},
		"another conversation": {change: func(_ *testEnv, _ *fakeHelperVMs, run *domain.Run, _ *supervised) {
			run.HarnessSessionID = "01a10f44-babd-7b33-acc2-f76b86997d09"
		}},
		"a sandbox beside a session": {change: func(_ *testEnv, _ *fakeHelperVMs, _ *domain.Run, entry *supervised) {
			entry.helper = &helperSandbox{host: "run-host"}
		}},
		"a server that places no subsession": {change: func(e *testEnv, _ *fakeHelperVMs, _ *domain.Run, _ *supervised) { e.sched.cfg.PlaceHelpers = false }},
		"a file the home held already": {change: func(_ *testEnv, vms *fakeHelperVMs, _ *domain.Run, _ *supervised) {
			vms.guest.held = []string{".claude/projects/-workspace/" + keptSession + ".jsonl"}
		}, asked: true},
		"a guest without the call": {change: func(_ *testEnv, vms *fakeHelperVMs, _ *domain.Run, _ *supervised) {
			vms.guest.fail = func(call string, _ int) error {
				if call == "write" {
					return status.Error(codes.Unimplemented, "unknown method WriteHomeFiles")
				}
				return nil
			}
		}, asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, vms, run, entry := movedOut(t, "claude")
			e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})
			if !e.sched.conversationKept(run, keptSession) {
				t.Fatal("the conversation was not kept")
			}
			vms.guest.mu.Lock()
			c.change(e, vms, run, entry)
			vms.guest.mu.Unlock()

			got := e.sched.returnConversation(t.Context(), entry, run, "/home/dev")
			if got != c.written {
				t.Fatalf("the start reads as having the conversation's files: %v, want %v", got, c.written)
			}
			if asked := slices.Contains(vms.guest.made(), "write"); asked != c.asked {
				t.Fatalf("the guest was asked to write: %v, want %v", asked, c.asked)
			}
			vms.guest.mu.Lock()
			wrote := vms.guest.wrote
			vms.guest.mu.Unlock()
			file := "/home/dev/.claude/projects/-workspace/" + keptSession + ".jsonl"
			if c.written && (len(wrote) != 2 || wrote[file] != "first second") {
				t.Fatalf("written beneath the home = %v, want the two kept files", wrote)
			}
			_, err := os.Stat(e.sched.keptConversationDir(run.ID))
			if kept := err == nil; kept != c.written {
				t.Fatalf("kept directory after the start: %v; want it there only until the start that wrote it is recorded", err)
			}
		})
	}
}

// Kept files go when their run's record does, and the sweep removes those
// of a run that is no more once they are an hour old.
func TestKeptFilesGoWithTheirRun(t *testing.T) {
	t.Parallel()
	e, vms, run, entry := movedOut(t, "claude")
	e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})
	gone := e.sched.keptConversationDir("run-gone")
	fresh := e.sched.keptConversationDir("run-fresh")
	for _, dir := range []string{gone, fresh} {
		if err := os.MkdirAll(filepath.Join(dir, keptFilesDir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ended := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Mode: domain.LaunchACP, Status: domain.RunRunning, Harness: "claude", Permission: domain.PermissionIsolated}
	if err := e.db.CreateRun(t.Context(), ended); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := e.db.UpdateRunStatus(t.Context(), ended.ID, domain.RunFailed, "", "", nil, &now); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunSandboxReleased(t.Context(), run.ID, now); err != nil {
		t.Fatal(err)
	}
	over := e.sched.keptConversationDir(ended.ID)
	if err := os.MkdirAll(filepath.Join(over, keptFilesDir), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * scratchOrphanAge)
	for _, dir := range []string{gone, over, e.sched.keptConversationDir(run.ID)} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.sched.sweepScratch(t.Context())
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("the files of a run that is no more after the sweep: %v, want them removed", err)
	}
	if _, err := os.Stat(over); !os.IsNotExist(err) {
		t.Fatalf("the files of a session that ended after the sweep: %v, want them removed", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("files less than an hour old after the sweep: %v, want them kept", err)
	}
	if !e.sched.conversationKept(run, keptSession) {
		t.Fatal("the sweep removed the files of an open session that waits for its next sandbox")
	}
	e.sched.removeSidecar(run.ID)
	if _, err := os.Stat(e.sched.keptConversationDir(run.ID)); !os.IsNotExist(err) {
		t.Fatalf("kept files after the run's record went: %v, want them removed", err)
	}
}

// liveOnly is a bus that takes no event from a caller whose context is
// done, as one with an event log does.
type liveOnly struct{ events.Bus }

func (b liveOnly) Publish(ctx context.Context, e events.Event) (events.Event, error) {
	if err := ctx.Err(); err != nil {
		return events.Event{}, err
	}
	return b.Bus.Publish(ctx, e)
}

// noNoteYet fails if sub got a timeline note on run that holds what.
func (e *testEnv) noNoteYet(t *testing.T, sub events.Subscription, run domain.RunID, what string) {
	t.Helper()
	const last = "the last note so far"
	e.sched.publishAgentNote(t.Context(), e.ws.ID, run, "", last)
	for {
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.TimelinePayload)
			if !ok || ev.RunID != run || p.Kind != events.TimelineNote {
				continue
			}
			if strings.Contains(p.Message, what) {
				t.Fatalf("the timeline of %s says %q, want no such note", run, p.Message)
			}
			if p.Message == last {
				return
			}
		case <-time.After(waitTimeout):
			t.Fatalf("no timeline note for %s", run)
		}
	}
}

// A read that fails says so on the run after its own limit has passed,
// and so does a subsession whose record cannot be read, when its agent
// names a conversation's files.
func TestAConversationThatIsNotKeptSaysWhy(t *testing.T) {
	t.Parallel()
	e, vms, run, entry := movedOut(t, "claude", func(cfg *Config) {
		cfg.Bus, cfg.conversationCopy = liveOnly{cfg.Bus}, 50*time.Millisecond
	})
	vms.guest.mu.Lock()
	vms.guest.hang = func(call string, _ int) bool { return call == "read" }
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)
	e.sched.keepConversation(t.Context(), entry, vms.guest, guest.HelperRef{Run: string(run.ID)})
	if note := agentNote(t, sub, run.ID, "was not kept for its next sandbox"); !strings.Contains(note, "deadline exceeded") {
		t.Fatalf("the timeline says %q, want the read's own error", note)
	}
	e.sched.keepConversation(t.Context(), &supervised{runID: "run-none", workspaceID: e.ws.ID, harness: "claude"}, vms.guest, guest.HelperRef{Run: "run-none"})
	if note := agentNote(t, sub, "run-none", "was not kept for its next sandbox"); !strings.Contains(note, "not found") {
		t.Fatalf("the timeline says %q, want the lookup's own error", note)
	}
	e.sched.keepConversation(t.Context(), &supervised{runID: "run-other", workspaceID: e.ws.ID, harness: "copilot"}, vms.guest, guest.HelperRef{Run: "run-other"})
	e.noNoteYet(t, sub, "run-other", "was not kept for its next sandbox")
}

// movedClaude launches a session and a subsession beside it, both Isolated
// on the stand-in Claude Code, and moves the subsession out once its turn
// ended, with one file of its conversation in its layer. An agent asked
// for a new conversation after that opens "second".
func movedClaude(t *testing.T, opts ...func(*Config)) (e *testEnv, rt *acpRuntime, vms *fakeHelperVMs, child domain.RunID, conversation, file string) {
	t.Helper()
	e, rt, vms = newHelperEnv(t, append([]func(*Config){withMockClaude, func(cfg *Config) { cfg.Egress = fakeEgress{} }}, opts...)...)
	recovered(e.sched)
	isolated := domain.LaunchOptions{Permission: domain.PermissionIsolated}
	parent, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "lead the work", "claude", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, parent.ID)
	isolated.HelperHost = parent.ID
	launched, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, isolated)
	if err != nil {
		t.Fatal(err)
	}
	child = launched.ID
	e.opened(t, child)
	waitItems(t, e.sched, child, "the subsession's turn", turnEnded("end_turn", 1))
	conversation = e.sched.acp.session(child).SessionID()
	file = ".claude/projects/-workspace/" + conversation + ".jsonl"
	parksCommit(vms)
	vms.guest.mu.Lock()
	vms.guest.conversation = []sentFile{{file, "first "}, {"", "second"}}
	vms.guest.mu.Unlock()
	if err = e.sched.MoveHelperOut(t.Context(), child); err != nil {
		t.Fatalf("MoveHelperOut: %v", err)
	}
	e.keptFor(t, child, conversation, file)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	return e, rt, vms, child, conversation, file
}

// keptFor fails unless run records conversation with its one file kept.
func (e *testEnv) keptFor(t *testing.T, run domain.RunID, conversation, file string) {
	t.Helper()
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil || row.HarnessSessionID != conversation || !e.sched.conversationKept(row, conversation) {
		t.Fatalf("the subsession records conversation %q, %v, kept files %v; want %s with its files kept", row.HarnessSessionID, err, keptFiles(t, e, run), conversation)
	}
	if got := keptFiles(t, e, run); len(got) != 1 || got[file] != "first second" {
		t.Fatalf("kept files = %v, want the one the guest sent", got)
	}
}

// opensIn waits for run's agent to hold conversation want in a sandbox of
// its own with nothing kept any more, and fails unless the run records it
// and anew agents in all were asked for a new conversation.
func (e *testEnv) opensIn(t *testing.T, rt *acpRuntime, run domain.RunID, want string, anew int) {
	t.Helper()
	waitFor(t, "the conversation in the subsession's own sandbox", func() bool {
		sess := e.sched.acp.session(run)
		_, statErr := os.Stat(e.sched.keptConversationDir(run))
		return sess != nil && sess.SessionID() == want && os.IsNotExist(statErr)
	})
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != want || startedAnew(rt) != anew {
		t.Fatalf("the subsession records conversation %q, %v, and %d agents were asked for a new one; want %s and %d", row.HarnessSessionID, err, startedAnew(rt), want, anew)
	}
}

// wroteKept fails unless the guest's last write put the kept file beneath
// the home of run's own sandbox.
func (e *testEnv) wroteKept(t *testing.T, vms *fakeHelperVMs, run domain.RunID, file string) {
	t.Helper()
	vms.guest.mu.Lock()
	wrote := vms.guest.wrote
	vms.guest.mu.Unlock()
	home := e.rt.byName(string(run)).spec.Env["HOME"]
	if len(wrote) != 1 || home == "" || wrote[home+"/"+file] != "first second" {
		t.Fatalf("written beneath the home %s = %v, want the kept file with its bytes", home, wrote)
	}
}

// A subsession a handoff moves out of its session's VM goes on with its
// conversation in the sandbox started for it next: the release keeps the
// conversation's files and the id the run records, the start writes the
// files into the new sandbox's home before any agent runs there, and the
// agent restores that conversation. A start that cannot write them says
// why and starts a new conversation.
func TestAMovedSubsessionGoesOnWithItsConversation(t *testing.T) {
	t.Parallel()
	for name, written := range map[string]bool{"the files are written": true, "the write fails": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, child, conversation, file := movedClaude(t)
			anew, agents := startedAnew(rt), len(rt.all())
			atWrite := new(atomic.Int64)
			atWrite.Store(-1)
			vms.guest.mu.Lock()
			vms.guest.fail = func(call string, _ int) error {
				if call != "write" {
					return nil
				}
				atWrite.Store(int64(len(rt.all())))
				if !written {
					return errors.New("fake guest: no room in the home")
				}
				return nil
			}
			vms.guest.mu.Unlock()
			sub := e.subscribe(t)
			if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err != nil {
				t.Fatalf("the start after the move: %v", err)
			}
			if got := int(atWrite.Load()); got != agents {
				t.Fatalf("%d agent processes had started when the files were written, want the %d of before the start", got, agents)
			}
			if written {
				e.opensIn(t, rt, child, conversation, anew)
				e.wroteKept(t, vms, child, file)
				return
			}
			if note := agentNote(t, sub, child, "was not brought into its new sandbox"); !strings.Contains(note, "no room in the home") {
				t.Fatalf("the timeline says %q, want the guest's own error", note)
			}
			e.opensIn(t, rt, child, "second", anew+1)
		})
	}
}

// The kept files outlast a start that fails after its agent opened the
// conversation: the next start writes them again and the agent goes on
// with the conversation the run records.
func TestAStartThatFailsAfterTheOpenKeepsTheConversationsFiles(t *testing.T) {
	t.Parallel()
	var git *watchFailGit
	e, rt, vms, child, conversation, file := movedClaude(t, func(cfg *Config) {
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
	})
	anew := startedAnew(rt)
	git.fail.Store(true)
	if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err == nil || !strings.Contains(err.Error(), "diff watch") {
		t.Fatalf("the start whose diff watch does not start = %v, want that failure", err)
	}
	e.keptFor(t, child, conversation, file)
	git.fail.Store(false)
	if err := e.sched.Resume(t.Context(), child, e.member.ID); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	e.opensIn(t, rt, child, conversation, anew)
	e.wroteKept(t, vms, child, file)
	if writes := len(slices.DeleteFunc(vms.guest.made(), func(call string) bool { return call != "write" })); writes != 2 {
		t.Fatalf("the guest was asked to write %d times, want once by each start", writes)
	}
}

// A write the guest does not answer ends at its own limit, well inside the
// start's: the start goes on with a new conversation and says why.
func TestAWriteThatIsNotAnsweredDoesNotHoldTheStart(t *testing.T) {
	t.Parallel()
	e, rt, vms, child, _, _ := movedClaude(t)
	anew := startedAnew(rt)
	// Set once the move's own read is over: no call reads it meanwhile.
	e.sched.cfg.conversationCopy = 50 * time.Millisecond
	vms.guest.mu.Lock()
	vms.guest.hang = func(call string, _ int) bool { return call == "write" }
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)
	if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err != nil {
		t.Fatalf("the start after the move: %v", err)
	}
	if note := agentNote(t, sub, child, "was not brought into its new sandbox"); !strings.Contains(note, "deadline exceeded") {
		t.Fatalf("the timeline says %q, want the write's own error", note)
	}
	e.opensIn(t, rt, child, "second", anew+1)
}

// A start that is stopped while the files are written leaves them kept,
// with no note: the next start writes them.
func TestAStartStoppedDuringTheWriteKeepsTheConversationsFiles(t *testing.T) {
	t.Parallel()
	e, rt, vms, child, conversation, file := movedClaude(t)
	anew := startedAnew(rt)
	stopped := new(atomic.Bool)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call != "write" || !stopped.CompareAndSwap(false, true) {
			return nil
		}
		e.sched.mu.Lock()
		stop := e.sched.runs[child].startStop
		e.sched.mu.Unlock()
		stop(errStartStopped)
		return status.FromContextError(context.Canceled).Err()
	}
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)
	if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err == nil {
		t.Fatal("a start stopped during the write went on")
	}
	e.keptFor(t, child, conversation, file)
	e.noNoteYet(t, sub, child, "was not brought into its new sandbox")
	if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	e.opensIn(t, rt, child, conversation, anew)
	e.wroteKept(t, vms, child, file)
}

// A server that starts and takes up the subsession's own running sandbox
// removes the files kept of its conversation, which that sandbox has. One
// that undoes a start whose agent had not started leaves them, and the
// next start writes them.
func TestARestartKeepsTheConversationsFilesOnlyForAStartItUndoes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		starting *startIntent
		kept     bool
	}{
		"the start was recorded as done": {},
		"the start's agent had started":  {starting: &startIntent{Step: protocol.SandboxStepConversation, Agent: true}},
		"the start had started no agent": {starting: &startIntent{Step: protocol.SandboxStepStart}, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, child, conversation, _ := movedClaude(t)
			anew := startedAnew(rt)
			dir, saved := e.sched.keptConversationDir(child), t.TempDir()
			if err := os.CopyFS(saved, os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			if err := e.sched.WakeRun(t.Context(), child, e.member.ID); err != nil {
				t.Fatalf("the start after the move: %v", err)
			}
			e.opensIn(t, rt, child, conversation, anew)
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			// The server stopped with the files still kept.
			if err := os.CopyFS(dir, os.DirFS(saved)); err != nil {
				t.Fatal(err)
			}
			sc, err := e.sched.readSidecar(child)
			if err != nil {
				t.Fatal(err)
			}
			sc.Starting = c.starting
			if err = e.sched.writeSidecar(sc); err != nil {
				t.Fatal(err)
			}
			next := e.startNextACP(t)
			waitFor(t, "the subsession to be taken up", func() bool {
				next.mu.Lock()
				defer next.mu.Unlock()
				return next.runs[child] != nil
			})
			if _, err = os.Stat(dir); (err == nil) != c.kept {
				t.Fatalf("kept directory after the restart: %v; want it kept %v", err, c.kept)
			}
			if !c.kept {
				return
			}
			if err = next.Resume(t.Context(), child, e.member.ID); err != nil {
				t.Fatalf("the start after the restart: %v", err)
			}
			waitFor(t, "the conversation in the sandbox started after the restart", func() bool {
				sess := next.acp.session(child)
				_, statErr := os.Stat(dir)
				return sess != nil && sess.SessionID() == conversation && os.IsNotExist(statErr)
			})
			if writes := len(slices.DeleteFunc(vms.guest.made(), func(call string) bool { return call != "write" })); writes != 2 || startedAnew(rt) != anew {
				t.Fatalf("the guest was asked to write %d times and %d agents for a new conversation, want a write by each start and %d", writes, startedAnew(rt), anew)
			}
		})
	}
}
