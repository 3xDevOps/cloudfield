// Package memory is team memory: short attributed notes that every run and
// member of a workspace can search and write, and the launch brief built
// from what members pinned. See docs/security.md for the trust tiers.
package memory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscan"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Store is what team memory reads and writes; *store.DB satisfies it.
type Store interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
	GetMember(ctx context.Context, id domain.MemberID) (*domain.Member, error)
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	InsertMemory(ctx context.Context, m *store.Memory, workspaces []domain.WorkspaceID) (bool, error)
	SupersedeMemory(ctx context.Context, old string, m *store.Memory, agent bool, vet func(old *store.Memory) error, workspaces []domain.WorkspaceID) (duplicate, movedPin bool, err error)
	SearchMemory(ctx context.Context, q store.MemoryQuery) ([]*store.Memory, error)
	TypedKnowledge(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID) ([]*store.KnowledgeItem, error)
	MatchKnowledge(ctx context.Context, workspace domain.WorkspaceID, member domain.MemberID, body string, workspaces []domain.WorkspaceID) (*store.KnowledgeMatch, error)
	DuplicateMemory(ctx context.Context, workspace domain.WorkspaceID, body string, workspaces []domain.WorkspaceID) (string, error)
	GetMemory(ctx context.Context, workspace domain.WorkspaceID, id string, workspaces []domain.WorkspaceID) (*store.Memory, []*store.Memory, error)
	PinMemory(ctx context.Context, workspace domain.WorkspaceID, id string, by domain.MemberID, scope store.MemoryScope, vet func(*store.Memory) error) (*store.Memory, error)
	UnpinMemory(ctx context.Context, workspace domain.WorkspaceID, id string, vet func(*store.Memory) error) (*store.Memory, error)
	DeleteMemory(ctx context.Context, workspace domain.WorkspaceID, id string, by domain.MemberID, vet func(*store.Memory) error) error
	DeleteMemoryByRun(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, by domain.MemberID, vet func(*store.Memory) error) ([]string, error)
	CountAgentNotesByRun(ctx context.Context, run domain.RunID) (int, error)
	ReadMemoryBrief(ctx context.Context, q store.MemoryBriefQuery) (*store.MemoryBrief, error)
	KnowledgeStore
}

type Config struct {
	Store Store
	// Self reads the row of the run that calls, which may be a spare
	// session no member can see; Store.GetRun when unset.
	Self func(context.Context, domain.RunID) (*domain.Run, error)
	// Bus carries memory.change events to the activity feed.
	Bus events.Bus
	// Log holds the run.diff snapshots whose HEAD an agent's note cites.
	Log events.EventLog
	// Removed, when set, runs after notes of workspace are removed, whose
	// removal purged the context packs that held them.
	Removed func(context.Context, domain.WorkspaceID)
}

type Service struct {
	cfg Config
	// carried hides from a reader the tasks carried sessions outside its
	// reach gave their subsessions; nil hides none.
	carried *carry.Service
	// agentWrites makes a run's note count and its next insert one step,
	// so concurrent adds from one run cannot pass its limit.
	agentWrites sync.Mutex
}

// SetCarriedReads sets what hides the tasks carried sessions gave their
// subsessions, before the service serves.
func (s *Service) SetCarriedReads(c *carry.Service) { s.carried = c }

func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Bus == nil || cfg.Log == nil {
		return nil, errors.New("memory: config: Store, Bus and Log are required")
	}
	if cfg.Self == nil {
		cfg.Self = cfg.Store.GetRun
	}
	return &Service{cfg: cfg}, nil
}

// frameTag matches the brief's own tag, so no note can open or close it.
var frameTag = regexp.MustCompile(`(?i)</?team-memory`)

// Add stores a member's note, pinning it when p.Pin is set.
func (s *Service) Add(ctx context.Context, member domain.MemberID, p protocol.MemoryAddParams) (protocol.MemoryAddResult, error) {
	return s.add(ctx, member, nil, p)
}

