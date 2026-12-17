package assistant

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// countedContexts records each Lower of the contexts it keeps. Once
// lowerOnReread names a level, every read after the next one finds the
// context lowered to it, as a read on the same socket would.
type countedContexts struct {
	contextlevel.Store
	mu      sync.Mutex
	lowered []contextlevel.Seen
	reread  contextlevel.Level
	reads   int
}

func (c *countedContexts) lowerOnReread(l contextlevel.Level) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reread, c.reads = l, 0
}

func (c *countedContexts) Current(ctx context.Context, r contextlevel.Ref) (contextlevel.State, error) {
	c.mu.Lock()
	c.reads++
	reread, reads := c.reread, c.reads
	c.mu.Unlock()
	st, err := c.Store.Current(ctx, r)
	if err == nil && reread != 0 && reads > 1 {
		st = contextlevel.Combine(st, contextlevel.Seen{Level: reread})
	}
	return st, err
}

func (c *countedContexts) Lower(ctx context.Context, r contextlevel.Ref, s contextlevel.Seen) (contextlevel.State, error) {
	c.mu.Lock()
	c.lowered = append(c.lowered, s)
	c.mu.Unlock()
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
			switch want := refuseLowRetire("lessons/a.md").Message; {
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

// An own conversation that read one session tree scopes its write to that
// tree's workspace while the member reaches it. A tree in a workspace the
// member no longer reaches, or whose session is gone, gives no scope: the
// write counts as outside and is kept apart.
func TestMemoryWriteFromAnOwnConversationTakesItsWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after func(t *testing.T, f *memFixture, ws *domain.Workspace, run *domain.Run)
		state memstore.State
		trust protocol.ContextLevel
		scope bool
	}{
		{"reached", func(*testing.T, *memFixture, *domain.Workspace, *domain.Run) {}, memstore.StateActive, protocol.ContextLevelOwn, true},
		{"grant revoked", func(t *testing.T, f *memFixture, ws *domain.Workspace, _ *domain.Run) {
			if err := f.db.RevokeWorkspaceGrant(t.Context(), ws.ID, f.a.m.id, ""); err != nil {
				t.Fatal(err)
			}
		}, memstore.StateQuarantined, protocol.ContextLevelOutside, false},
		{"session deleted", func(t *testing.T, f *memFixture, _ *domain.Workspace, run *domain.Run) {
			if err := f.db.DeleteRun(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
		}, memstore.StateQuarantined, protocol.ContextLevelOutside, false},
	} {
		f := newStoreMemFixture(t)
		ws, run := ownRun(t, f, f.a)
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "start"})
		tc.after(t, f, ws, run)
		e := entry(t, f, f.a, ls.write(t, "lessons/a.md", "x").ID)
		want := domain.WorkspaceID("")
		if tc.scope {
			want = ws.ID
		}
		if e.State != tc.state || e.Trust != tc.trust || e.WorkspaceID != want {
			t.Errorf("%s: write from an own conversation: state %s trust %s scope %q; want %s %s %q", tc.name, e.State, e.Trust, e.WorkspaceID, tc.state, tc.trust, want)
		}
	}
}

// An own conversation whose reading is anything but one session tree
// writes as outside: a second tree in the same workspace, own text of no
// named tree, and more trees than a context names.
func TestMemoryWriteFromAnOwnConversationOfSeveralTreesIsKeptApart(t *testing.T) {
	for _, name := range []string{"own text of no tree between two sessions", "more trees than a context names"} {
		f := newStoreMemFixture(t)
		ws, first := ownRun(t, f, f.a)
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{first.ID}, Method: "start"})
		var later []contextlevel.Seen
		if name == "own text of no tree between two sessions" {
			later = append(later, contextlevel.Seen{Level: contextlevel.Own, Method: "test"}, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{moreRun(t, f, ws).ID}, Method: "test"})
		} else {
			for range contextlevel.MaxTrees {
				later = append(later, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{moreRun(t, f, ws).ID}, Method: "test"})
			}
		}
		for _, seen := range later {
			if _, err := ls.contexts.Lower(t.Context(), ls.ref, seen); err != nil {
				t.Fatal(err)
			}
		}
		e := entry(t, f, f.a, ls.write(t, "lessons/a.md", "x").ID)
		if e.State != memstore.StateQuarantined || e.Trust != protocol.ContextLevelOutside || e.WorkspaceID != "" {
			t.Errorf("%s: state %s trust %s scope %q; want quarantined, outside, every workspace", name, e.State, e.Trust, e.WorkspaceID)
		}
	}
}

// moreRun adds another finished session of the member in ws.
func moreRun(t *testing.T, f *memFixture, ws *domain.Workspace) *domain.Run {
	t.Helper()
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: f.a.m.id, Task: "t", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunCompleted}
	if err := f.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return run
}

