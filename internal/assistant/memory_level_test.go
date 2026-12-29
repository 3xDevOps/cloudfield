package assistant

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// countedContexts records each Lower of the contexts it keeps; hold, when
// set, runs before each Lower lands.
type countedContexts struct {
	contextlevel.Store
	mu      sync.Mutex
	lowered []contextlevel.Seen
	hold    func(contextlevel.Seen)
}

func (c *countedContexts) Lower(ctx context.Context, r contextlevel.Ref, s contextlevel.Seen) (contextlevel.State, error) {
	c.mu.Lock()
	c.lowered = append(c.lowered, s)
	hold := c.hold
	c.mu.Unlock()
	if hold != nil {
		hold(s)
	}
	return c.Store.Lower(ctx, r, s)
}

// levelSocket serves mc's memory and present tools on a tool socket. With
// start set, the socket keeps its conversation's context in the fixture's
// database, opened at start; without it the socket keeps none. asked
// records each call the socket asked the member about with a card, which
// it refuses.
type levelSocket struct {
	path     string
	ref      contextlevel.Ref
	contexts *countedContexts
	asked    *askedCards
}

type askedCards struct {
	mu      sync.Mutex
	methods []string
}

func (a *askedCards) confirm(_ context.Context, c protocol.AssistantConfirmation) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.methods = append(a.methods, c.Method)
	return errors.New("refused by the test")
}

func (a *askedCards) list() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.methods)
}

func serveLevels(t *testing.T, f *memFixture, mc *memberCtx, start *contextlevel.Seen, mods ...func(*tools.Server)) levelSocket {
	t.Helper()
	ls := levelSocket{path: filepath.Join(t.TempDir(), "a.sock"), ref: contextlevel.Ref{Member: mc.m.id, Kind: contextlevel.KindConversation, Generation: 1},
		asked: &askedCards{}}
	srv := &tools.Server{Caller: mc.c, Member: string(mc.m.id), Confirm: ls.asked.confirm}
	level := &socketLevel{s: f.svc, srv: srv}
	present := f.svc.presentCaller(mc.m, level, f.next)
	present.prompt = mc.c.prompt
	mc.c.Caller, mc.c.level = present, level
	if start != nil {
		ls.contexts = &countedContexts{Store: f.db}
		f.svc.cfg.Contexts, f.svc.cfg.Levels, f.svc.cfg.Sandbox = ls.contexts, &contextlevel.Resolver{}, true
		if err := ls.contexts.Open(t.Context(), ls.ref, *start); err != nil {
			t.Fatal(err)
		}
		f.svc.levelTools(srv, ls.ref)
	}
	for _, mod := range mods {
		mod(srv)
	}
	ln, err := net.Listen("unix", ls.path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if serveErr := <-served; serveErr != nil {
			t.Errorf("Serve: %v", serveErr)
		}
	})
	return ls
}

func (ls levelSocket) call(t *testing.T, method string, params, out any) error {
	t.Helper()
	return coordtransport.Call(t.Context(), ls.path, method, params, out)
}

func (ls levelSocket) write(t *testing.T, path, body string) protocol.AssistantMyMemoryWriteResult {
	t.Helper()
	var res protocol.AssistantMyMemoryWriteResult
	if err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: path, Kind: "lesson", Body: body}, &res); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return res
}

// A write through the tool socket lands active from a server conversation
// and kept apart from a team or outside one, with the conversation's level
// as its trust.
func TestMemoryWriteTakesTheConversationsLevel(t *testing.T) {
	for _, tc := range []struct {
		level contextlevel.Level
		want  memstore.State
	}{
		{contextlevel.Server, memstore.StateActive},
		{contextlevel.Team, memstore.StateQuarantined},
		{contextlevel.Outside, memstore.StateQuarantined},
	} {
		f := newStoreMemFixture(t)
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: tc.level, Method: "start"})
		res := ls.write(t, "lessons/merge-habits.md", "prefer rebasing")
		e, err := f.db.GetMemoryEntry(t.Context(), f.a.m.id, res.ID, memstore.AudiencePage)
		if err != nil {
			t.Fatal(err)
		}
		if e.State != tc.want || string(e.Trust) != tc.level.String() {
			t.Errorf("write from a %s conversation: state %s trust %s; want %s", tc.level, e.State, e.Trust, tc.want)
		}
	}
}