// add stores a note for member, or for run's agent when run is set. The
// checks run in a fixed order so a refusal names the first rule the note
// breaks: push permission, kind and caps, secrets, the brief's tag, the
// per-run limit, then what an agent may replace.
func (s *Service) add(ctx context.Context, member domain.MemberID, run *domain.Run, p protocol.MemoryAddParams) (protocol.MemoryAddResult, error) {
	const method = protocol.MethodMemoryAdd
	workspace := domain.WorkspaceID(p.WorkspaceID)
	actor, text, err := s.vet(ctx, member, run, p)
	if err != nil {
		return protocol.MemoryAddResult{}, err
	}
	note := &store.Memory{
		WorkspaceID: workspace, Kind: store.MemoryKind(p.Kind), Scope: store.MemoryScope(p.Scope),
		Source: store.MemoryFromMember, Body: text, Files: p.Files, AuthorID: member,
	}
	if run != nil {
		s.agentWrites.Lock()
		defer s.agentWrites.Unlock()
		var written int
		if written, err = s.cfg.Store.CountAgentNotesByRun(ctx, run.ID); err != nil {
			return protocol.MemoryAddResult{}, fail(method, err)
		}
		if written >= protocol.MemoryMaxAgentNotesPerRun {
			return protocol.MemoryAddResult{}, &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"memory.add: session %s already wrote %d notes, the most one session may write; ask a member to add more (cloudfield memory add)",
				run.ID, written)}
		}
		var head string
		if head, err = s.head(ctx, run); err != nil {
			return protocol.MemoryAddResult{}, fail(method, err)
		}
		note.Source, note.RunID, note.Harness, note.Commit = store.MemoryFromAgent, run.ID, run.Harness, head
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return protocol.MemoryAddResult{}, fail(method, err)
	}
	var duplicate, movedPin bool
	var replacedRun domain.RunID
	if p.Supersedes != "" {
		if err = s.visible(ctx, member, workspace, p.Supersedes, ""); err != nil {
			return protocol.MemoryAddResult{}, fail(method, err)
		}
		vet := mayChange(method, "replace", actor)
		if run != nil {
			vet = agentMayReplace(run)
		}
		duplicate, movedPin, err = s.cfg.Store.SupersedeMemory(ctx, p.Supersedes, note, run != nil, func(old *store.Memory) error {
			if old.ID == p.Supersedes {
				replacedRun = old.RunID
			}
			return vet(old)
		}, reach)
	} else {
		duplicate, err = s.cfg.Store.InsertMemory(ctx, note, reach)
	}
	if err != nil {
		return protocol.MemoryAddResult{}, fail(method, err)
	}
	var runID domain.RunID
	if run != nil {
		runID = run.ID
	}
	var warnings []string
	tell := func(run domain.RunID, action events.MemoryAction, id, what string) {
		warnings = append(warnings, s.changed(ctx, workspace, run, member, action, id, what)...)
	}
	if !duplicate {
		tell(runID, events.MemoryActionAdd, note.ID, note.ID+" was added")
	}
	if p.Supersedes != "" {
		tell(replacedRun, events.MemoryActionSupersede, p.Supersedes, p.Supersedes+" was replaced")
		if movedPin && !p.Pin {
			tell(note.RunID, events.MemoryActionPin, note.ID, "the pin moved to "+note.ID)
		}
	}
	item := protocol.MemoryItemFromStore(note)
	if p.Pin {
		pinned, pinErr := s.pin(ctx, member, protocol.MemoryPinParams{WorkspaceID: string(workspace), ID: note.ID, Scope: p.Scope})
		if pinErr != nil {
			rpcErr := fail(protocol.MethodMemoryPin, pinErr)
			return protocol.MemoryAddResult{}, &protocol.Error{Code: rpcErr.Code,
				Message: fmt.Sprintf("memory.add: %s is stored but not pinned: %s", note.ID, rpcErr.Message)}
		}
		tell(pinned.RunID, events.MemoryActionPin, pinned.ID, pinned.ID+" was pinned")
		item = protocol.MemoryItemFromStore(pinned)
	}
	similar, err := s.similar(ctx, member, workspace, item.ID, text)
	if err != nil {
		warnings = append(warnings, "similar notes could not be listed: "+err.Error())
	}
	return protocol.MemoryAddResult{Item: item, Duplicate: duplicate, Similar: similar, Warnings: warnings}, nil
}

