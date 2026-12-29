package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// With assistant-sandbox and assistant-memory both on, a conversation at
// server or person uses the memory tools through the member's own tool
// socket: the first write lands active at the conversation's level, a read
// entry you wrote can be retired and keeps your reason, remember saves, a
// rule request waits for Save rule, and none of them asks with a card. The
// flush turn before New conversation writes at the level it reads at:
// active until it reads a teammate's entry, then kept apart at team.
func TestMemoryToolsWithTheSandboxOn(t *testing.T) {
	for _, level := range []contextlevel.Level{contextlevel.Server, contextlevel.Person} {
		t.Run(level.String(), func(t *testing.T) {
			w := newFlushWorld(t, true, true)
			ctx := t.Context()
			configure := w.configure
			w.configure = func(c *Config) {
				configure(c)
				c.MemoryStore, c.Contexts = StoreMemory{DB: w.db}, w.db
				c.Levels = &contextlevel.Resolver{Trees: w.db, Logins: w.db,
					Holder:  func(domain.RunID) domain.MemberID { return "" },
					Reaches: func(context.Context, domain.MemberID, domain.WorkspaceID) (bool, error) { return true, nil }}
			}
			ref := contextlevel.Ref{Member: w.member, Kind: contextlevel.KindConversation}
			next := contextlevel.Ref{Member: w.member, Kind: contextlevel.KindConversation, Generation: 1}
			// At person, the test opens each conversation's context before
			// the service does.
			open := func(r contextlevel.Ref) {
				t.Helper()
				if level != contextlevel.Person {
					return
				}
				if err := w.db.Open(ctx, r, contextlevel.Seen{Level: contextlevel.Person, Method: "start"}); err != nil {
					t.Fatal(err)
				}
			}
			open(ref)
			ws := &domain.Workspace{Name: "shop"}
			if err := w.db.CreateWorkspace(ctx, ws); err != nil {
				t.Fatal(err)
			}
			if err := w.db.GrantWorkspace(ctx, ws.ID, w.member, ""); err != nil {
				t.Fatal(err)
			}
			mine, err := w.db.PutMemoryEntry(ctx, w.member, memstore.Write{Kind: memstore.KindLesson, Slug: "mine", Body: "squash before merging",
				Reason: "the team agreed", ReasonBy: memstore.ByPerson, WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, State: memstore.StateActive})
			if err != nil {
				t.Fatal(err)
			}
			team, err := w.db.PutMemoryEntry(ctx, w.member, memstore.Write{Kind: memstore.KindLesson, Slug: "team", Body: "deploy on fridays",
				WrittenBy: memstore.ByAssistant, SourceKind: memstore.SourceMessage, Trust: memstore.LevelTeam, State: memstore.StateQuarantined})
			if err == nil {
				_, err = w.db.KeepQuarantined(ctx, w.member, team.ID, team.Version, "")
			}
			if err != nil {
				t.Fatal(err)
			}

			const words = "prefer table output. ask me about database migrations first."
			var write protocol.AssistantMyMemoryWriteResult
			var rule protocol.PresentResult
			var saved protocol.PreferenceResult
			var turnErrs []error
			var ruleErr error
			var ruleAt contextlevel.State
			onRequest := w.host.onRequest
			w.host.onRequest = func(method string, params json.RawMessage) {
				switch {
				case method != acp.AgentMethodSessionPrompt || !strings.Contains(string(params), words):
				case turnErrs == nil:
					turnErrs = []error{
						w.call(protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "prefer rebasing"}, &write),
						w.call(protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/mine.md"}, nil),
						w.call(protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/mine.md", Reason: "outdated"}, nil),
						w.call(protocol.MethodAssistantRemember, protocol.AssistantRememberParams{Text: "prefer table output"}, &saved),
					}
				default:
					if ruleAt, ruleErr = w.db.Current(ctx, next); ruleErr != nil {
						break
					}
					ruleErr = w.call(protocol.MethodAssistantPresent, map[string]any{"v": 1, "kind": "rule", "key": "k1", "subject": map[string]string{"workspace": string(ws.ID)},
						"body": map[string]any{"words": "ask me about database migrations first", "scope": map[string]string{"workspace": string(ws.ID)},
							"predicate": map[string]any{"path_glob": []string{"**/migrations/**"}}}}, &rule)
				}
				onRequest(method, params)
			}
			var flushed [2]protocol.AssistantMyMemoryWriteResult
			var flushErrs []error
			w.onFlush = func() {
				flushErrs = []error{
					w.call(protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/before.md", Kind: "lesson", Body: "rebase first"}, &flushed[0]),
					w.call(protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/team.md"}, nil),
					w.call(protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/after.md", Kind: "lesson", Body: "deploy on fridays"}, &flushed[1]),
				}
			}
			w.start()
			w.until(w.prompt(words, "k1").ID, protocol.AssistantQueueDone)

			for i, err := range turnErrs {
				if err != nil {
					t.Fatalf("call %d of the member's turn: %v", i, err)
				}
			}
			if len(turnErrs) == 0 {
				t.Fatal("the member's turn made no calls")
			}
			trust := protocol.ContextLevel(level.String())
			got := func(id string) memstore.Entry {
				t.Helper()
				e, getErr := w.db.GetMemoryEntry(ctx, w.member, id, memstore.AudiencePage)
				if getErr != nil {
					t.Fatal(getErr)
				}
				return e
			}
			if e := got(write.ID); e.State != memstore.StateActive || e.Trust != trust {
				t.Errorf("write: state %s trust %s; want active at %s", e.State, e.Trust, trust)
			}
			if e := got(mine.ID); e.State != memstore.StateRetired || e.Reason != "the team agreed" || e.ReasonBy != memstore.ByPerson {
				t.Errorf("retire of the read entry you wrote: state %s reason %q by %q; want retired with your reason", e.State, e.Reason, e.ReasonBy)
			}
			if saved.Preference.Text != "prefer table output" {
				t.Errorf("remember saved %+v", saved)
			}
			// Each reply of the memory tools holds server text.
			if st, curErr := w.db.Current(ctx, ref); curErr != nil || st.Level != contextlevel.Server {
				t.Fatalf("after the member's turn the conversation is at %+v, %v; want server", st, curErr)
			}

			w.reset()
			for i, err := range flushErrs {
				if err != nil {
					t.Fatalf("call %d of the flush turn: %v", i, err)
				}
			}
			if w.flushes() != 1 || len(flushErrs) == 0 {
				t.Fatalf("flush prompts %d, calls %d; want one flush that made its calls", w.flushes(), len(flushErrs))
			}
			if e := got(flushed[0].ID); e.State != memstore.StateActive || e.Trust != protocol.ContextLevelServer {
				t.Errorf("flush write before the read: state %s trust %s; want active at server", e.State, e.Trust)
			}
			if e := got(flushed[1].ID); e.State != memstore.StateQuarantined || e.Trust != protocol.ContextLevelTeam {
				t.Errorf("flush write after reading a teammate's entry: state %s trust %s; want quarantined at team", e.State, e.Trust)
			}
			if n := w.notices(); len(n) != 0 {
				t.Errorf("notices after a flush that worked = %q", n)
			}

			open(next)
			w.until(w.prompt(words, "k2").ID, protocol.AssistantQueueDone)
			if ruleAt.Level != level {
				t.Fatalf("the new conversation is at %+v before the rule request; want %s", ruleAt, level)
			}
			if ruleErr != nil || rule.State != protocol.PresentParked {
				t.Errorf("rule request = %+v, %v; want parked for Save rule", rule, ruleErr)
			}
		})
	}
}
