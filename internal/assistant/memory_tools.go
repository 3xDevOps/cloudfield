package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscan"
)

// MemoryStore keeps the members' memory entries; every call takes the
// member first and reads another member's entry as missing.
type MemoryStore interface {
	GetMemoryEntry(ctx context.Context, member domain.MemberID, id string, a memstore.Audience) (memstore.Entry, error)
	GetMemoryEntryByPath(ctx context.Context, member domain.MemberID, kind memstore.Kind, slug string, a memstore.Audience) (memstore.Entry, error)
	PutMemoryEntry(ctx context.Context, member domain.MemberID, w memstore.Write) (memstore.Entry, error)
	RetireMemoryEntry(ctx context.Context, member domain.MemberID, id string, r memstore.Retire) (memstore.Entry, error)
	MemoryFolderCounts(ctx context.Context, member domain.MemberID) (memstore.Counts, error)
	SearchAssistantMemory(ctx context.Context, member domain.MemberID, q memstore.Search) ([]memstore.Entry, error)
	TouchMemoryEntries(ctx context.Context, member domain.MemberID, ids []string, at time.Time) error
	AssistantWritesSince(ctx context.Context, member domain.MemberID, since time.Time) ([]time.Time, error)
	UndoMemoryWrite(ctx context.Context, member domain.MemberID, id string, version int, device string) (memstore.Entry, error)
	MarkPrivateRead(ctx context.Context, member domain.MemberID) error
	MarkMemoryRead(ctx context.Context, member domain.MemberID) error
	MemoryRead(ctx context.Context, member domain.MemberID) (bool, error)
	ReachedWorkspaces(ctx context.Context, member domain.MemberID) ([]domain.WorkspaceID, error)
}

const (
	maxExcerpts     = 5
	maxExcerptBytes = 2048
	maxQueryChars   = 500
	undoWindow      = 24 * time.Hour
)

// memoryState is what the member's memory tools remember about the
// conversation running: the version this context read of each entry, the
// writes of the turn, and the turn the last flush ran in. A new
// conversation clears it.
type memoryState struct {
	mu     sync.Mutex
	conv   context.Context
	read   map[string]int
	turn   string
	writes int
	// readLevel is the least trusted entry a read found, "" before any:
	// a write or retire counts at most at it, also while the read's reply
	// is still lowering the conversation.
	readLevel protocol.ContextLevel
	// flushedTurn is the live session's turn the last flush ran in: the
	// one after the turn it saved from.
	flushedTurn int64
}

// in returns the state for conv, cleared when conv is not the one it
// held. The caller holds mu.
func (st *memoryState) in(conv context.Context) *memoryState {
	if st.conv != conv {
		st.conv, st.read, st.turn, st.writes, st.readLevel, st.flushedTurn = conv, map[string]int{}, "", 0, "", 0
	}
	return st
}

// memoryChip is one stored write or retire, as the conversation's memory
// chip shows it.
type memoryChip struct {
	EntryID string
	Path    string
	Version int
	State   memstore.State
}

// memoryCaller serves the Assistant's memory tools on its tool socket for
// the socket's member, and passes every other call on.
type memoryCaller struct {
	tools.Caller
	s      *Service
	m      *member
	prompt func() (acphost.UserMessage, bool)
	level  contextLevel
	chip   func(conv context.Context, c memoryChip) error
	now    func() time.Time
}

func (s *Service) memoryCaller(m *member, level contextLevel, next tools.Caller) *memoryCaller {
	return &memoryCaller{Caller: next, s: s, m: m, level: level, now: time.Now,
		chip: func(conv context.Context, c memoryChip) error { return s.recordMemoryChip(conv, m, c) },
		prompt: func() (acphost.UserMessage, bool) {
			live := m.live()
			if live == nil {
				return acphost.UserMessage{}, false
			}
			return live.acp.CurrentPrompt()
		}}
}

func isMemoryTool(method string) bool {
	switch method {
	case protocol.MethodAssistantMyMemorySearch, protocol.MethodAssistantMyMemoryRead,
		protocol.MethodAssistantMyMemoryWrite, protocol.MethodAssistantMyMemoryRetire:
		return true
	}
	return false
}