// An own conversation edits a kept entry only when the entry is scoped to
// the conversation's one workspace; an entry for every workspace or for
// another one is changed only as from outside, so the edit is refused.
func TestMemoryEditFromAnOwnConversationNeedsTheEntrysWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scope func(a, b domain.WorkspaceID) domain.WorkspaceID
		ok    bool
	}{
		{"same workspace", func(a, _ domain.WorkspaceID) domain.WorkspaceID { return a }, true},
		{"every workspace", func(_, _ domain.WorkspaceID) domain.WorkspaceID { return "" }, false},
		{"another workspace", func(_, b domain.WorkspaceID) domain.WorkspaceID { return b }, false},
	} {
		f := newStoreMemFixture(t)
		a, run := ownRun(t, f, f.a)
		b := &domain.Workspace{Name: "docs"}
		if err := f.db.CreateWorkspace(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		if err := f.db.GrantWorkspace(t.Context(), b.ID, f.a.m.id, ""); err != nil {
			t.Fatal(err)
		}
		kept(t, f, f.a, memstore.LevelPerson, memstore.StateActive, tc.scope(a.ID, b.ID))
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "start"})
		ls.read(t)
		err := ls.call(t, protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: "lessons/a.md", Kind: "lesson", Body: "rebase"}, nil)
		switch {
		case tc.ok && err != nil:
			t.Errorf("%s: edit from an own conversation: %v", tc.name, err)
		case !tc.ok && (err == nil || !strings.HasPrefix(err.Error(), refuseLowChange("lessons/a.md").Message)):
			t.Errorf("%s: edit from an own conversation = %v; want %q", tc.name, err, refuseLowChange("lessons/a.md").Message)
		}
	}
}

// An own conversation retires a kept entry only when its whole reading is
// one session tree in a workspace the member reaches and the entry is
// scoped to that workspace; any other retire is refused as from outside.
func TestMemoryRetireFromAnOwnConversationNeedsOneTreeAndTheEntrysWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name string
		// scope picks the entry's scope from the tree's workspace a and another b.
		scope func(a, b domain.WorkspaceID) domain.WorkspaceID
		after func(t *testing.T, f *memFixture, ls levelSocket, a *domain.Workspace, run *domain.Run)
		ok    bool
	}{
		{"one tree, entry in its workspace", sameWorkspace, nothingAfter, true},
		{"two trees", sameWorkspace, func(t *testing.T, f *memFixture, ls levelSocket, a *domain.Workspace, _ *domain.Run) {
			lowerBy(t, ls, contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{moreRun(t, f, a).ID}, Method: "test"})
		}, false},
		{"own text of no tree", sameWorkspace, func(t *testing.T, _ *memFixture, ls levelSocket, _ *domain.Workspace, _ *domain.Run) {
			lowerBy(t, ls, contextlevel.Seen{Level: contextlevel.Own, Method: "test"})
		}, false},
		{"entry in another workspace", func(_, b domain.WorkspaceID) domain.WorkspaceID { return b }, nothingAfter, false},
		{"entry for every workspace", func(_, _ domain.WorkspaceID) domain.WorkspaceID { return "" }, nothingAfter, false},
		{"grant revoked", sameWorkspace, func(t *testing.T, f *memFixture, _ levelSocket, a *domain.Workspace, _ *domain.Run) {
			if err := f.db.RevokeWorkspaceGrant(t.Context(), a.ID, f.a.m.id, ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"session deleted", sameWorkspace, func(t *testing.T, f *memFixture, _ levelSocket, _ *domain.Workspace, run *domain.Run) {
			if err := f.db.DeleteRun(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		f := newStoreMemFixture(t)
		a, run := ownRun(t, f, f.a)
		b := &domain.Workspace{Name: "docs"}
		if err := f.db.CreateWorkspace(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		if err := f.db.GrantWorkspace(t.Context(), b.ID, f.a.m.id, ""); err != nil {
			t.Fatal(err)
		}
		kept(t, f, f.a, memstore.LevelPerson, memstore.StateActive, tc.scope(a.ID, b.ID))
		ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "start"})
		ls.read(t)
		tc.after(t, f, ls, a, run)
		err := ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "outdated"}, nil)
		switch want := refuseLowRetire("lessons/a.md").Message; {
		case tc.ok && err != nil:
			t.Errorf("%s: retire from an own conversation: %v", tc.name, err)
		case !tc.ok && (err == nil || !strings.HasPrefix(err.Error(), want)):
			t.Errorf("%s: retire from an own conversation = %v; want %q", tc.name, err, want)
		}
	}
}

func sameWorkspace(a, _ domain.WorkspaceID) domain.WorkspaceID { return a }

func nothingAfter(*testing.T, *memFixture, levelSocket, *domain.Workspace, *domain.Run) {}

func lowerBy(t *testing.T, ls levelSocket, seen contextlevel.Seen) {
	t.Helper()
	if _, err := ls.contexts.Lower(t.Context(), ls.ref, seen); err != nil {
		t.Fatal(err)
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

// A write takes its trust and its scope from one read of the context, so a
// lowering between them never leaves own trust without the scope.
func TestMemoryWriteTakesTrustAndScopeFromOneRead(t *testing.T) {
	f := newStoreMemFixture(t)
	ws, run := ownRun(t, f, f.a)
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "start"})
	ls.contexts.lowerOnReread(contextlevel.Team)
	e := entry(t, f, f.a, ls.write(t, "lessons/a.md", "x").ID)
	if e.Trust != protocol.ContextLevelOwn || e.WorkspaceID != ws.ID {
		t.Fatalf("write: trust %s scope %q; want own in %s", e.Trust, e.WorkspaceID, ws.ID)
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
		if want := refuseLowRetire("lessons/kept.md").Message; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("retire of a kept entry from a %s conversation = %v; want %q", level, err, want)
		}
		if asked := ls.asked.list(); len(asked) != 0 {
			t.Errorf("a %s conversation's own writes raised cards for %v", level, asked)
		}
	}
}
