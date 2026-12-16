package assistant

import (
	"context"
	"net"
	"path/filepath"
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

// countedContexts records each Lower of the contexts it keeps.
type countedContexts struct {
	contextlevel.Store
	mu      sync.Mutex
	lowered []contextlevel.Seen
}

func (c *countedContexts) Lower(ctx context.Context, r contextlevel.Ref, s contextlevel.Seen) (contextlevel.State, error) {
	c.mu.Lock()
	c.lowered = append(c.lowered, s)
	c.mu.Unlock()
	return c.Store.Lower(ctx, r, s)
}

// levelSocket serves mc's memory tools on a tool socket. With start set,
// the socket keeps its conversation's context in the fixture's database,
// opened at start; without it the socket keeps none.
type levelSocket struct {
	path     string
	ref      contextlevel.Ref
	contexts *countedContexts
}

func serveLevels(t *testing.T, f *memFixture, mc *memberCtx, start *contextlevel.Seen) levelSocket {
	t.Helper()
	ls := levelSocket{path: filepath.Join(t.TempDir(), "a.sock"), ref: contextlevel.Ref{Member: mc.m.id, Kind: contextlevel.KindConversation, Generation: 1}}
	srv := &tools.Server{Caller: mc.c, Member: string(mc.m.id)}
	if start != nil {
		ls.contexts = &countedContexts{Store: f.db}
		f.svc.cfg.Contexts, f.svc.cfg.Levels = ls.contexts, &contextlevel.Resolver{}
		if err := ls.contexts.Open(t.Context(), ls.ref, *start); err != nil {
			t.Fatal(err)
		}
		f.svc.levelTools(srv, ls.ref)
	}
	mc.c.level = &socketLevel{s: f.svc, srv: srv}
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

// A server conversation retires an entry it read; once it reads a
// teammate's words, its retire is refused.
func TestMemoryRetireFollowsTheConversationsLevel(t *testing.T) {
	f := newStoreMemFixture(t)
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Server, Method: "start"})
	ls.write(t, "lessons/a.md", "kept")
	ls.write(t, "lessons/b.md", "kept too")
	var res protocol.AssistantMyMemoryWriteResult
	if err := ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/a.md", Reason: "wrong"}, &res); err != nil {
		t.Fatalf("retire from a server conversation: %v", err)
	}
	if res.State != string(memstore.StateRetired) {
		t.Fatalf("retire from a server conversation = %+v", res)
	}
	if _, err := ls.contexts.Lower(t.Context(), ls.ref, contextlevel.Seen{Level: contextlevel.Team, Method: "test"}); err != nil {
		t.Fatal(err)
	}
	err := ls.call(t, protocol.MethodAssistantMyMemoryRetire, protocol.AssistantMyMemoryRetireParams{Path: "lessons/b.md", Reason: "wrong"}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), refuseLowRetire("lessons/b.md").Message) {
		t.Fatalf("retire from a team conversation = %v; want %q", err, refuseLowRetire("lessons/b.md").Message)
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

// Reading an entry lowers the conversation to the entry's level once.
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

// An own conversation that read one session tree scopes its write to that
// tree's workspace.
func TestMemoryWriteFromAnOwnConversationTakesItsWorkspace(t *testing.T) {
	f := newStoreMemFixture(t)
	ctx := t.Context()
	ws := &domain.Workspace{Name: "shop"}
	if err := f.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: f.a.m.id, Task: "t", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunCompleted}
	if err := f.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	ls := serveLevels(t, f, f.a, &contextlevel.Seen{Level: contextlevel.Own, Trees: []domain.RunID{run.ID}, Method: "start"})
	res := ls.write(t, "lessons/a.md", "x")
	e, err := f.db.GetMemoryEntry(ctx, f.a.m.id, res.ID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if e.State != memstore.StateActive || e.WorkspaceID != ws.ID {
		t.Fatalf("write from an own conversation: state %s scope %q; want active in %s", e.State, e.WorkspaceID, ws.ID)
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
	f.svc.cfg.Contexts, f.svc.cfg.Levels = f.db, &contextlevel.Resolver{}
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
		cfg.Memory, cfg.Contexts, cfg.Levels = true, db, &contextlevel.Resolver{}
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