// vet runs the checks of add before anything is stored and returns the
// actor and the note's trimmed text.
func (s *Service) vet(ctx context.Context, member domain.MemberID, run *domain.Run, p protocol.MemoryAddParams) (*domain.Member, string, error) {
	const method = protocol.MethodMemoryAdd
	workspace := domain.WorkspaceID(p.WorkspaceID)
	if workspace == "" {
		return nil, "", invalid(method, "workspace is required")
	}
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return nil, "", fail(method, err)
	}
	text := strings.TrimSpace(p.Text)
	if err = checkNote(p.Kind, p.Scope, text, p.Files); err != nil {
		return nil, "", err
	}
	if run != nil && p.Pin {
		return nil, "", &protocol.Error{Code: protocol.CodeDenied,
			Message: "memory.add: agents cannot pin notes; ask a member to pin it (cloudfield memory pin ID)"}
	}
	if hits := secretscan.Scan("", []byte(strings.Join(append([]string{text}, p.Files...), "\n"))); len(hits) > 0 {
		return nil, "", &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"memory.add: rejected, gitleaks rule %s at %s; remove the secret and retry", hits[0].Kind, hits[0].Location)}
	}
	if frameTag.MatchString(text) {
		return nil, "", &protocol.Error{Code: protocol.CodeDenied,
			Message: "memory.add: rejected, a note cannot contain <team-memory; remove it and retry"}
	}
	return actor, text, nil
}

// Check is what Add would do with p for member, storing nothing: Add's
// refusal, or the id of the note Add would return as a duplicate, empty
// when it would add one.
func (s *Service) Check(ctx context.Context, member domain.MemberID, p protocol.MemoryAddParams) (string, error) {
	_, text, err := s.vet(ctx, member, nil, p)
	if err != nil {
		return "", err
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return "", fail(protocol.MethodMemoryAdd, err)
	}
	id, err := s.cfg.Store.DuplicateMemory(ctx, domain.WorkspaceID(p.WorkspaceID), text, reach)
	if err != nil {
		return "", fail(protocol.MethodMemoryAdd, err)
	}
	return id, nil
}

// checkNote enforces the note's kind and caps. Outcome notes come only
// from run reports.
func checkNote(kind, scope, text string, files []string) error {
	const method = protocol.MethodMemoryAdd
	switch kind {
	case protocol.MemoryKindDecision, protocol.MemoryKindConvention, protocol.MemoryKindGotcha, protocol.MemoryKindPreference:
	default:
		return invalid(method, fmt.Sprintf("kind must be decision, convention, gotcha or preference; got %q", kind))
	}
	switch scope {
	case "", protocol.MemoryScopeWorkspace, protocol.MemoryScopeMember:
	default:
		return invalid(method, fmt.Sprintf("scope must be workspace or member; got %q", scope))
	}
	if text == "" {
		return invalid(method, "text is required")
	}
	if len(text) > protocol.MemoryMaxBodyBytes {
		return invalid(method, fmt.Sprintf("text is %d bytes; a note holds at most %d", len(text), protocol.MemoryMaxBodyBytes))
	}
	if strings.ContainsRune(text, 0) {
		return invalid(method, "text contains a NUL byte; a note cannot hold one")
	}
	if len(files) > protocol.MemoryMaxFiles {
		return invalid(method, fmt.Sprintf("%d files cited; a note cites at most %d", len(files), protocol.MemoryMaxFiles))
	}
	for i, file := range files {
		if len(file) > protocol.MemoryMaxFileBytes {
			return invalid(method, fmt.Sprintf("file %d is %d bytes; a cited path holds at most %d", i+1, len(file), protocol.MemoryMaxFileBytes))
		}
		if strings.TrimSpace(file) == "" || strings.ContainsAny(file, "\r\n") {
			return invalid(method, fmt.Sprintf("file %q must be one non-empty line", file))
		}
	}
	return nil
}