func (c *memoryCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if !isMemoryTool(method) {
		return c.Caller.Call(ctx, method, params)
	}
	var out any
	var err error
	switch method {
	case protocol.MethodAssistantMyMemorySearch:
		out, err = c.search(ctx, params)
	case protocol.MethodAssistantMyMemoryRead:
		out, err = c.read(ctx, params)
	case protocol.MethodAssistantMyMemoryWrite:
		out, err = c.write(ctx, params)
	case protocol.MethodAssistantMyMemoryRetire:
		out, err = c.retire(ctx, params)
	}
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
	}
	return raw, nil
}

// memoryTurn is the turn a memory call runs in.
type memoryTurn struct {
	conv context.Context
	// key names the turn for the per-turn limit.
	key string
	// wake is set in a wake turn.
	wake bool
	// source is the entry source a write records.
	sourceKind, sourceRef string
}

// open runs checks 1 and 2: the release switch, a connector turn, memory
// off or temporary, and a call outside any turn. The caller holds
// m.settings.
func (c *memoryCaller) open(ctx context.Context, method string) (memoryTurn, error) {
	if !c.s.cfg.Memory || c.s.cfg.MemoryStore == nil {
		return memoryTurn{}, refuseSwitchOff(method)
	}
	if origin, _ := c.m.turn(); origin.Door == protocol.AssistantDoorConnector {
		return memoryTurn{}, refuseConnector(method)
	}
	t := memoryTurn{conv: c.m.conversation()}
	if id, ok := c.level.Wake(ctx); ok {
		on, err := c.s.cfg.Preferences.Enabled(ctx, c.m.id)
		if err != nil {
			return t, err
		}
		if !on {
			return t, refuseMemoryOff("the member turned preferences off in Settings")
		}
		if id == "" {
			return t, refuseNoTurn
		}
		t.key, t.wake, t.sourceKind, t.sourceRef = "wake:"+id, true, memstore.SourceWake, id
		return t, nil
	}
	why, err := c.s.memoryOff(ctx, c.m.id)
	if err != nil {
		return t, err
	}
	if why != "" {
		return t, refuseMemoryOff(why)
	}
	msg, ok := c.prompt()
	if !ok {
		return t, refuseNoTurn
	}
	t.key, t.sourceKind, t.sourceRef = fmt.Sprintf("turn:%d", msg.Turn), memstore.SourceMessage, msg.MessageID
	return t, nil
}

func (c *memoryCaller) audience(ctx context.Context, t memoryTurn) (memstore.Audience, error) {
	if t.wake {
		return memstore.AudienceWake, nil
	}
	row, err := c.s.stored(ctx, c.m.id)
	if err != nil {
		return memstore.Audience{}, err
	}
	return memstore.AudienceConversation(row.HarnessSessionID), nil
}

// lookupAudience is audience for one entry by id or path, read with no
// mark: a conversation's lookup finds what a page lookup finds, and only a
// read that passes its checks and returns the entry marks the
// conversation.
func (c *memoryCaller) lookupAudience(ctx context.Context, t memoryTurn) (memstore.Audience, error) {
	a, err := c.audience(ctx, t)
	if err == nil && a.Kind == memstore.AudienceKindConversation {
		a = memstore.AudiencePage
	}
	return a, err
}

// writable runs check 3 on path: the folder the tools may change, and
// private/ only outside a wake turn.
func writable(path string, wake bool) (memstore.Kind, error) {
	folder, _, _ := strings.Cut(path, "/")
	switch folder {
	case "rules":
		return "", refuseRules
	case "decisions":
		return "", refuseDecisions
	case "log":
		return "", refuseLogWrite
	case "team":
		return "", refuseTeamWrite
	case "lessons", "procedures", "context", "promises", "private":
	default:
		return "", refuseFolder(path)
	}
	k, _ := memstore.KindOfFolder(folder)
	if k == memstore.KindPrivate && wake {
		return "", refusePrivate
	}
	return k, nil
}