// A server conversation that reads or searches a kept entry through the
// socket is lowered to the entry's level and no further: after finding and
// reading an entry you wrote it retires it, staying at that level, and
// after finding one a teammate's words wrote, its retire is refused.
func TestMemoryRetireAfterAReadFollowsTheEntrysLevel(t *testing.T) {
	for _, look := range []struct {
		name string
		do   func(*testing.T, levelSocket)
	}{
		{"read", func(t *testing.T, ls levelSocket) { ls.read(t) }},
		{"search", func(t *testing.T, ls levelSocket) { ls.search(t, "squash") }},
	} {
		for _, tc := range []struct {
			trust memstore.Level
			state memstore.State
			level contextlevel.Level
			ok    bool
		}{
			{memstore.LevelPerson, memstore.StateActive, contextlevel.Server, true},
			{memstore.LevelTeam, memstore.StateActive, contextlevel.Team, false},
			{memstore.LevelTeam, memstore.StateQuarantined, contextlevel.Team, false},
		} {
			if look.name == "search" && tc.state == memstore.StateQuarantined {
				continue
			}
			f := newStoreMemFixture(t)
			ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
			kept(t, f, f.a, tc.trust, tc.state, "")
			look.do(t, ls)
			if got := ls.level(t, f); got != tc.level {
				t.Fatalf("after a %s of a %s entry the conversation is at %s; want %s", look.name, tc.trust, got, tc.level)
			}
			ls.read(t)
			err := ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "wrong"}, nil)
			switch want := refuseLowRetire("lessons/a.md", protocol.ContextLevelTeam).Message; {
			case tc.ok && err != nil:
				t.Errorf("retire after a %s of a %s entry: %v", look.name, tc.trust, err)
			case !tc.ok && (err == nil || !strings.HasPrefix(err.Error(), want)):
				t.Errorf("retire after a %s of a %s entry = %v; want %q", look.name, tc.trust, err, want)
			}
			if got := ls.level(t, f); tc.ok && got != tc.level {
				t.Errorf("after a retire of a %s entry the conversation is at %s; want %s", tc.trust, got, tc.level)
			}
		}
	}
}

// A write's reply leaves a server conversation at server, so a second
// write in it lands active too.
func TestMemoryWritesFromAServerConversationStayActive(t *testing.T) {
	f := newStoreMemFixture(t)
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
	for _, path := range []string{"lessons/a.md", "lessons/b.md"} {
		res := ls.write(t, path, "prefer rebasing")
		if got := ls.level(t, f); got != contextlevel.Server {
			t.Fatalf("after writing %s the conversation is at %s; want server", path, got)
		}
		if e := entry(t, f, f.a, res.ID); e.State != memstore.StateActive {
			t.Errorf("%s: state %s; want active", path, e.State)
		}
	}
}

func (ls levelSocket) level(t *testing.T, f *memFixture) contextlevel.Level {
	t.Helper()
	st, err := f.db.Current(t.Context(), ls.ref)
	if err != nil {
		t.Fatal(err)
	}
	return st.Level
}

func (ls levelSocket) search(t *testing.T, query string) {
	t.Helper()
	var res protocol.AssistantMyMemorySearchResult
	if err := ls.call(t, protocol.MethodAssistantMyMemorySearch, protocol.AssistantMyMemorySearchParams{Query: query}, &res); err != nil {
		t.Fatalf("search %q: %v", query, err)
	}
	if len(res.Results) == 0 {
		t.Fatalf("search %q found nothing", query)
	}
}