// agentMayReplace lets run's agent replace only another agent's unpinned
// workspace note, or a member note run wrote itself; anything a member
// wrote, answered or pinned stays theirs to change.
func agentMayReplace(run *domain.Run) func(*store.Memory) error {
	return func(old *store.Memory) error {
		var standing string
		switch {
		case old.PinnedAt != nil:
			standing = "is pinned by " + name(old.PinnedByName, string(old.PinnedBy))
		case old.Source == store.MemoryFromAgent && (old.Scope != store.MemoryScopeMember || old.RunID == run.ID):
			return nil
		case old.Source == store.MemoryFromAgent:
			standing = "is a member note of " + name(old.AuthorName, string(old.AuthorID)) + " from session " + string(old.RunID)
		case old.Source == store.MemoryFromReport:
			standing = "is the outcome of session " + string(old.RunID)
		default:
			standing = "was written by " + name(old.AuthorName, string(old.AuthorID))
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"memory.add: %s %s; ask a member to replace it (cloudfield memory add --supersedes %s)", old.ID, standing, old.ID)}
	}
}

// mayChange lets actor change a member note only when it is theirs (see
// store.Memory.Owner). The workspace's admins and workspace notes are
// unrestricted.
func mayChange(method, verb string, actor *domain.Member) func(*store.Memory) error {
	return func(n *store.Memory) error {
		if n.Scope != store.MemoryScopeMember || adminIn(actor, n.WorkspaceID) || n.Owner() == actor.ID {
			return nil
		}
		return denyOwner(method, verb, n)
	}
}

// mayPin is mayChange for a pin into scope, which makes a member-scope
// pin the actor's: only a workspace note's author may take it for
// themselves, and no one, admins included, takes another member's note.
func mayPin(method, scope string, actor *domain.Member) func(*store.Memory) error {
	owns := mayChange(method, "pin", actor)
	return func(n *store.Memory) error {
		if cmp.Or(scope, string(n.Scope)) != protocol.MemoryScopeMember {
			return owns(n)
		}
		switch {
		case n.Scope == store.MemoryScopeMember && n.Owner() != actor.ID:
			return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf("%s: permission denied: only the owner of member note %s can pin it for themselves", method, n.ID)}
		case n.Scope == store.MemoryScopeWorkspace && n.AuthorNow != actor.ID && !adminIn(actor, n.WorkspaceID):
			return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
				"%s: permission denied: %s is a workspace note by %s; only they or an admin may pin it for themselves",
				method, n.ID, name(n.AuthorName, string(n.AuthorID)))}
		}
		return nil
	}
}

func adminIn(m *domain.Member, ws domain.WorkspaceID) bool {
	role, _ := permissions.ActorOf(m).RoleIn(ws)
	return role == domain.RoleAdmin
}

func denyOwner(method, verb string, n *store.Memory) error {
	var ownerName string
	switch {
	case n.PinnedAt != nil:
		ownerName = n.PinnedByName
	case n.AuthorNow == n.AuthorID:
		ownerName = n.AuthorName
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
		"%s: permission denied: %s is a member note of %s; only they or an admin may %s it", method, n.ID, name(ownerName, string(n.Owner())), verb)}
}

func name(display, id string) string {
	if display != "" {
		return display
	}
	return id
}