func parsePath(path string) (string, error) {
	_, slug, err := memstore.ParsePath(path)
	if err != nil {
		return "", refusePath(path)
	}
	return slug, nil
}

func secretIn(texts ...string) error {
	for _, text := range texts {
		if hits := secretscan.Scan("", []byte(text)); len(hits) > 0 {
			return refuseSecret(hits[0].Kind)
		}
	}
	return nil
}

// rate runs check 6: 5 writes in this turn, 50 by the Assistant in the
// last 24 hours. The caller holds m.mem.mu.
func (c *memoryCaller) rate(ctx context.Context, st *memoryState, t memoryTurn) error {
	if st.turn != t.key {
		st.turn, st.writes = t.key, 0
	}
	if st.writes >= memstore.MaxAssistantPerTurn {
		return refusePerTurn
	}
	now := c.now()
	written, err := c.s.cfg.MemoryStore.AssistantWritesSince(ctx, c.m.id, now.Add(-24*time.Hour))
	if err != nil {
		return err
	}
	if n := len(written); n >= memstore.MaxAssistantPerDay {
		return refusePerDay(written[n-memstore.MaxAssistantPerDay].Add(24 * time.Hour))
	}
	return nil
}

// current reads the entry at path and runs check 7: an entry there must be
// the version this context read.
func (c *memoryCaller) current(ctx context.Context, st *memoryState, t memoryTurn, k memstore.Kind, slug, path string) (memstore.Entry, bool, error) {
	a, err := c.lookupAudience(ctx, t)
	if err != nil {
		return memstore.Entry{}, false, err
	}
	cur, err := c.s.cfg.MemoryStore.GetMemoryEntryByPath(ctx, c.m.id, k, slug, a)
	var missing *memstore.NotFoundError
	if errors.As(err, &missing) {
		return memstore.Entry{}, false, nil
	}
	if err != nil {
		return memstore.Entry{}, false, err
	}
	read, ok := st.read[cur.ID]
	switch {
	case !ok:
		return cur, true, refuseNotRead(path, cur.Version)
	case read != cur.Version:
		return cur, true, refuseChanged(path, read, cur.Version)
	}
	return cur, true, nil
}