// kept adds a lesson at lessons/a.md with trust, state and scope. An
// active entry at team or outside is one the person kept from quarantine.
func kept(t *testing.T, f *memFixture, mc *memberCtx, trust memstore.Level, state memstore.State, scope domain.WorkspaceID) {
	t.Helper()
	keep := state == memstore.StateActive && memstore.StateOnWrite(trust) == memstore.StateQuarantined
	if keep {
		state = memstore.StateQuarantined
	}
	e, err := f.db.PutMemoryEntry(t.Context(), mc.m.id, memstore.Write{Kind: memstore.KindLesson, Slug: "a", Body: "squash before merging",
		WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: trust, State: state, WorkspaceID: scope})
	if err == nil && keep {
		_, err = f.db.KeepQuarantined(t.Context(), mc.m.id, e.ID, e.Version, "")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// read reads lessons/a.md.
func (ls levelSocket) read(t *testing.T) {
	t.Helper()
	if err := ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/a.md"}, nil); err != nil {
		t.Fatalf("read lessons/a.md: %v", err)
	}
}

// A socket that keeps no context counts as outside: its write is kept
// apart, scoped to every workspace.
func TestMemoryWriteOnASocketWithoutLevelsIsOutside(t *testing.T) {
	f := newStoreMemFixture(t)
	ls := serveLevels(t, f, f.a, nil)
	res := ls.write(t, "lessons/a.md", "x")
	e, err := f.db.GetMemoryEntry(t.Context(), f.a.m.id, res.ID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if e.State != memstore.StateQuarantined || e.Trust != protocol.ContextLevelOutside || e.WorkspaceID != "" {
		t.Fatalf("write without levels: state %s trust %s scope %q", e.State, e.Trust, e.WorkspaceID)
	}
}

// Reading an entry lowers the conversation once, to the entry's level.
func TestMemoryReadLowersTheConversationOnce(t *testing.T) {
	f := newStoreMemFixture(t)
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Team, Method: "start"})
	ls.write(t, "lessons/a.md", "from a teammate")
	if err := f.db.Open(t.Context(), contextlevel.Ref{Member: f.a.m.id, Kind: contextlevel.KindConversation, Generation: 2},
		contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	ls.ref.Generation = 2
	srv := mustSocketLevel(t, f.a.c).srv
	srv.Ref = func() contextlevel.Ref { return ls.ref }
	ls.contexts.mu.Lock()
	ls.contexts.lowered = nil
	ls.contexts.mu.Unlock()

	if err := ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/a.md"}, nil); err != nil {
		t.Fatal(err)
	}
	ls.contexts.mu.Lock()
	lowered := ls.contexts.lowered
	ls.contexts.mu.Unlock()
	if len(lowered) != 1 || lowered[0].Level != contextlevel.Team || lowered[0].Method != protocol.MethodAssistantMyMemoryRead {
		t.Fatalf("the read lowered the conversation by %+v; want once, to team", lowered)
	}
	drops, err := f.db.Drops(t.Context(), ls.ref)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, d := range drops {
		if d.Kind == contextlevel.DropRead && d.Method == protocol.MethodAssistantMyMemoryRead {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("drops %+v; want one by the read", drops)
	}
}

// ownRun adds a workspace the member reaches and a finished session of
// theirs in it.
func ownRun(t *testing.T, f *memFixture, mc *memberCtx) (*domain.Workspace, *domain.Run) {
	t.Helper()
	ws := &domain.Workspace{Name: "shop"}
	if err := f.db.CreateWorkspace(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(t.Context(), ws.ID, mc.m.id, ""); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: mc.m.id, Task: "t", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunCompleted}
	if err := f.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return ws, run
}

func entry(t *testing.T, f *memFixture, mc *memberCtx, id string) memstore.Entry {
	t.Helper()
	e, err := f.db.GetMemoryEntry(t.Context(), mc.m.id, id, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A conversation at own writes as one at team: a new entry is kept apart
// with outside trust and no scope, an edit of a kept entry is refused and
// so is a retire, whether it read one session tree or several and whether
// or not the entry is scoped to that tree's workspace.
func TestMemoryFromAnOwnConversationIsKeptApart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trees func(*testing.T, *memFixture, *domain.Workspace, *domain.Run) []domain.RunID
		scope bool
	}{
		{"one tree, entry in its workspace", func(_ *testing.T, _ *memFixture, _ *domain.Workspace, run *domain.Run) []domain.RunID {
			return []domain.RunID{run.ID}
		}, true},
		{"one tree, entry for every workspace", func(_ *testing.T, _ *memFixture, _ *domain.Workspace, run *domain.Run) []domain.RunID {
			return []domain.RunID{run.ID}
		}, false},
		{"two trees", func(t *testing.T, f *memFixture, ws *domain.Workspace, run *domain.Run) []domain.RunID {
			more := &domain.Run{WorkspaceID: ws.ID, MemberID: f.a.m.id, Task: "t2", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunCompleted}
			if err := f.db.CreateRun(t.Context(), more); err != nil {
				t.Fatal(err)
			}
			return []domain.RunID{run.ID, more.ID}
		}, true},
	} {
		for _, retire := range []bool{false, true} {
			f := newStoreMemFixture(t)
			ws, run := ownRun(t, f, f.a)
			scope := domain.WorkspaceID("")
			if tc.scope {
				scope = ws.ID
			}
			kept(t, f, f.a, memstore.LevelPerson, memstore.StateActive, scope)
			ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: tc.trees(t, f, ws, run), Method: "start"})
			if got := ls.level(t, f); got != contextlevel.Own {
				t.Fatalf("%s: the conversation is at %s; want own", tc.name, got)
			}
			if e := entry(t, f, f.a, ls.write(t, "lessons/b.md", "x").ID); e.State != memstore.StateQuarantined ||
				e.Trust != protocol.ContextLevelOutside || e.WorkspaceID != "" {
				t.Errorf("%s: new write: state %s trust %s scope %q; want quarantined outside, no scope", tc.name, e.State, e.Trust, e.WorkspaceID)
			}
			ls.read(t)
			// A refused call lowers the conversation, so each conversation
			// makes one of them.
			if retire {
				err := ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "wrong"}, nil)
				if want := refuseLowRetire("lessons/a.md", protocol.ContextLevelOwn).Message; err == nil || !strings.HasPrefix(err.Error(), want) {
					t.Errorf("%s: retire of a kept entry = %v; want %q", tc.name, err, want)
				}
				continue
			}
			err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "rebase first"}, nil)
			if want := refuseLowChange("lessons/a.md", protocol.ContextLevelOwn).Message; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("%s: edit of a kept entry = %v; want %q", tc.name, err, want)
			}
		}
	}
}

