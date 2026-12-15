package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/preference"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// fakeMemory keeps entries in memory, member first, as MemoryStore says.
type fakeMemory struct {
	mu       sync.Mutex
	entries  map[string]*memstore.Entry
	versions map[string][]memstore.Entry
	next     int
	written  map[domain.MemberID]int
	// extra adds to a member's counts, for the limits.
	extra       map[domain.MemberID]memstore.Counts
	day         map[domain.MemberID]int
	dayAt       time.Time
	touched     []string
	marks       []string
	memoryMarks []string
	markErr     error
	puts        int
}

func newFakeMemory() *fakeMemory {
	return &fakeMemory{entries: map[string]*memstore.Entry{}, versions: map[string][]memstore.Entry{},
		written: map[domain.MemberID]int{}, extra: map[domain.MemberID]memstore.Counts{}, day: map[domain.MemberID]int{}}
}

func sees(a memstore.Audience, e *memstore.Entry) bool {
	switch a.Kind {
	case memstore.AudienceKindPage, memstore.AudienceKindConversation:
		return true
	case memstore.AudienceKindWake:
		return e.Kind != memstore.KindPrivate && !e.TouchedPrivate && e.State != memstore.StateQuarantined
	}
	return false
}

func (f *fakeMemory) GetMemoryEntry(_ context.Context, member domain.MemberID, id string, a memstore.Audience) (memstore.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok || e.Member != member || !sees(a, e) {
		return memstore.Entry{}, &memstore.NotFoundError{ID: id}
	}
	return *e, nil
}

func (f *fakeMemory) byPath(member domain.MemberID, kind memstore.Kind, slug string, quarantined bool) *memstore.Entry {
	for _, e := range f.entries {
		if e.Member == member && e.Kind == kind && e.Slug == slug && (e.State == memstore.StateQuarantined) == quarantined &&
			(e.State == memstore.StateActive || e.State == memstore.StateQuarantined) {
			return e
		}
	}
	return nil
}

func (f *fakeMemory) GetMemoryEntryByPath(_ context.Context, member domain.MemberID, kind memstore.Kind, slug string, a memstore.Audience) (memstore.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range []bool{false, true} {
		if e := f.byPath(member, kind, slug, q); e != nil && sees(a, e) {
			return *e, nil
		}
	}
	return memstore.Entry{}, &memstore.NotFoundError{ID: memstore.Path(kind, slug)}
}

func (f *fakeMemory) PutMemoryEntry(_ context.Context, member domain.MemberID, w memstore.Write) (memstore.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	state := w.State
	if state == "" {
		state = memstore.StateOnWrite(w.Trust)
	}
	cur := f.byPath(member, w.Kind, w.Slug, state == memstore.StateQuarantined)
	switch {
	case cur == nil && w.ExpectedVersion != 0:
		return memstore.Entry{}, &memstore.StaleError{ID: memstore.Path(w.Kind, w.Slug)}
	case cur != nil && cur.Version != w.ExpectedVersion:
		return memstore.Entry{}, &memstore.StaleError{ID: cur.ID}
	}
	if cur == nil {
		f.next++
		cur = &memstore.Entry{ID: fmt.Sprintf("mem-%d", f.next), Member: member, Kind: w.Kind, Slug: w.Slug, CreatedAt: time.Now()}
		f.entries[cur.ID] = cur
	}
	cur.Body, cur.Reason, cur.ReasonBy, cur.WrittenBy, cur.Trust, cur.State = w.Body, w.Reason, w.ReasonBy, w.WrittenBy, w.Trust, state
	cur.SourceKind, cur.SourceRef, cur.WorkspaceID, cur.TouchedPrivate = w.SourceKind, w.SourceRef, w.WorkspaceID, w.TouchedPrivate
	cur.Share = memstore.ShareMine
	if w.Kind == memstore.KindPrivate {
		cur.Share = memstore.SharePrivate
	}
	cur.Version++
	cur.UpdatedAt = time.Now()
	f.versions[cur.ID] = append(f.versions[cur.ID], *cur)
	f.written[member]++
	return *cur, nil
}

func (f *fakeMemory) RetireMemoryEntry(_ context.Context, member domain.MemberID, id string, r memstore.Retire) (memstore.Entry, error) {
	reason := r.Reason
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok || e.Member != member {
		return memstore.Entry{}, &memstore.NotFoundError{ID: id}
	}
	if e.State == memstore.StateRetired {
		return memstore.Entry{}, &memstore.StaleError{ID: id}
	}
	e.State, e.Reason = memstore.StateRetired, reason
	e.Version++
	e.UpdatedAt = time.Now()
	f.versions[id] = append(f.versions[id], *e)
	f.written[member]++
	return *e, nil
}