// head is the run checkout's HEAD at its latest run.diff snapshot, empty
// before the first one. A run's extra repositories publish run.diff under its
// ID too, so it pages back past theirs.
func (s *Service) head(ctx context.Context, run *domain.Run) (string, error) {
	before, err := s.cfg.Log.LastSeq(ctx)
	if err != nil {
		return "", fmt.Errorf("read the latest diff of session %s: %w", run.ID, err)
	}
	filter := events.Filter{Workspace: run.WorkspaceID, Run: run.ID, Types: []events.Type{events.TypeRunDiff}}
	for before++; ; {
		diffs, err := s.cfg.Log.ReadBefore(ctx, filter, 0, before, headDiffPage)
		if err != nil {
			return "", fmt.Errorf("read the latest diff of session %s: %w", run.ID, err)
		}
		for _, event := range diffs {
			if diff, ok := event.Payload.(events.RunDiffPayload); ok && diff.Repo == "" && diff.NotCurrent == nil {
				return diff.Head, nil
			}
		}
		if len(diffs) < headDiffPage {
			return "", nil
		}
		before = diffs[len(diffs)-1].Seq
	}
}

const headDiffPage = 32

// similar is the best live matches for text other than the note itself
// that member reads.
func (s *Service) similar(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, self, text string) ([]protocol.MemoryItem, error) {
	reach, err := s.reach(ctx, member)
	if err != nil {
		return nil, err
	}
	hits, err := s.cfg.Store.SearchMemory(ctx, store.MemoryQuery{Workspace: workspace, Workspaces: reach, Words: text, Limit: protocol.MemoryMaxSimilar + 1})
	if err != nil {
		return nil, err
	}
	var out []protocol.MemoryItem
	for _, hit := range hits {
		if hit.ID != self && len(out) < protocol.MemoryMaxSimilar {
			out = append(out, protocol.MemoryItemFromStore(hit))
		}
	}
	return out, nil
}

// Search lists the workspace's notes matching p that member reads, best
// first. Every member may read team memory, so it checks no permission.
func (s *Service) Search(ctx context.Context, member domain.MemberID, p protocol.MemorySearchParams) (protocol.MemorySearchResult, error) {
	const method = protocol.MethodMemorySearch
	if p.WorkspaceID == "" {
		return protocol.MemorySearchResult{}, invalid(method, "workspace is required")
	}
	switch p.Kind {
	case "", protocol.MemoryKindDecision, protocol.MemoryKindConvention, protocol.MemoryKindGotcha,
		protocol.MemoryKindPreference, protocol.MemoryKindOutcome:
	default:
		return protocol.MemorySearchResult{}, invalid(method,
			fmt.Sprintf("kind must be decision, convention, gotcha, preference or outcome; got %q", p.Kind))
	}
	switch p.Source {
	case "", protocol.MemorySourceAgent, protocol.MemorySourceMember, protocol.MemorySourceReport, protocol.MemorySourceAnswer:
	default:
		return protocol.MemorySearchResult{}, invalid(method, fmt.Sprintf("source must be agent, member, report or answer; got %q", p.Source))
	}
	if p.Limit == 0 {
		p.Limit = protocol.MemorySearchLimit
	}
	if p.Limit < 0 || p.Limit > protocol.MemorySearchMaxLimit {
		return protocol.MemorySearchResult{}, invalid(method,
			fmt.Sprintf("limit must be between 1 and %d; got %d", protocol.MemorySearchMaxLimit, p.Limit))
	}
	var page *store.MemoryPage
	limit := p.Limit
	if p.Cursor != nil {
		if p.Words != "" || p.File != "" {
			return protocol.MemorySearchResult{}, invalid(method, "cursor cannot be combined with words or file")
		}
		page = &store.MemoryPage{}
		if *p.Cursor != "" {
			stamp, id, _ := strings.Cut(*p.Cursor, ":")
			created, err := strconv.ParseInt(stamp, 10, 64)
			if err != nil || id == "" {
				return protocol.MemorySearchResult{}, invalid(method, "invalid cursor")
			}
			page.Created, page.ID = created, id
		}
		limit++
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return protocol.MemorySearchResult{}, fail(method, err)
	}
	notes, err := s.cfg.Store.SearchMemory(ctx, store.MemoryQuery{Workspace: domain.WorkspaceID(p.WorkspaceID), Workspaces: reach,
		Words: p.Words, Kind: store.MemoryKind(p.Kind), Source: store.MemorySource(p.Source), File: strings.TrimSpace(p.File),
		All: p.All, Replaced: p.Replaced, Pinned: p.Pinned, Limit: limit, Page: page})
	if err != nil {
		return protocol.MemorySearchResult{}, fail(method, err)
	}
	var next *string
	if page != nil {
		next = new(string)
		if len(notes) > p.Limit {
			notes = notes[:p.Limit]
			last := notes[len(notes)-1]
			*next = strconv.FormatInt(last.CreatedAt.UnixNano(), 10) + ":" + last.ID
		}
	}
	return protocol.MemorySearchResult{Items: items(notes), NextCursor: next}, nil
}