func (c *memoryCaller) write(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := protocol.DecodeParams[protocol.AssistantMyMemoryWriteParams](raw)
	if err != nil {
		return nil, memInvalid("%s", err.Error())
	}
	c.m.settings.Lock()
	defer c.m.settings.Unlock()
	t, err := c.open(ctx, protocol.MethodAssistantMyMemoryWrite)
	if err != nil {
		return nil, err
	}
	k, err := writable(p.Path, t.wake)
	if err != nil {
		return nil, err
	}
	if memstore.Kind(p.Kind) != k {
		return nil, refuseKind(p.Kind, k.Folder())
	}
	slug, err := parsePath(p.Path)
	if err != nil {
		return nil, err
	}
	switch n := len(p.Body); {
	case strings.TrimSpace(p.Body) == "":
		return nil, refuseNoBody
	case n > memstore.MaxBody:
		return nil, refuseBodySize(n)
	}
	if n := len(p.Reason); n > memstore.MaxReason {
		return nil, refuseReasonSize(n)
	}
	if err = secretIn(p.Path, p.Body, p.Reason); err != nil {
		return nil, err
	}
	c.m.mem.mu.Lock()
	defer c.m.mem.mu.Unlock()
	st := c.m.mem.in(t.conv)
	if err = c.rate(ctx, st, t); err != nil {
		return nil, err
	}
	cur, exists, err := c.current(ctx, st, t, k, slug, p.Path)
	if err != nil {
		return nil, err
	}
	level, read, err := c.writeLevel(ctx, st)
	if err != nil {
		return nil, err
	}
	var ws domain.WorkspaceID
	if exists {
		ws = cur.WorkspaceID
	}
	if exists && cur.State == memstore.StateQuarantined && levelRank(cur.Trust) < levelRank(level) {
		level = cur.Trust
	}
	state := memstore.StateOnWrite(level)
	ms := c.s.cfg.MemoryStore
	counts, err := ms.MemoryFolderCounts(ctx, c.m.id)
	if err != nil {
		return nil, err
	}
	wasActive := exists && cur.State == memstore.StateActive
	switch {
	case exists && cur.State == memstore.StateQuarantined:
		state = memstore.StateQuarantined
	case exists && state == memstore.StateQuarantined:
		return nil, refuseLowChange(p.Path, read)
	case state == memstore.StateQuarantined && counts.Quarantined >= memstore.MaxQuarantined:
		return nil, refuseQuarCap(read)
	case state == memstore.StateActive && !wasActive && counts.Active >= memstore.MaxActiveEntries:
		return nil, refuseActive
	}
	if state == memstore.StateActive {
		n := counts.ActiveBytes + len(p.Body)
		if wasActive {
			n -= len(cur.Body)
		}
		if n > memstore.MaxActiveBytes {
			return nil, refuseBytes(n)
		}
	}
	w := memstore.Write{Kind: k, Slug: slug, Body: p.Body, Reason: p.Reason, ReasonBy: memstore.ByAssistant,
		WrittenBy: memstore.ByAssistant, ChangedBy: memstore.ByAssistant, SourceKind: t.sourceKind, SourceRef: t.sourceRef,
		Trust: level, State: state, WorkspaceID: ws, ExpectedVersion: cur.Version, FromConversation: !t.wake}
	// Only the member sets an until; a rewrite keeps it.
	if exists {
		w.UntilAt, w.UntilEvent = cur.UntilAt, cur.UntilEvent
	}
	// A reason the member wrote stays. An entry the member wrote, and one
	// written at person, take no reason of the Assistant's.
	switch {
	case exists && cur.ReasonBy == memstore.ByPerson:
		w.Reason, w.ReasonBy = cur.Reason, cur.ReasonBy
	case exists && cur.Trust == memstore.LevelPerson || level == memstore.LevelPerson || p.Reason == "":
		w.Reason, w.ReasonBy = "", ""
	}
	e, err := ms.PutMemoryEntry(ctx, c.m.id, w)
	var stale *memstore.StaleError
	if errors.As(err, &stale) {
		now, _, _ := c.current(ctx, st, t, k, slug, p.Path)
		return nil, refuseChanged(p.Path, cur.Version, now.Version)
	}
	if err != nil {
		return nil, err
	}
	st.read[e.ID] = e.Version
	st.writes++
	res := protocol.AssistantMyMemoryWriteResult{ID: e.ID, Path: p.Path, Version: e.Version, State: string(e.State), Created: !exists}
	if exists {
		res.Previous = cur.Version
	}
	if err = c.chip(t.conv, memoryChip{EntryID: e.ID, Path: p.Path, Version: e.Version, State: e.State}); err != nil {
		return nil, fmt.Errorf("%s was saved, but recording that in the conversation failed: %w", p.Path, err)
	}
	return res, nil
}

// writeLevel is the level a write or retire is made at, and the context's
// own level: own counts as outside, since only person and server write an
// entry that takes effect.
func (c *memoryCaller) writeLevel(ctx context.Context, st *memoryState) (at, read protocol.ContextLevel, err error) {
	read, err = c.level.Of(ctx)
	if err == nil && st.readLevel != "" && levelRank(st.readLevel) < levelRank(read) {
		read = st.readLevel
	}
	if err != nil || read != protocol.ContextLevelOwn {
		return read, read, err
	}
	return protocol.ContextLevelOutside, read, nil
}

// reached is the workspaces the member reaches now.
func (c *memoryCaller) reached(ctx context.Context) ([]domain.WorkspaceID, error) {
	ws, err := c.s.cfg.MemoryStore.ReachedWorkspaces(ctx, c.m.id)
	if err != nil {
		return nil, fmt.Errorf("read your workspaces: %w", err)
	}
	return ws, nil
}