// An edit keeps the entry's workspace scope at every level, and an edit of
// a kept-apart entry stays kept apart at its trust.
func TestMemoryEditKeepsTheEntrysScope(t *testing.T) {
	for _, tc := range []struct {
		level contextlevel.Level
		state memstore.State
		trust memstore.Level
	}{
		{contextlevel.Server, memstore.StateActive, memstore.LevelPerson},
		{contextlevel.Team, memstore.StateQuarantined, memstore.LevelTeam},
		{contextlevel.Server, memstore.StateQuarantined, memstore.LevelTeam},
	} {
		f := newStoreMemFixture(t)
		ws, _ := ownRun(t, f, f.a)
		e, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, memstore.Write{Kind: memstore.KindLesson, Slug: "a", Body: "squash before merging",
			WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: tc.trust, State: tc.state, WorkspaceID: ws.ID})
		if err != nil {
			t.Fatal(err)
		}
		f.a.m.mem.mu.Lock()
		f.a.m.mem.in(f.a.m.conversation()).read[e.ID] = e.Version
		f.a.m.mem.mu.Unlock()
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: tc.level, Method: "start"})
		res := ls.write(t, "lessons/a.md", "squash and rebase before merging")
		got := entry(t, f, f.a, res.ID)
		if got.Version != 2 || got.State != tc.state || got.WorkspaceID != ws.ID || tc.state == memstore.StateQuarantined && got.Trust != tc.trust {
			t.Errorf("edit of a %s entry from a %s conversation: version %d state %s trust %s scope %q; want 2 %s %q", tc.state, tc.level, got.Version, got.State, got.Trust, got.WorkspaceID, tc.state, ws.ID)
		}
	}
}

func mustSocketLevel(t *testing.T, c *memoryCaller) *socketLevel {
	t.Helper()
	l, ok := c.level.(*socketLevel)
	if !ok {
		t.Fatalf("memory caller level is %T", c.level)
	}
	return l
}

