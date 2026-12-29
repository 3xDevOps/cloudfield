package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/memfile"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// MemoryIndex is what MEMORY.md is rendered from: the member's entries,
// changes and rules (M-02's and M-07's store methods) and the records
// that say what the Assistant may do now. Every method takes the member
// first and reads only that member's rows.
type MemoryIndex interface {
	ListMemoryEntries(ctx context.Context, member domain.MemberID, q memstore.List) ([]memstore.Entry, memstore.Page, error)
	MemoryChangesSince(ctx context.Context, member domain.MemberID, t time.Time) ([]memfile.Change, error)
	SetUnloadedRules(ctx context.Context, member domain.MemberID, ids []string) error
	// MemoryRules are the member's active rules, held ones included.
	MemoryRules(ctx context.Context, member domain.MemberID) ([]memfile.Rule, error)
	ReachedWorkspaces(ctx context.Context, member domain.MemberID) ([]domain.WorkspaceID, error)
	GetPause(ctx context.Context, member domain.MemberID) (*store.Pause, error)
	DelegateAuthority(ctx context.Context, member domain.MemberID, workspace domain.WorkspaceID) (*store.Authority, error)
	AssistantRules(ctx context.Context, member domain.MemberID) ([]store.AssistantRule, error)
	AssistantSettings(ctx context.Context, member domain.MemberID) (store.AssistantSettings, error)
}

// memoryFiles writes each member's MEMORY.md and the instruction files
// that carry it. One render per member runs at a time.
type memoryFiles struct {
	index MemoryIndex
	dir   string
	// switchOn is -assistant-memory.
	switchOn bool
	now      func() time.Time
	locks    sync.Map // domain.MemberID -> *sync.Mutex
}

// memoryContext is one agent session's view of MEMORY.md: what its render
// held, the last change it was told of, and the rules it has read.
type memoryContext struct {
	mode memfile.Mode

	mu          sync.Mutex
	deliveredAt time.Time
	loaded      map[string]bool
}

func (f *memoryFiles) lock(member domain.MemberID) func() {
	l, _ := f.locks.LoadOrStore(member, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// mode says what the member's file holds; ok false means no file: the
// switch is off and the member saved no rule while it was on.
func (f *memoryFiles) mode(rules []memfile.Rule, memoryOff bool) (memfile.Mode, bool) {
	switch {
	case !f.switchOn:
		return memfile.ModeSwitchOff, slices.ContainsFunc(rules, func(r memfile.Rule) bool { return !r.FromPreference })
	case memoryOff:
		return memfile.ModeMemoryOff, true
	}
	return memfile.ModeOn, true
}

// open renders and writes the member's files for a new agent session and
// returns its context, nil when no file applies; turnKind is "open" or
// "wake".
func (f *memoryFiles) open(ctx context.Context, member domain.MemberID, memoryOff bool, turnKind string) (*memoryContext, error) {
	defer f.lock(member)()
	now := f.now()
	mode, file, ok, err := f.render(ctx, member, memoryOff, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, f.plain(member)
	}
	if err = f.write(ctx, member, file, turnKind, true); err != nil {
		return nil, err
	}
	loaded := make(map[string]bool, len(file.Loaded))
	for _, id := range file.Loaded {
		loaded[id] = true
	}
	return &memoryContext{mode: mode, deliveredAt: now, loaded: loaded}, nil
}

// rewrite renders the member's files again without starting a context,
// so words just forgotten leave every file before the Forget returns. The
// rules left out stay those of the last context opened, which is what the
// running conversation loaded.
func (f *memoryFiles) rewrite(ctx context.Context, member domain.MemberID, memoryOff bool) error {
	defer f.lock(member)()
	_, file, ok, err := f.render(ctx, member, memoryOff, f.now())
	if err != nil {
		return err
	}
	if !ok {
		return f.plain(member)
	}
	return f.write(ctx, member, file, "forget", false)
}

// plain writes today's instruction files and removes a MEMORY.md left
// from an earlier render.
func (f *memoryFiles) plain(member domain.MemberID) error {
	dir := scheduler.AssistantInstructionsDir(f.dir, member)
	if err := writePlainInstructions(dir); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "MEMORY.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("assistant: remove MEMORY.md: %w", err)
	}
	return nil
}

func writePlainInstructions(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("assistant: create the instructions directory: %w", err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(Instructions), 0o644); err != nil {
			return fmt.Errorf("assistant: write %s: %w", name, err)
		}
	}
	return nil
}

func (f *memoryFiles) render(ctx context.Context, member domain.MemberID, memoryOff bool, now time.Time) (memfile.Mode, memfile.File, bool, error) {
	rules, err := f.index.MemoryRules(ctx, member)
	if err != nil {
		return 0, memfile.File{}, false, fmt.Errorf("assistant: read rules for MEMORY.md: %w", err)
	}
	mode, ok := f.mode(rules, memoryOff)
	if !ok {
		return mode, memfile.File{}, false, nil
	}
	in := memfile.Input{Mode: mode, BuiltAt: now, Rules: rules}
	if in.Workspaces, err = f.workspaces(ctx, member); err != nil {
		return mode, memfile.File{}, false, err
	}
	if in.Authority, err = f.authority(ctx, member, in.Workspaces, now); err != nil {
		return mode, memfile.File{}, false, err
	}
	if mode == memfile.ModeOn {
		if in.Entries, err = f.entries(ctx, member); err != nil {
			return mode, memfile.File{}, false, err
		}
	}
	return mode, memfile.Render(in), true, nil
}