func (f *fakeMemory) MemoryFolderCounts(_ context.Context, member domain.MemberID) (memstore.Counts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.extra[member]
	for _, e := range f.entries {
		if e.Member != member {
			continue
		}
		switch e.State {
		case memstore.StateActive:
			c.Active++
			c.ActiveBytes += len(e.Body)
		case memstore.StateQuarantined:
			c.Quarantined++
		}
	}
	return c, nil
}

func (f *fakeMemory) SearchAssistantMemory(_ context.Context, member domain.MemberID, q memstore.Search) ([]memstore.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []memstore.Entry
	for _, e := range f.entries {
		if e.Member == member && sees(q.Audience, e) && (q.Kind == "" || q.Kind == e.Kind) &&
			strings.Contains(strings.ToLower(e.Body), strings.ToLower(q.Query)) {
			out = append(out, *e)
		}
	}
	return out, nil
}

func (f *fakeMemory) MemberWorkspaces(_ context.Context, member domain.MemberID) (domain.WorkspaceAccess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	access := domain.WorkspaceAccess{Owned: map[domain.WorkspaceID]bool{}, Granted: map[domain.WorkspaceID]bool{}}
	for _, e := range f.entries {
		if e.Member == member && e.WorkspaceID != "" {
			access.Owned[e.WorkspaceID] = true
		}
	}
	return access, nil
}

func (f *fakeMemory) TouchMemoryEntries(_ context.Context, _ domain.MemberID, ids []string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, ids...)
	return nil
}

// AssistantWritesSince counts day's writes at dayAt, then the fake's own.
func (f *fakeMemory) AssistantWritesSince(_ context.Context, member domain.MemberID, _ time.Time) ([]time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]time.Time, 0, f.day[member]+f.written[member])
	for range f.day[member] {
		out = append(out, f.dayAt)
	}
	for range f.written[member] {
		out = append(out, time.Now())
	}
	return out, nil
}

func (f *fakeMemory) UndoMemoryWrite(_ context.Context, member domain.MemberID, id string, version int, _ string) (memstore.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[id]
	if !ok || e.Member != member {
		return memstore.Entry{}, &memstore.NotFoundError{ID: id}
	}
	if e.Version != version {
		return memstore.Entry{}, &memstore.StaleError{ID: id}
	}
	next := *e
	if version == 1 {
		next.State = memstore.StateRetired
	} else {
		next = f.versions[id][version-2]
	}
	next.Version, next.UpdatedAt = version+1, time.Now()
	*e = next
	f.versions[id] = append(f.versions[id], next)
	return next, nil
}

func (f *fakeMemory) MarkMemoryRead(_ context.Context, member domain.MemberID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memoryMarks = append(f.memoryMarks, string(member))
	return nil
}

func (f *fakeMemory) MemoryRead(_ context.Context, member domain.MemberID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.memoryMarks, string(member)), nil
}

func (f *fakeMemory) MarkPrivateRead(_ context.Context, member domain.MemberID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markErr != nil {
		return f.markErr
	}
	f.marks = append(f.marks, string(member))
	return nil
}

// fakeLevel is a context whose level, kind and workspaces a test sets;
// lowered records each Lower.
type fakeLevel struct {
	mu         sync.Mutex
	level      protocol.ContextLevel
	wake       string
	inWake     bool
	workspaces []domain.WorkspaceID
	lowered    []protocol.ContextLevel
}

func (l *fakeLevel) Of(context.Context) (protocol.ContextLevel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.level, nil
}

func (l *fakeLevel) Lower(_ context.Context, to protocol.ContextLevel) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lowered = append(l.lowered, to)
	return nil
}

func (l *fakeLevel) Wake(context.Context) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wake, l.inWake
}

func (l *fakeLevel) Workspaces(context.Context) ([]domain.WorkspaceID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.workspaces, nil
}

// passed records the calls the memory caller passed on.
type passed struct {
	mu      sync.Mutex
	methods []string
}

func (p *passed) Call(_ context.Context, method string, _ json.RawMessage) (json.RawMessage, *protocol.Error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.methods = append(p.methods, method)
	return json.RawMessage(`{}`), nil
}

type memFixture struct {
	t     *testing.T
	db    *store.DB
	svc   *Service
	store *fakeMemory
	next  *passed
	a, b  *memberCtx
}

// memberCtx is one member's memory caller with the turn and context level
// a test sets.
type memberCtx struct {
	f     *memFixture
	m     *member
	c     *memoryCaller
	level *fakeLevel
	chips []memoryChip

	mu   sync.Mutex
	msg  acphost.UserMessage
	open bool
}