func (c *memoryCaller) retire(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := protocol.DecodeParams[protocol.AssistantMyMemoryRetireParams](raw)
	if err != nil {
		return nil, memInvalid("%s", err.Error())
	}
	c.m.settings.Lock()
	defer c.m.settings.Unlock()
	t, err := c.open(ctx, protocol.MethodAssistantMyMemoryRetire)
	if err != nil {
		return nil, err
	}
	k, err := writable(p.Path, t.wake)
	if err != nil {
		return nil, err
	}
	slug, err := parsePath(p.Path)
	if err != nil {
		return nil, err
	}
	switch n := len(p.Reason); {
	case strings.TrimSpace(p.Reason) == "":
		return nil, refuseNoReason
	case n > memstore.MaxReason:
		return nil, refuseReasonSize(n)
	}
	if err = secretIn(p.Reason); err != nil {
		return nil, err
	}
	c.m.mem.mu.Lock()
	defer c.m.mem.mu.Unlock()
	st := c.m.mem.in(t.conv)
	if err = c.rate(ctx, st, t); err != nil {
		return nil, err
	}
	cur, exists, err := c.current(ctx, st, t, k, slug, p.Path)
	switch {
	case err != nil:
		return nil, err
	case !exists:
		return nil, c.retiredOrMissing(ctx, st, t, k, slug, p.Path)
	}
	level, read, err := c.writeLevel(ctx, st)
	if err != nil {
		return nil, err
	}
	if memstore.StateOnWrite(level) == memstore.StateQuarantined {
		return nil, refuseLowRetire(p.Path, read)
	}
	r := memstore.Retire{By: memstore.ByAssistant, Reason: p.Reason, ExpectedVersion: cur.Version, FromConversation: !t.wake}
	// A reason the member wrote stays, and an entry the member wrote takes
	// no reason of the Assistant's.
	if cur.ReasonBy == memstore.ByPerson || cur.Trust == memstore.LevelPerson {
		r.Reason = ""
	}
	e, err := c.s.cfg.MemoryStore.RetireMemoryEntry(ctx, c.m.id, cur.ID, r)
	var stale *memstore.StaleError
	if errors.As(err, &stale) {
		now, _, _ := c.current(ctx, st, t, k, slug, p.Path)
		if now.State == memstore.StateRetired || now.Version == 0 {
			return nil, refuseRetired(p.Path)
		}
		return nil, refuseChanged(p.Path, cur.Version, now.Version)
	}
	if err != nil {
		return nil, err
	}
	st.read[e.ID] = e.Version
	st.writes++
	if err = c.chip(t.conv, memoryChip{EntryID: e.ID, Path: p.Path, Version: e.Version, State: e.State}); err != nil {
		return nil, fmt.Errorf("%s was retired, but recording that in the conversation failed: %w", p.Path, err)
	}
	return protocol.AssistantMyMemoryWriteResult{ID: e.ID, Path: p.Path, Version: e.Version, State: string(e.State), Previous: cur.Version}, nil
}

// retiredOrMissing answers a retire whose path has no live entry: a retired
// entry is only known to this context through the versions it read.
func (c *memoryCaller) retiredOrMissing(ctx context.Context, st *memoryState, t memoryTurn, k memstore.Kind, slug, path string) error {
	a, err := c.lookupAudience(ctx, t)
	if err != nil {
		return err
	}
	var changed *protocol.Error
	for id, read := range st.read {
		e, err := c.s.cfg.MemoryStore.GetMemoryEntry(ctx, c.m.id, id, a)
		var missing *memstore.NotFoundError
		switch {
		case errors.As(err, &missing):
			continue
		case err != nil:
			return err
		case e.Kind != k || e.Slug != slug || e.State != memstore.StateRetired:
			continue
		case read == e.Version:
			return refuseRetired(path)
		}
		changed = refuseChanged(path, read, e.Version)
	}
	if changed != nil {
		return changed
	}
	return refuseMissing(path)
}