// The memory, present and remember tools of the member's tool socket read
// the level the socket keeps, and a wake socket's context is a wake turn.
func TestToolSocketCallersReadItsLevel(t *testing.T) {
	f := newStoreMemFixture(t)
	f.svc.cfg.Contexts, f.svc.cfg.Levels, f.svc.cfg.Sandbox = f.db, &contextlevel.Resolver{}, true
	ref := contextlevel.Ref{Member: f.a.m.id, Kind: contextlevel.KindConversation, Generation: 1}
	if err := f.db.Open(t.Context(), ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	srv := f.svc.toolServer(f.a.m)
	f.svc.levelTools(srv, ref)
	mem := srv.Caller.(grantGate).Caller.(auditedOwnWrites).Caller.(*memoryCaller)
	pres := mem.Caller.(presentCaller)
	pref := pres.Caller.(auditedPreferences).Caller.(*preferenceCaller)
	for name, l := range map[string]contextLevel{"memory": mem.level, "present": pres.level, "remember": pref.level} {
		if got, err := l.Of(t.Context()); err != nil || got != protocol.ContextLevelServer {
			t.Errorf("%s tools read level %s, %v; want server", name, got, err)
		}
	}
	if _, wake := mem.level.Wake(t.Context()); wake {
		t.Error("a conversation's socket counts as a wake turn")
	}
	f.svc.levelTools(srv, contextlevel.Ref{Member: f.a.m.id, Kind: contextlevel.KindWake, Wake: "wake-7"})
	if id, wake := mem.level.Wake(t.Context()); !wake || id != "wake-7" {
		t.Errorf("a wake socket's turn = %q, %v; want wake-7", id, wake)
	}
}

// With memory on, remember saves from a server conversation and is
// refused from a team one.
func TestRememberFollowsTheConversationsLevel(t *testing.T) {
	f := newPrefFixtureWith(t, func(db *store.DB, cfg *Config) {
		cfg.Memory, cfg.Contexts, cfg.Levels, cfg.Sandbox = true, db, &contextlevel.Resolver{}, true
	})
	if err := f.db.Open(t.Context(), f.ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
		t.Fatal(err)
	}
	f.say(1, "Prefer table output. Keep commit messages short.")
	saved, err := f.remember(protocol.AssistantRememberParams{Text: "prefer table output"})
	if err != nil || saved.Preference.Text != "Prefer table output" {
		t.Fatalf("remember from a server conversation = %+v, %v", saved, err)
	}
	if _, err = f.db.Lower(t.Context(), f.ref, contextlevel.Seen{Level: contextlevel.Team, Method: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.remember(protocol.AssistantRememberParams{Text: "keep commit messages short"}); errCode(err) != protocol.CodeDenied {
		t.Fatalf("remember from a team conversation = %v; want denied", err)
	}
}

// Without assistant-sandbox, and in a conversation marked as one that
// read outside text, remember is refused whatever level the conversation
// stored.
func TestRememberWithoutTheLevelGateOrMarkedIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sandbox bool
		marked  bool
	}{{"without the sandbox", false, false}, {"marked", true, true}} {
		f := newPrefFixtureWith(t, func(db *store.DB, cfg *Config) {
			cfg.Memory, cfg.Contexts, cfg.Levels, cfg.Sandbox = true, db, &contextlevel.Resolver{}, tc.sandbox
		})
		f.marked.Store(tc.marked)
		if err := f.db.Open(t.Context(), f.ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
			t.Fatal(err)
		}
		f.say(1, "Prefer table output.")
		if _, err := f.remember(protocol.AssistantRememberParams{Text: "prefer table output"}); errCode(err) != protocol.CodeDenied {
			t.Errorf("remember %s from a server conversation = %v; want denied", tc.name, err)
		}
	}
}

// The Assistant's own write, retire and rule request raise no card from a
// team or outside conversation: the write is kept apart, the retire is
// refused and the rule request waits for Save rule.
func TestOwnWritesFromALowConversationRaiseNoCard(t *testing.T) {
	ownWritesCountAsOutside(t, false, []contextlevel.Level{contextlevel.Team, contextlevel.Outside})
}

// In a conversation marked as one that read outside text they count as
// outside at every level, and still raise no card.
func TestOwnWritesFromAMarkedConversationCountAsOutside(t *testing.T) {
	ownWritesCountAsOutside(t, true, []contextlevel.Level{contextlevel.Server, contextlevel.Own, contextlevel.Team, contextlevel.Outside},
		func(srv *tools.Server) { srv.Marked = func(context.Context) bool { return true } })
}

// A socket that does not gate on the level counts every conversation as
// outside, whatever level it stored.
func TestOwnWritesWithoutTheLevelGateCountAsOutside(t *testing.T) {
	ownWritesCountAsOutside(t, true, []contextlevel.Level{contextlevel.Server, contextlevel.Own},
		func(srv *tools.Server) { srv.LevelGate = false })
}

// ownWritesCountAsOutside calls the three own writes from a conversation
// at each of levels; outside is whether they count it as outside rather
// than at its own level.
func ownWritesCountAsOutside(t *testing.T, outside bool, levels []contextlevel.Level, mods ...func(*tools.Server)) {
	t.Helper()
	for _, level := range levels {
		f := newStoreMemFixture(t)
		ctx := t.Context()
		ws, run := ownRun(t, f, f.a)
		if _, err := f.db.PutMemoryEntry(ctx, f.a.m.id, memstore.Write{Kind: memstore.KindLesson, Slug: "kept", Body: "squash before merging",
			WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, WorkspaceID: ws.ID}); err != nil {
			t.Fatal(err)
		}
		const words = "ask me about database migrations first"
		f.a.mu.Lock()
		f.a.msg.Text = words
		f.a.mu.Unlock()
		start := contextlevel.Seen{Level: level, Method: "start"}
		if level == contextlevel.Own {
			start.Trees = []domain.RunID{run.ID}
		}
		ls := serveLevels(t, f, f.a, &start, mods...)

		var res protocol.AssistantMyMemoryWriteResult
		err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "prefer rebasing"}, &res)
		if err != nil {
			t.Fatalf("write from a %s conversation: %v", level, err)
		}
		trust := protocol.ContextLevel(level.String())
		if outside {
			trust = protocol.ContextLevelOutside
		}
		if e := entry(t, f, f.a, res.ID); e.State != memstore.StateQuarantined || e.Trust != trust || e.WorkspaceID != "" {
			t.Errorf("write from a %s conversation: state %s trust %s scope %q; want quarantined %s", level, e.State, e.Trust, e.WorkspaceID, trust)
		}
		var got protocol.PresentResult
		err = ls.call(t, protocol.MethodAssistantPresent, map[string]any{"v": 1, "kind": "rule", "key": "k1", "subject": map[string]string{"workspace": string(ws.ID)},
			"body": map[string]any{"words": words, "scope": map[string]string{"workspace": string(ws.ID)}, "predicate": map[string]any{"path_glob": []string{"**/migrations/**"}}}}, &got)
		if err != nil || got.State != protocol.PresentParked {
			t.Fatalf("rule request from a %s conversation = %+v, %v; want parked", level, got, err)
		}
		if row, rowErr := f.db.PresentRequest(ctx, f.a.m.id, got.RequestID); rowErr != nil || row.ContextLevel != string(trust) {
			t.Errorf("rule request from a %s conversation stored level %q, %v; want %s", level, row.ContextLevel, rowErr, trust)
		}
		if err = ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/kept.md"}, nil); err != nil {
			t.Fatalf("read of the kept entry from a %s conversation: %v", level, err)
		}
		err = ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/kept.md", Reason: "outdated"}, nil)
		if want := refuseLowRetire("lessons/kept.md", trust).Message; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("retire of a kept entry from a %s conversation = %v; want %q", level, err, want)
		}
		if asked := ls.asked.list(); len(asked) != 0 {
			t.Errorf("a %s conversation's own writes raised cards for %v", level, asked)
		}
	}
}