func newMemFixture(t *testing.T) *memFixture {
	t.Helper()
	fake := newFakeMemory()
	f := newMemFixtureWith(t, func(*store.DB) MemoryStore { return fake })
	f.store = fake
	return f
}

// newMemFixtureWith builds the fixture on the memory store ms makes from
// the fixture's database.
func newMemFixtureWith(t *testing.T, ms func(*store.DB) MemoryStore) *memFixture {
	t.Helper()
	dir := t.TempDir()
	db, err := storetest.Open(filepath.Join(dir, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := &memFixture{t: t, db: db, next: &passed{}}
	prefs := preference.New(db, filepath.Join(dir, "preference-tombstones"))
	f.svc = New(Config{Dir: filepath.Join(dir, "assistant"), Store: db, Host: &fakeHost{}, Preferences: prefs, Memory: true, MemoryStore: ms(db),
		Caller: func(domain.MemberID) tools.Caller { return f.next }})
	t.Cleanup(func() { _ = f.svc.Close() })
	f.a, f.b = f.member("member-a"), f.member("member-b")
	return f
}

func (f *memFixture) member(name string) *memberCtx {
	f.t.Helper()
	dm := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := f.db.CreateMember(context.Background(), dm); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.PutAssistantSession(context.Background(), &store.AssistantSession{MemberID: dm.ID, Agent: "claude", HarnessSessionID: "sess-" + name}); err != nil {
		f.t.Fatal(err)
	}
	mc := &memberCtx{f: f, m: inTurn(f.svc.member(dm.ID)), level: &fakeLevel{level: protocol.ContextLevelOwn}}
	mc.c = f.svc.memoryCaller(mc.m, f.next)
	mc.c.level = mc.level
	mc.c.prompt = func() (acphost.UserMessage, bool) {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		return mc.msg, mc.open
	}
	mc.c.chip = func(_ context.Context, c memoryChip) error {
		mc.mu.Lock()
		defer mc.mu.Unlock()
		mc.chips = append(mc.chips, c)
		return nil
	}
	mc.say(1)
	return mc
}

func (mc *memberCtx) say(turn int64) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	mc.msg, mc.open = acphost.UserMessage{Turn: turn, MessageID: fmt.Sprintf("msg-%d", turn), Text: "remember this"}, true
}

func (mc *memberCtx) endTurn() {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	mc.open = false
}

func (mc *memberCtx) setLevel(l protocol.ContextLevel) {
	mc.level.mu.Lock()
	defer mc.level.mu.Unlock()
	mc.level.level = l
}

func (mc *memberCtx) call(method string, params any) (json.RawMessage, *protocol.Error) {
	mc.f.t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		mc.f.t.Fatal(err)
	}
	return mc.c.Call(mc.f.t.Context(), method, raw)
}

func (mc *memberCtx) write(path, kind, body string) (protocol.AssistantMyMemoryWriteResult, *protocol.Error) {
	var res protocol.AssistantMyMemoryWriteResult
	raw, perr := mc.call(protocol.MethodAssistantMyMemoryWrite, protocol.AssistantMyMemoryWriteParams{Path: path, Kind: kind, Body: body})
	if perr == nil {
		mc.f.t.Helper()
		if err := json.Unmarshal(raw, &res); err != nil {
			mc.f.t.Fatal(err)
		}
	}
	return res, perr
}

func (mc *memberCtx) read(path string) (protocol.AssistantMyMemoryReadResult, *protocol.Error) {
	var res protocol.AssistantMyMemoryReadResult
	raw, perr := mc.call(protocol.MethodAssistantMyMemoryRead, protocol.AssistantMyMemoryPathParams{Path: path})
	if perr == nil {
		if err := json.Unmarshal(raw, &res); err != nil {
			mc.f.t.Fatal(err)
		}
	}
	return res, perr
}

func (mc *memberCtx) mustWrite(path, kind, body string) protocol.AssistantMyMemoryWriteResult {
	mc.f.t.Helper()
	res, perr := mc.write(path, kind, body)
	if perr != nil {
		mc.f.t.Fatalf("write %s: %v", path, perr)
	}
	return res
}

// refused fails unless perr has code and message.
func refused(t *testing.T, what string, perr *protocol.Error, want *protocol.Error) {
	t.Helper()
	if perr == nil || perr.Code != want.Code || perr.Message != want.Message {
		t.Errorf("%s = %v, want [%d] %q", what, perr, want.Code, want.Message)
	}
}