func (f *memoryFiles) write(ctx context.Context, member domain.MemberID, file memfile.File, turnKind string, opens bool) error {
	dir := scheduler.AssistantInstructionsDir(f.dir, member)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("assistant: create the instructions directory: %w", err)
	}
	if err := memfile.WriteFiles(dir, Instructions, file.Text); err != nil {
		return fmt.Errorf("assistant: %w", err)
	}
	if opens {
		if err := f.index.SetUnloadedRules(ctx, member, file.Unloaded); err != nil {
			return fmt.Errorf("assistant: record rules left out of MEMORY.md: %w", err)
		}
	}
	slog.Info("assistant memory", "member", member, "turn_kind", turnKind, "bytes", len(file.Text), "rules", len(file.Loaded),
		"entries", file.Entries, "unloaded_rules", len(file.Unloaded))
	return nil
}

func (f *memoryFiles) entries(ctx context.Context, member domain.MemberID) ([]memstore.Entry, error) {
	var out []memstore.Entry
	q := memstore.List{State: memstore.StateActive, Audience: memstore.AudienceStanding, Limit: memstore.MaxActiveEntries}
	for {
		page, next, err := f.index.ListMemoryEntries(ctx, member, q)
		if err != nil {
			return nil, fmt.Errorf("assistant: read entries for MEMORY.md: %w", err)
		}
		out = append(out, page...)
		if next.Next == "" {
			return out, nil
		}
		q.Cursor = next.Next
	}
}

func (f *memoryFiles) workspaces(ctx context.Context, member domain.MemberID) ([]domain.WorkspaceID, error) {
	ws, err := f.index.ReachedWorkspaces(ctx, member)
	if err != nil {
		return nil, fmt.Errorf("assistant: read workspaces for MEMORY.md: %w", err)
	}
	return ws, nil
}

// authority states the records as they are now. A grant's line names the
// capabilities it holds apart from a Pause, which has its own line.
func (f *memoryFiles) authority(ctx context.Context, member domain.MemberID, workspaces []domain.WorkspaceID, now time.Time) (memfile.Authority, error) {
	var a memfile.Authority
	pause, err := f.index.GetPause(ctx, member)
	if err != nil {
		return a, fmt.Errorf("assistant: read the pause for MEMORY.md: %w", err)
	}
	if pause != nil {
		a.PausedSince = pause.PausedAt
	}
	for _, ws := range workspaces {
		auth, aerr := f.index.DelegateAuthority(ctx, member, ws)
		if errors.Is(aerr, store.ErrNotFound) {
			continue
		} else if aerr != nil {
			return a, fmt.Errorf("assistant: read the grant for MEMORY.md: %w", aerr)
		}
		if auth.Grant == nil {
			continue
		}
		unpaused := *auth
		unpaused.Pause = nil
		g := memfile.Grant{Workspace: ws, Version: auth.Grant.Version}
		for _, c := range grant.Grantable() {
			if c != store.CapObserve && grant.Holds(&unpaused, ws, c, now).Kind == grant.Pass {
				g.Capabilities = append(g.Capabilities, string(c))
			}
		}
		if len(g.Capabilities) == 0 {
			continue
		}
		if auth.Grant.ExpiresAt != nil {
			g.Until = *auth.Grant.ExpiresAt
		}
		a.Grants = append(a.Grants, g)
	}
	rules, err := f.index.AssistantRules(ctx, member)
	if err != nil {
		return a, fmt.Errorf("assistant: read approval rules for MEMORY.md: %w", err)
	}
	a.ApprovalRules = len(rules)
	settings, err := f.index.AssistantSettings(ctx, member)
	if err != nil {
		return a, fmt.Errorf("assistant: read settings for MEMORY.md: %w", err)
	}
	a.AutoApproval = settings.AutoApprove
	return a, nil
}

// delta takes the changes context c has not been told of, as the block to
// send, and records them as told, the rules it shows joining c's loaded
// set; restore undoes that for a prompt that was not sent.
func (f *memoryFiles) delta(ctx context.Context, c *memoryContext, member domain.MemberID, memoryOff bool) (string, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changes, err := f.index.MemoryChangesSince(ctx, member, c.deliveredAt)
	if err != nil {
		return "", nil, fmt.Errorf("assistant: read memory changes: %w", err)
	}
	if len(changes) == 0 {
		return "", func() {}, nil
	}
	workspaces, err := f.workspaces(ctx, member)
	if err != nil {
		return "", nil, err
	}
	mode := c.mode
	if mode == memfile.ModeOn && memoryOff {
		mode = memfile.ModeMemoryOff
	}
	d := memfile.RenderDelta(changes, mode, workspaces)
	before := c.deliveredAt
	for _, ch := range changes {
		if ch.At.After(c.deliveredAt) {
			c.deliveredAt = ch.At
		}
	}
	after := c.deliveredAt
	var added []string
	for _, id := range d.Shown {
		if !c.loaded[id] {
			c.loaded[id] = true
			added = append(added, id)
		}
	}
	restore := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.deliveredAt.Equal(after) {
			c.deliveredAt = before
		}
		for _, id := range added {
			delete(c.loaded, id)
		}
	}
	return d.Text, restore, nil
}

// Loaded says whether the context has read rule id, in its MEMORY.md or a
// delta block since.
func (c *memoryContext) Loaded(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loaded[id]
}