// A member's edit of an entry's body makes it theirs: it drops a reason
// the Assistant wrote and keeps one the member wrote.
func TestAMembersEditKeepsOnlyTheirReason(t *testing.T) {
	for _, by := range []string{memstore.ByAssistant, memstore.ByPerson} {
		f := newStoreMemFixture(t)
		ctx := t.Context()
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Team, Method: "start"})
		var res protocol.AssistantMyMemoryWriteResult
		if err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson",
			Body: "prefer rebasing", Reason: "a teammate said so"}, &res); err != nil {
			t.Fatal(err)
		}
		e, err := f.db.KeepQuarantined(ctx, f.a.m.id, res.ID, res.Version, "")
		if err != nil {
			t.Fatal(err)
		}
		reason := "the team agreed"
		if by == memstore.ByPerson {
			if _, e, err = f.db.EditMemoryEntry(ctx, f.a.m.id, e.ID, e.Version, memstore.Edit{Reason: &reason, ReasonBy: memstore.ByPerson}); err != nil {
				t.Fatal(err)
			}
		}
		body := "squash before merging"
		if _, _, err = f.db.EditMemoryEntry(ctx, f.a.m.id, e.ID, e.Version, memstore.Edit{Body: &body}); err != nil {
			t.Fatal(err)
		}
		var got protocol.AssistantMyMemoryReadResult
		if err = ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/a.md"}, &got); err != nil {
			t.Fatal(err)
		}
		want := ""
		if by == memstore.ByPerson {
			want = reason
		}
		if got.Entry.Reason != want || got.Entry.Trust != protocol.ContextLevelPerson {
			t.Errorf("after the member's edit of an entry with a reason by %s: reason %q trust %s; want %q person", by, got.Entry.Reason, got.Entry.Trust, want)
		}
	}
}