// Show returns one note and its supersede chain as member reads them.
func (s *Service) Show(ctx context.Context, member domain.MemberID, p protocol.MemoryShowParams) (protocol.MemoryShowResult, error) {
	const method = protocol.MethodMemoryShow
	if p.WorkspaceID == "" || p.ID == "" {
		return protocol.MemoryShowResult{}, invalid(method, "workspace and note ID are required")
	}
	reach, err := s.reach(ctx, member)
	if err != nil {
		return protocol.MemoryShowResult{}, fail(method, err)
	}
	note, chain, err := s.cfg.Store.GetMemory(ctx, domain.WorkspaceID(p.WorkspaceID), p.ID, reach)
	if err != nil {
		return protocol.MemoryShowResult{}, fail(method, err)
	}
	return protocol.MemoryShowResult{Item: protocol.MemoryItemFromStore(note), Chain: items(chain)}, nil
}

// Typed is the live items member typed in the workspaces they reach,
// oldest first, read as Search reads notes.
func (s *Service) Typed(ctx context.Context, member domain.MemberID) ([]*store.KnowledgeItem, error) {
	reach, err := s.reach(ctx, member)
	if err != nil {
		return nil, err
	}
	return s.cfg.Store.TypedKnowledge(ctx, member, reach)
}

// Match is the knowledge item or removal record member can see that a
// note of text in workspace would duplicate or bring back, nil for none.
func (s *Service) Match(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, text string) (*store.KnowledgeMatch, error) {
	reach, err := s.reach(ctx, member)
	if err != nil {
		return nil, err
	}
	return s.cfg.Store.MatchKnowledge(ctx, workspace, member, text, reach)
}

// Pin puts a note into briefs: every member's, or with scope member only
// member's own.
func (s *Service) Pin(ctx context.Context, member domain.MemberID, p protocol.MemoryPinParams) (protocol.MemoryPinResult, error) {
	note, err := s.pin(ctx, member, p)
	if err != nil {
		return protocol.MemoryPinResult{}, err
	}
	warnings := s.changed(ctx, domain.WorkspaceID(p.WorkspaceID), note.RunID, member, events.MemoryActionPin, note.ID, note.ID+" was pinned")
	return protocol.MemoryPinResult{Item: protocol.MemoryItemFromStore(note), Warnings: warnings}, nil
}

// pin stores the pin without publishing its memory.change event.
func (s *Service) pin(ctx context.Context, member domain.MemberID, p protocol.MemoryPinParams) (*store.Memory, error) {
	const method = protocol.MethodMemoryPin
	if p.WorkspaceID == "" || p.ID == "" {
		return nil, invalid(method, "workspace and note ID are required")
	}
	switch p.Scope {
	case "", protocol.MemoryScopeWorkspace, protocol.MemoryScopeMember:
	default:
		return nil, invalid(method, fmt.Sprintf("scope must be workspace or member; got %q", p.Scope))
	}
	workspace := domain.WorkspaceID(p.WorkspaceID)
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return nil, fail(method, err)
	}
	if err = s.visible(ctx, member, workspace, p.ID, ""); err != nil {
		return nil, fail(method, err)
	}
	note, err := s.cfg.Store.PinMemory(ctx, workspace, p.ID, member, store.MemoryScope(p.Scope), mayPin(method, p.Scope, actor))
	if err != nil {
		return nil, fail(method, err)
	}
	return note, nil
}