func (c *memoryCaller) read(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := protocol.DecodeParams[protocol.AssistantMyMemoryPathParams](raw)
	if err != nil {
		return nil, memInvalid("%s", err.Error())
	}
	c.m.settings.Lock()
	defer c.m.settings.Unlock()
	t, err := c.open(ctx, protocol.MethodAssistantMyMemoryRead)
	if err != nil {
		return nil, err
	}
	folder, name, _ := strings.Cut(p.Path, "/")
	switch folder {
	case "log":
		return nil, refuseLogRead
	case "team":
		return nil, refuseTeamRead
	}
	k, known := memstore.KindOfFolder(folder)
	if !known {
		return nil, refuseMissing(p.Path)
	}
	if k == memstore.KindPrivate && t.wake {
		return nil, refusePrivate
	}
	a, err := c.lookupAudience(ctx, t)
	if err != nil {
		return nil, err
	}
	ms := c.s.cfg.MemoryStore
	var e memstore.Entry
	if strings.HasSuffix(name, ".md") {
		slug, perr := parsePath(p.Path)
		if perr != nil {
			return nil, perr
		}
		e, err = ms.GetMemoryEntryByPath(ctx, c.m.id, k, slug, a)
	} else {
		e, err = ms.GetMemoryEntry(ctx, c.m.id, name, a)
		if err == nil && e.Kind != k {
			err = &memstore.NotFoundError{ID: name}
		}
	}
	var missing *memstore.NotFoundError
	if errors.As(err, &missing) {
		return nil, refuseMissing(p.Path)
	}
	if err != nil {
		return nil, err
	}
	if e.WorkspaceID != "" {
		reached, rerr := c.reached(ctx)
		if rerr != nil {
			return nil, rerr
		}
		if !slices.Contains(reached, e.WorkspaceID) {
			return nil, refuseMissing(p.Path)
		}
	}
	if e.Kind == memstore.KindPrivate || e.TouchedPrivate {
		if err = c.s.cfg.MemoryStore.MarkPrivateRead(ctx, c.m.id); err != nil {
			return nil, err
		}
	}
	if err = ms.MarkMemoryRead(ctx, c.m.id); err != nil {
		return nil, err
	}
	if err = ms.TouchMemoryEntries(ctx, c.m.id, []string{e.ID}, c.now()); err != nil {
		return nil, err
	}
	c.m.mem.mu.Lock()
	st := c.m.mem.in(t.conv)
	st.read[e.ID] = e.Version
	if st.readLevel == "" || levelRank(e.Trust) < levelRank(st.readLevel) {
		st.readLevel = e.Trust
	}
	c.m.mem.mu.Unlock()
	out := protocol.AssistantMemoryEntryFrom(e)
	// The Assistant reads only a reason the member wrote, as MEMORY.md
	// shows it.
	if e.ReasonBy != memstore.ByPerson {
		out.Reason, out.ReasonBy = "", ""
	}
	return protocol.AssistantMyMemoryReadResult{Entry: out, Level: e.Trust}, nil
}