// The Assistant's write at person, and its rewrite of an entry the member
// wrote at any level, store no reason of its own: a new entry has none, and
// an entry whose reason the member wrote keeps it. A rewrite at server is
// stored at server trust, and the member's version stays in its history.
// A new entry at server stores the Assistant's reason as its own.
func TestAssistantWriteKeepsOnlyTheMembersReason(t *testing.T) {
	for _, tc := range []struct {
		level      contextlevel.Level
		existingBy string
		reason     string
		by         string
	}{
		{level: contextlevel.Person},
		{level: contextlevel.Person, existingBy: memstore.ByPerson, reason: "the team agreed", by: memstore.ByPerson},
		{level: contextlevel.Person, existingBy: memstore.ByAssistant},
		{level: contextlevel.Server, reason: "the member said so", by: memstore.ByAssistant},
		{level: contextlevel.Server, existingBy: memstore.ByPerson, reason: "the team agreed", by: memstore.ByPerson},
		{level: contextlevel.Server, existingBy: memstore.ByAssistant},
	} {
		f := newStoreMemFixture(t)
		if tc.existingBy != "" {
			e, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, memstore.Write{Kind: memstore.KindLesson, Slug: "a", Body: "squash before merging",
				Reason: "the team agreed", ReasonBy: tc.existingBy, WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings,
				Trust: memstore.LevelPerson, State: memstore.StateActive})
			if err != nil {
				t.Fatal(err)
			}
			f.a.m.mem.mu.Lock()
			f.a.m.mem.in(f.a.m.conversation()).read[e.ID] = e.Version
			f.a.m.mem.mu.Unlock()
		}
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: tc.level, Method: "start"})
		var res protocol.AssistantMyMemoryWriteResult
		if err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson",
			Body: "squash and rebase before merging", Reason: "the member said so"}, &res); err != nil {
			t.Fatal(err)
		}
		e := entry(t, f, f.a, res.ID)
		if e.Trust != protocol.ContextLevel(tc.level.String()) || e.Reason != tc.reason || e.ReasonBy != tc.by {
			t.Errorf("write at %s over a reason by %q: trust %s reason %q by %q; want %q by %q", tc.level, tc.existingBy, e.Trust, e.Reason, e.ReasonBy, tc.reason, tc.by)
		}
		if tc.existingBy == "" {
			continue
		}
		v, err := f.db.MemoryVersions(t.Context(), f.a.m.id, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) != 2 || v[1].Trust != memstore.LevelPerson || v[1].Body != "squash before merging" || v[0].WrittenBy != memstore.ByAssistant {
			t.Errorf("write at %s over a reason by %q: versions %+v; want the Assistant's over the member's at person", tc.level, tc.existingBy, v)
		}
	}
}

// A reason the member wrote stays through every rewrite and the retire of
// the Assistant's, at any trust the entry has since; a reason the Assistant
// wrote on its own server-trust entry takes its new one.
func TestTheMembersReasonOutlastsTheAssistantsChanges(t *testing.T) {
	for _, by := range []string{memstore.ByPerson, memstore.ByAssistant} {
		f := newStoreMemFixture(t)
		w := memstore.Write{Kind: memstore.KindLesson, Slug: "a", Body: "squash before merging", Reason: "the team agreed", ReasonBy: by,
			WrittenBy: by, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, State: memstore.StateActive}
		if by == memstore.ByAssistant {
			w.SourceKind, w.Trust = memstore.SourceMessage, memstore.LevelServer
		}
		e, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, w)
		if err != nil {
			t.Fatal(err)
		}
		f.a.m.mem.mu.Lock()
		f.a.m.mem.in(f.a.m.conversation()).read[e.ID] = e.Version
		f.a.m.mem.mu.Unlock()
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
		want := func(reason string) (string, string) {
			if by == memstore.ByPerson {
				return "the team agreed", memstore.ByPerson
			}
			return reason, memstore.ByAssistant
		}
		check := func(step, reason string) {
			t.Helper()
			got := entry(t, f, f.a, e.ID)
			if r, rb := want(reason); got.Reason != r || got.ReasonBy != rb {
				t.Errorf("reason by %s, after the %s: %q by %q; want %q by %q", by, step, got.Reason, got.ReasonBy, r, rb)
			}
		}
		for i, reason := range []string{"rebase is cleaner", "the history reads better"} {
			if err = ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson",
				Body: fmt.Sprintf("rebase before merging, take %d", i+1), Reason: reason}, nil); err != nil {
				t.Fatal(err)
			}
			check(fmt.Sprintf("rewrite %d", i+1), reason)
		}
		if err = ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "outdated"}, nil); err != nil {
			t.Fatal(err)
		}
		check("retire", "outdated")
	}
}

// The Assistant's rewrite of an entry keeps the until the member set.
func TestAssistantRewriteKeepsTheMembersUntil(t *testing.T) {
	f := newStoreMemFixture(t)
	until := time.Now().Add(7 * 24 * time.Hour).UTC().Truncate(time.Second)
	e, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, memstore.Write{Kind: memstore.KindLesson, Slug: "a", Body: "freeze merges",
		WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceSettings, Trust: memstore.LevelPerson, State: memstore.StateActive, UntilAt: until})
	if err != nil {
		t.Fatal(err)
	}
	f.a.m.mem.mu.Lock()
	f.a.m.mem.in(f.a.m.conversation()).read[e.ID] = e.Version
	f.a.m.mem.mu.Unlock()
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
	if got := entry(t, f, f.a, ls.write(t, "lessons/a.md", "freeze merges to main").ID); !got.UntilAt.Equal(until) {
		t.Errorf("until after the Assistant's rewrite = %v; want %v", got.UntilAt, until)
	}
}