func (s *Service) Unpin(ctx context.Context, member domain.MemberID, p protocol.MemoryUnpinParams) (protocol.MemoryUnpinResult, error) {
	const method = protocol.MethodMemoryUnpin
	if p.WorkspaceID == "" || p.ID == "" {
		return protocol.MemoryUnpinResult{}, invalid(method, "workspace and note ID are required")
	}
	workspace := domain.WorkspaceID(p.WorkspaceID)
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return protocol.MemoryUnpinResult{}, fail(method, err)
	}
	if err = s.visible(ctx, member, workspace, p.ID, ""); err != nil {
		return protocol.MemoryUnpinResult{}, fail(method, err)
	}
	note, err := s.cfg.Store.UnpinMemory(ctx, workspace, p.ID, mayChange(method, "unpin", actor))
	if err != nil {
		return protocol.MemoryUnpinResult{}, fail(method, err)
	}
	warnings := s.changed(ctx, workspace, note.RunID, member, events.MemoryActionUnpin, note.ID, note.ID+" was unpinned")
	return protocol.MemoryUnpinResult{Item: protocol.MemoryItemFromStore(note), Warnings: warnings}, nil
}

// MayRemove refuses, as Remove would, member's removal of note id in
// workspace, removing nothing.
func (s *Service) MayRemove(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, id string) error {
	const method = protocol.MethodMemoryRm
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return fail(method, err)
	}
	if err = s.visible(ctx, member, workspace, id, ""); err != nil {
		return fail(method, err)
	}
	note, _, err := s.cfg.Store.GetMemory(ctx, workspace, id, nil)
	if err != nil {
		return fail(method, err)
	}
	return mayChange(method, "remove", actor)(note)
}

// Remove deletes one note, or every note p.RunID wrote, and returns the
// IDs it deleted.
func (s *Service) Remove(ctx context.Context, member domain.MemberID, p protocol.MemoryRmParams) (protocol.MemoryRmResult, error) {
	const method = protocol.MethodMemoryRm
	if p.WorkspaceID == "" || (p.ID == "") == (p.RunID == "") {
		return protocol.MemoryRmResult{}, invalid(method, "workspace and exactly one of a note ID or a session are required")
	}
	workspace := domain.WorkspaceID(p.WorkspaceID)
	actor, err := s.authorize(ctx, member, workspace)
	if err != nil {
		return protocol.MemoryRmResult{}, fail(method, err)
	}
	if err = s.visible(ctx, member, workspace, p.ID, domain.RunID(p.RunID)); err != nil {
		return protocol.MemoryRmResult{}, fail(method, err)
	}
	// The removed notes' session, so their memory.change events reach only
	// those who reach it, as the notes did.
	ids, source, may := []string{p.ID}, domain.RunID(p.RunID), mayChange(method, "remove", actor)
	if p.RunID != "" {
		ids, err = s.cfg.Store.DeleteMemoryByRun(ctx, workspace, source, member, may)
	} else {
		err = s.cfg.Store.DeleteMemory(ctx, workspace, p.ID, member, func(n *store.Memory) error {
			source = n.RunID
			return may(n)
		})
	}
	if err != nil {
		return protocol.MemoryRmResult{}, fail(method, err)
	}
	if ids == nil {
		ids = []string{}
	}
	if len(ids) > 0 && s.cfg.Removed != nil {
		s.cfg.Removed(ctx, workspace)
	}
	var warnings []string
	for _, id := range ids {
		warnings = append(warnings, s.changed(ctx, workspace, source, member, events.MemoryActionRm, id, id+" was removed")...)
	}
	return protocol.MemoryRmResult{IDs: ids, Warnings: warnings}, nil
}

// authorize re-reads member on every write, so a role change applies to
// the next call.
func (s *Service) authorize(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*domain.Member, error) {
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return nil, err
	}
	return m, permissions.Check(permissions.Push, permissions.ActorOf(m), permissions.Target{Workspace: workspace})
}