func (c *memoryCaller) search(ctx context.Context, raw json.RawMessage) (any, error) {
	p, err := protocol.DecodeParams[protocol.AssistantMyMemorySearchParams](raw)
	if err != nil {
		return nil, memInvalid("%s", err.Error())
	}
	c.m.settings.Lock()
	defer c.m.settings.Unlock()
	t, err := c.open(ctx, protocol.MethodAssistantMyMemorySearch)
	if err != nil {
		return nil, err
	}
	switch n := len([]rune(p.Query)); {
	case strings.TrimSpace(p.Query) == "":
		return nil, memInvalid("query is required: words, or an exact session, pull request or file id")
	case n > maxQueryChars:
		return nil, memInvalid("query is %d characters; at most 500", n)
	}
	res := protocol.AssistantMyMemorySearchResult{Results: []protocol.AssistantMyMemoryExcerpt{}, Query: p.Query, Level: protocol.ContextLevelServer}
	if p.Kind == "conversation" || p.Kind == "question" {
		return res, nil
	}
	a, err := c.audience(ctx, t)
	if err != nil {
		return nil, err
	}
	reached, err := c.reached(ctx)
	if err != nil {
		return nil, err
	}
	if p.Scope != "" && !slices.Contains(reached, domain.WorkspaceID(p.Scope)) {
		return nil, memInvalid("scope `%s` is not a workspace you belong to", p.Scope)
	}
	ms := c.s.cfg.MemoryStore
	hits, err := ms.SearchAssistantMemory(ctx, c.m.id, memstore.Search{Query: p.Query, Kind: memstore.Kind(p.Kind),
		Scope: domain.WorkspaceID(p.Scope), Audience: a, ReachOnly: true, Reached: reached})
	if err != nil {
		return nil, err
	}
	if len(hits) > maxExcerpts {
		res.More, hits = len(hits)-maxExcerpts, hits[:maxExcerpts]
	}
	if len(hits) == 0 {
		return res, nil
	}
	ids := make([]string, 0, len(hits))
	private := false
	for _, e := range hits {
		ids = append(ids, e.ID)
		private = private || e.Kind == memstore.KindPrivate || e.TouchedPrivate
		if levelRank(e.Trust) < levelRank(res.Level) {
			res.Level = e.Trust
		}
		if levelRank(e.Trust) == 0 {
			res.Level = protocol.ContextLevelOutside
		}
		res.Results = append(res.Results, protocol.AssistantMyMemoryExcerpt{Source: "entry", Path: e.Path(), Kind: string(e.Kind),
			Version: e.Version, State: string(e.State), Trust: e.Trust, Date: e.UpdatedAt, Text: excerpt(e.Body, p.Query)})
	}
	if private {
		if err = c.s.cfg.MemoryStore.MarkPrivateRead(ctx, c.m.id); err != nil {
			return nil, err
		}
	}
	if err = ms.MarkMemoryRead(ctx, c.m.id); err != nil {
		return nil, err
	}
	if err = ms.TouchMemoryEntries(ctx, c.m.id, ids, c.now()); err != nil {
		return nil, err
	}
	return res, nil
}

// excerpt is text when it fits in maxExcerptBytes, else a window of that
// size starting 512 bytes before the first query word it holds.
func excerpt(text, query string) string {
	if len(text) <= maxExcerptBytes {
		return text
	}
	lower, first := strings.ToLower(text), -1
	for _, w := range strings.Fields(strings.ToLower(query)) {
		if i := strings.Index(lower, w); i >= 0 && (first < 0 || i < first) {
			first = i
		}
	}
	// first is an index in lower; from here on it is the index of the same
	// letter in text.
	lowered := 0
	for at, r := range text {
		if lowered >= first {
			first = at
			break
		}
		lowered += utf8.RuneLen(unicode.ToLower(r))
	}
	start := max(first-512, 0)
	end := min(start+maxExcerptBytes, len(text))
	for start > 0 && start < end && !isRuneStart(text[start]) {
		start++
	}
	for end > start && end < len(text) && !isRuneStart(text[end]) {
		end--
	}
	out := text[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// recordMemoryChip writes the memory chip of a stored write into conv, the
// conversation the call came in, unless a reset discarded it.
func (s *Service) recordMemoryChip(conv context.Context, m *member, c memoryChip) error {
	if m.conversation() != conv {
		return nil
	}
	sc := protocol.Screen{Kind: protocol.ScreenMemoryKind, State: string(c.State),
		Memory: &protocol.ScreenMemory{EntryID: c.EntryID, Path: c.Path, Version: c.Version, State: string(c.State)}}
	if m.replacing.Load() {
		// The replacement holds op until its flush, which waits for the
		// memory lock this write holds, ends.
		live := m.live()
		if live == nil {
			return errSessionEndedInTurn
		}
		seq, err := live.acp.RecordScreen(sc)
		if errors.Is(err, acphost.ErrClosed) {
			return errSessionEndedInTurn
		}
		if err != nil {
			return err
		}
		return s.coverSeq(context.WithoutCancel(conv), m, seq)
	}
	_, err := s.recordScreen(conv, m, sc)
	return err
}