// A rule request can lower a server conversation to outside: one with a
// predicate does, and the next memory write is kept apart; one without a
// predicate leaves it at server.
func TestARuleRequestCanLowerTheConversation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		predicate bool
		level     contextlevel.Level
		state     memstore.State
	}{
		{"with a predicate", true, contextlevel.Outside, memstore.StateQuarantined},
		{"without a predicate", false, contextlevel.Server, memstore.StateActive},
	} {
		f := newStoreMemFixture(t)
		ws, _ := ownRun(t, f, f.a)
		const words = "ask me about database migrations first"
		f.a.mu.Lock()
		f.a.msg.Text = words
		f.a.mu.Unlock()
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
		body := map[string]any{"words": words, "scope": map[string]string{"workspace": string(ws.ID)}}
		if tc.predicate {
			body["predicate"] = map[string]any{"path_glob": []string{"**/migrations/**"}}
		}
		var got protocol.PresentResult
		err := ls.call(t, protocol.MethodAssistantPresent, map[string]any{"v": 1, "kind": "rule", "key": "k1", "subject": map[string]string{"workspace": string(ws.ID)},
			"body": body}, &got)
		if err != nil || got.State != protocol.PresentParked {
			t.Fatalf("%s: rule request = %+v, %v; want parked", tc.name, got, err)
		}
		if level := ls.level(t, f); level != tc.level {
			t.Fatalf("%s: after the rule request the conversation is at %s; want %s", tc.name, level, tc.level)
		}
		if e := entry(t, f, f.a, ls.write(t, "lessons/a.md", "prefer rebasing").ID); e.State != tc.state || e.Trust != protocol.ContextLevel(tc.level.String()) {
			t.Errorf("%s: write after the rule request: state %s trust %s; want %s at %s", tc.name, e.State, e.Trust, tc.state, tc.level)
		}
	}
}

// The Assistant's read of an entry returns only a reason the member wrote:
// a rule saved with the Assistant's summary reads back with none.
func TestMemoryReadReturnsOnlyTheMembersReason(t *testing.T) {
	for _, by := range []string{memstore.ByAssistant, memstore.ByPerson} {
		f := newStoreMemFixture(t)
		if _, err := f.db.PutMemoryEntry(t.Context(), f.a.m.id, memstore.Write{Kind: memstore.KindRule, Slug: "ask-migrations", Body: "ask me about migrations first",
			Reason: "the release broke twice", ReasonBy: by, WrittenBy: memstore.ByPerson, SourceKind: memstore.SourceMessage,
			Trust: memstore.LevelPerson, State: memstore.StateActive}); err != nil {
			t.Fatal(err)
		}
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
		var res protocol.AssistantMyMemoryReadResult
		if err := ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "rules/ask-migrations.md"}, &res); err != nil {
			t.Fatal(err)
		}
		want, wantBy := "", ""
		if by == memstore.ByPerson {
			want, wantBy = "the release broke twice", memstore.ByPerson
		}
		if res.Entry.Reason != want || res.Entry.ReasonBy != wantBy {
			t.Errorf("read of a rule with a reason by %s: reason %q by %q; want %q by %q", by, res.Entry.Reason, res.Entry.ReasonBy, want, wantBy)
		}
	}
}

// A read of a teammate's entry counts for a retire on another connection
// as soon as the read found it, before the read's reply lowers the
// conversation: the retire is refused, and so is a write.
func TestMemoryChangeDuringAReadCountsAtTheReadsLevel(t *testing.T) {
	for _, change := range []string{protocol.MethodAssistantMyMemoryRetire, protocol.MethodAssistantMyMemoryWrite} {
		f := newStoreMemFixture(t)
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
		kept(t, f, f.a, memstore.LevelTeam, memstore.StateActive, "")
		reached, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		ls.contexts.mu.Lock()
		ls.contexts.hold = func(s contextlevel.Seen) {
			if s.Method == protocol.MethodAssistantMyMemoryRead {
				once.Do(func() { close(reached) })
				<-release
			}
		}
		ls.contexts.mu.Unlock()
		read := make(chan error, 1)
		go func() {
			read <- ls.call(t, protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: "lessons/a.md"}, nil)
		}()
		<-reached
		var err error
		var want string
		if change == protocol.MethodAssistantMyMemoryRetire {
			err = ls.call(t, change, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "wrong"}, nil)
			want = refuseLowRetire("lessons/a.md", protocol.ContextLevelTeam).Message
		} else {
			err = ls.call(t, change, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "rebase first"}, nil)
			want = refuseLowChange("lessons/a.md", protocol.ContextLevelTeam).Message
		}
		close(release)
		if readErr := <-read; readErr != nil {
			t.Fatal(readErr)
		}
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s while the read lowers the conversation = %v; want %q", change, err, want)
		}
	}
}
