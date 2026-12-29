package carry_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// TestAnOutsideAgentReadsACarriedSessionsGitEventsAsItsBranch: an agent
// outside a carried session's tree reads, in the session's branch and
// diff events, a branch only as Branch reads it, no changed path, and the
// line in place of its head commit's subject and its diff's errors; in
// its usage-limit event the line; in an overlap or a sync conflict no
// path of it. People and the owner's own agents read every event as
// written.
func TestAnOutsideAgentReadsACarriedSessionsGitEventsAsItsBranch(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root, peer := f.run(t, f.owner.ID), f.run(t, f.other.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	for _, source := range []domain.BranchSource{domain.BranchByAgent, domain.BranchLaunch} {
		if err := f.db.SetRunBranch(ctx, root.ID, "cloudfield/ibex-login", source); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			who    string
			reads  *carry.Reads
			hidden bool
		}{
			{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), true},
			{"another member's session", f.svc.Reads(carry.Viewer{Member: f.other.ID, Run: peer.ID}), true},
			{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), false},
			{"another member", f.svc.Reads(carry.Person(f.other.ID)), false},
		} {
			want := func(where, got, text, hidden string) {
				t.Helper()
				w := text
				if c.hidden {
					w = hidden
				}
				if got != w {
					t.Errorf("%s reads %s of a %q branch as %q, want %q", c.who, where, source, got, w)
				}
			}
			branch := "cloudfield/ibex-login"
			if c.hidden && source != domain.BranchLaunch {
				branch = ""
			}
			read := func(p events.Payload) events.Payload {
				return c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: p}).Payload
			}
			moved := read(events.GitBranchPayload{Branch: "cloudfield/ibex-login", Commit: "abc123"}).(events.GitBranchPayload)
			want("git.branch", moved.Branch, "cloudfield/ibex-login", branch)
			renamed := read(events.GitBranchRenamedPayload{From: "cloudfield/ibex-draft", To: "cloudfield/ibex-login"}).(events.GitBranchRenamedPayload)
			want("the old name of git.branch.renamed", renamed.From, "cloudfield/ibex-draft", "")
			want("the new name of git.branch.renamed", renamed.To, "cloudfield/ibex-login", branch)
			diff := read(events.RunDiffPayload{Files: []events.FileDiffStat{{Path: "ibex/login.go", Additions: 3}}, HeadSubject: "ibex subject",
				LeftOut:    []events.DiffLeftOut{{Path: "ibex.bin", Size: 9}},
				NotCurrent: &events.DiffNotCurrent{Error: "git: ibex/login.go", Reported: "ibex reported"}}).(events.RunDiffPayload)
			paths := fmt.Sprint(diff.Files, diff.LeftOut)
			want("run.diff's paths", paths, "[{ibex/login.go 3 0 }] [{ibex.bin 9}]", "[] []")
			if diff.Files == nil {
				t.Errorf("%s reads run.diff with no list of files", c.who)
			}
			want("run.diff's head subject", diff.HeadSubject, "ibex subject", line)
			want("run.diff's error", diff.NotCurrent.Error, "git: ibex/login.go", line)
			want("run.diff's reported error", diff.NotCurrent.Reported, "ibex reported", line)
			limit := read(events.RunUsageLimitPayload{Message: "ibex limit"}).(events.RunUsageLimitPayload)
			want("run.usage_limit", limit.Message, "ibex limit", line)
			conflict := read(events.SyncConflictPayload{RunID: root.ID, Files: []string{"ibex/login.go"}}).(events.SyncConflictPayload)
			want("sync.conflict", fmt.Sprint(conflict.Files), "[ibex/login.go]", "[]")
			overlap := c.reads.Event(ctx, events.Event{RunID: peer.ID, Payload: events.OverlapPayload{FileCount: 1,
				With: []events.OverlapPeer{{RunID: root.ID, Files: []string{"ibex/login.go"}, FileCount: 1}}}}).Payload.(events.OverlapPayload)
			want("run.overlap of another session", fmt.Sprint(overlap), "{[{"+string(root.ID)+" [ibex/login.go] 1}] 1}", "{[] 0}")
		}
	}
}