// visible answers a note, or the notes of a session, that member cannot see
// exactly as one that does not exist, before anything is changed: a note
// of a session with a workspace they do not reach is not theirs to touch.
func (s *Service) visible(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID, note string, run domain.RunID) error {
	reach, err := s.reach(ctx, member)
	if err != nil || reach == nil {
		return err
	}
	if note != "" {
		_, _, err = s.cfg.Store.GetMemory(ctx, workspace, note, reach)
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		// Only a session outcome no note made falls back to its item's
		// reach; a note hidden from member stays not found.
		if _, _, noteErr := s.cfg.Store.GetMemory(ctx, workspace, note, nil); !errors.Is(noteErr, store.ErrNotFound) {
			if noteErr != nil {
				return noteErr
			}
			return err
		}
		item, _, itemErr := s.cfg.Store.GetKnowledge(ctx, workspace, note, reach)
		switch {
		case errors.Is(itemErr, store.ErrNotFound):
			return err
		case itemErr != nil:
			return itemErr
		case item.NoteKind != store.MemoryOutcome:
			return err
		}
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	for _, ws := range append([]domain.WorkspaceID{r.WorkspaceID}, r.ExtraWorkspaces()...) {
		if !slices.Contains(reach, ws) {
			return store.ErrNotFound
		}
	}
	return nil
}

// reach is the workspaces every one of members reaches, nil when they are
// all super admins, who reach every workspace: a note of a session with a
// workspace outside them, and the session itself, do not exist for them.
func (s *Service) reach(ctx context.Context, members ...domain.MemberID) ([]domain.WorkspaceID, error) {
	var actors []permissions.Actor
	for _, id := range members {
		m, err := s.cfg.Store.GetMember(ctx, id)
		if err != nil {
			return nil, err
		}
		if actor := permissions.ActorOf(m); actor.Role != domain.RoleSuperAdmin {
			actors = append(actors, actor)
		}
	}
	if len(actors) == 0 {
		return nil, nil
	}
	out := []domain.WorkspaceID{}
	for _, set := range []map[domain.WorkspaceID]bool{actors[0].Access.Owned, actors[0].Access.Granted} {
		for ws := range set {
			if slices.ContainsFunc(actors, func(a permissions.Actor) bool { return !a.Reaches(ws) }) {
				continue
			}
			out = append(out, ws)
		}
	}
	return out, nil
}

// changed records a stored change of note id for the activity feed. run is
// the run whose agent acted, empty for a member. The change is already
// stored, so a failed publish comes back as a warning, never as an error
// that invites a retry. The warning says "may": a publish can fail after
// its event row committed, so Activity may still show the change.
func (s *Service) changed(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, actor domain.MemberID, action events.MemoryAction, id, what string) []string {
	if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: workspace, RunID: run, ActorID: actor,
		Payload: events.MemoryChangePayload{Action: action, NoteID: id, ActorID: actor}}); err != nil {
		return []string{fmt.Sprintf("Activity may not show that %s: %v", what, err)}
	}
	return nil
}

func items(notes []*store.Memory) []protocol.MemoryItem {
	out := make([]protocol.MemoryItem, 0, len(notes))
	for _, n := range notes {
		out = append(out, protocol.MemoryItemFromStore(n))
	}
	return out
}

func invalid(method, msg string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": " + msg}
}

// fail gives err its wire code and names the method, so the run socket
// and the control channel report it alike.
func fail(method string, err error) *protocol.Error {
	var rpcErr *protocol.Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	var budget *store.MemoryPinBudgetError
	code := protocol.CodeInternal
	switch {
	case errors.Is(err, permissions.ErrNoAccess):
		code, err = protocol.CodeNotFound, store.ErrNotFound
	case errors.Is(err, permissions.ErrDenied):
		code = protocol.CodeDenied
	case errors.Is(err, store.ErrNotFound):
		code = protocol.CodeNotFound
	case errors.Is(err, store.ErrConflict), errors.As(err, &budget):
		code = protocol.CodeConflict
	}
	return &protocol.Error{Code: code, Message: method + ": " + err.Error()}
}