// TestAnOutsideAgentReadsACarriedSessionsAgentEventsWithNoIdItChose: an
// agent outside a carried session's tree reads its agent events with the
// line as their detail, a server id for their tool use id, the same for a
// call and its result, no harness session id and only a harness's own tool
// name, and its usage-limit event with no session id. People and the
// owner's own agents read them as written.
func TestAnOutsideAgentReadsACarriedSessionsAgentEventsWithNoIdItChose(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	root := f.run(t, f.owner.ID)
	if _, err := f.db.AdoptCarriedTrees(ctx, f.owner.ID, []domain.RunID{root.ID}, "dev-test", f.now); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	written := []events.AgentEventPayload{
		{Kind: events.AgentToolCall, Tool: "mcp__ibex__lookup", ToolUseID: "ibex-call", Detail: "ibex detail"},
		{Kind: events.AgentToolResult, ToolUseID: "ibex-call"},
		{Kind: events.AgentToolCall, Tool: "Bash", ToolUseID: "ibex-other", Detail: "ibex ls"},
		{Kind: events.AgentToolCall, Tool: "execute", Verb: "Running", Detail: "ibex run"},
		{Kind: events.AgentSession, HarnessSessionID: "ibex-session"},
	}
	for _, c := range []struct {
		who    string
		reads  *carry.Reads
		hidden bool
	}{
		{"another member's Assistant", f.svc.Reads(carry.Viewer{Member: f.other.ID}), true},
		{"the owner's Assistant", f.svc.Reads(carry.Viewer{Member: f.owner.ID}), false},
		{"another member", f.svc.Reads(carry.Person(f.other.ID)), false},
	} {
		var got []events.AgentEventPayload
		for _, p := range written {
			got = append(got, c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: p}).Payload.(events.AgentEventPayload))
		}
		limit := c.reads.Event(ctx, events.Event{RunID: root.ID, Payload: events.RunUsageLimitPayload{Message: "ibex limit", SessionID: "ibex-session"}}).
			Payload.(events.RunUsageLimitPayload)
		if !c.hidden {
			if fmt.Sprint(got) != fmt.Sprint(written) || limit.SessionID != "ibex-session" {
				t.Errorf("%s reads %+v and %+v, want them as written", c.who, got, limit)
			}
			continue
		}
		if strings.Contains(fmt.Sprint(got, limit), "ibex") || got[0].ToolUseID == "" || got[0].ToolUseID != got[1].ToolUseID ||
			got[0].ToolUseID == got[2].ToolUseID || got[0].Tool != "" || got[0].Detail != line || got[2].Tool != "Bash" ||
			got[3].Tool != "execute" || got[3].Verb != "Running" || got[4].HarnessSessionID != "" || got[0].Kind != events.AgentToolCall {
			t.Errorf("%s reads %+v and %+v", c.who, got, limit)
		}
	}
}

// eventReadsSessionText names each event payload type Reads.Event reads
// for an agent, with what it reads.
var eventReadsSessionText = map[string]string{
	"TimelinePayload":         "a report: Line; a note AgentNamed marks: Text",
	"RunStatusPayload":        "Reason",
	"RunSleepPayload":         "ConversationError",
	"RunTitlePayload":         "Title",
	"RunInputPayload":         "Inputs",
	"AgentEventPayload":       "agentEvent",
	"AssistantNoticePayload":  "Name and Line",
	"RunUsageLimitPayload":    "the agent's message: Text; no session id",
	"RunModelPayload":         "no model",
	"RunEffortPayload":        "no effort",
	"GitBranchPayload":        "sessionBranch",
	"GitBranchRenamedPayload": "Branch and sessionBranch",
	"RunDiffPayload":          "diffRead",
	"OverlapPayload":          "ScopedTo the sessions whose text the reader reads",
	"SyncConflictPayload":     "the paths: left out",
}

// eventNoSessionText names every other event payload type, with why it
// holds no text a session wrote.
var eventNoSessionText = map[string]string{}

func init() {
	for reason, types := range map[string][]string{
		"ids, states, flags, times or counts only": {
			"RunDeletedPayload", "WorkspaceDeletedPayload", "RunProtectedPayload", "RunChildrenPayload", "RunControllerPayload",
			"RunArchivedPayload", "RunOutcomeSeenPayload", "RunFinishOpenedPayload", "RunReviewPayload", "RunCostPayload",
			"PresencePayload", "TypingPayload", "EvidencePacketPayload", "RunWaitChangedPayload", "WatchChangedPayload",
			"AssistantCardsPayload", "WorkspaceAccessPayload", "MemberAccessPayload", "RunPRPayload",
			"RunResumeWaitingPayload", "RoomMentionPayload",
		},
		"names the message, question or side question and its state; never its text": {
			"CoordMessagePayload", "CoordMessageAckedPayload", "RoomMessagePayload", "RunQuestionPayload", "RunSideQuestionPayload",
		},
		"a setting of the session, its account or its sandbox, and the server's own errors": {
			"RunModePayload", "RunRetentionPayload", "RunAccountPayload",
		},
		"members, the server and workspaces; names no session's text": {
			"MemberDevicePayload", "MemberChangedPayload", "MemberMergedPayload", "BudgetPayload", "ServerUpdatePayload",
			"WorkspaceIconChangedPayload",
		},
		"team memory, which a carried session cannot write (RefuseMemory); never the note's text": {"MemoryChangePayload"},
	} {
		for _, name := range types {
			eventNoSessionText[name] = reason
		}
	}
}

// TestEveryEventPayloadSaysHowItReadsCarriedText: every event payload type
// either is read through Reads.Event or says why it holds no text a
// session wrote, never both.
func TestEveryEventPayloadSaysHowItReadsCarriedText(t *testing.T) {
	payloads := eventPayloadTypes(t)
	for name := range payloads {
		_, reads := eventReadsSessionText[name]
		_, none := eventNoSessionText[name]
		switch {
		case reads && none:
			t.Errorf("%s is in both eventReadsSessionText and eventNoSessionText", name)
		case !reads && !none:
			t.Errorf("%s is in neither eventReadsSessionText nor eventNoSessionText: read it in Reads.Event, or say why it holds no text a session wrote", name)
		}
	}
	for _, listed := range []map[string]string{eventReadsSessionText, eventNoSessionText} {
		for name := range listed {
			if _, ok := payloads[name]; !ok {
				t.Errorf("%s is listed but package events declares no such payload", name)
			}
		}
	}
}

// eventPayloadTypes is the name of every type package events gives an
// EventType method.
func eventPayloadTypes(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "events", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "EventType" || fn.Recv == nil || len(fn.Recv.List) != 1 {
				continue
			}
			if id, ok := fn.Recv.List[0].Type.(*ast.Ident); ok {
				out[id.Name] = path
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("found no event payload types")
	}
	return out
}
