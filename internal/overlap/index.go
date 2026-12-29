// Package overlap is the conflict radar: an in-memory index of which
// active runs are touching which files, built from the run.diff snapshots
// on the event bus. It is early warning only - nothing here pauses,
// queues, locks, or refuses anything.
package overlap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// RunLookup resolves the currently active runs; satisfied by store.Store.
type RunLookup interface {
	ListActiveRuns(ctx context.Context) ([]*domain.Run, error)
}

// SeqSource reports the newest persisted event sequence; satisfied by
// events.EventLog. Its value at Start marks where replayed history ends
// and live events begin. Nil means the bus has no log, so there is no
// history to replay.
type SeqSource interface {
	LastSeq(ctx context.Context) (uint64, error)
}

// Peer is one other active run touching files a run also touches.
type Peer struct {
	RunID    domain.RunID
	MemberID domain.MemberID
	Files    []string
}

// Entry is one run's full overlap set. Every overlapping pair appears
// from both sides, so callers can key entries by RunID alone.
type Entry struct {
	RunID domain.RunID
	With  []Peer
}

// runState is what the index knows about one run: the workspace whose
// repository its files belong to and that its overlap changes are
// published under, and the files its last diff snapshot reported. live
// goes false on a failed snapshot or terminal status; the entry survives
// until its overlap has been announced as cleared. An empty workspace
// means the diff event carried no scope, and the run is left out of the
// overlap view rather than matched against unrelated repositories.
type runState struct {
	workspace  domain.WorkspaceID
	files      map[string]string // immutable path -> change kind
	base, tree string
	revision   uint64
	live       bool
}

// Index tracks file overlap across active runs. It consumes run.diff
// (each snapshot carries a run's whole file set, so the newest one is the
// whole truth) and run.status (a terminal run stops overlapping).
type Index struct {
	bus  events.Bus
	runs RunLookup
	log  SeqSource

	// rebuildUpto is the log head at Start. Events at or below it are
	// replayed history; only run() reads it, after Start wrote it.
	rebuildUpto uint64

	mu        sync.Mutex
	state     map[domain.RunID]*runState
	revision  uint64
	announced map[domain.RunID]events.OverlapPayload
	sub       events.Subscription
	closed    bool

	wg sync.WaitGroup
}

// NewIndex builds an index; call Start to begin consuming events. log is
// the bus's event log, used only to find where its history ends; nil when
// the bus has none.
func NewIndex(bus events.Bus, runs RunLookup, log SeqSource) *Index {
	return &Index{
		bus:       bus,
		runs:      runs,
		log:       log,
		state:     make(map[domain.RunID]*runState),
		announced: make(map[domain.RunID]events.OverlapPayload),
	}
}

// Start subscribes to the diff and status streams and begins consuming.
// ctx bounds only the setup; the index runs until Close.
func (i *Index) Start(ctx context.Context) error {
	if i.log != nil {
		last, err := i.log.LastSeq(ctx)
		if err != nil {
			return fmt.Errorf("overlap: read log head: %w", err)
		}
		i.rebuildUpto = last
	}
	sub, err := i.subscribe(ctx, 0)
	if err != nil {
		return err
	}
	i.mu.Lock()
	i.sub = sub
	i.mu.Unlock()
	i.wg.Add(1)
	go i.run()
	return nil
}

// subscribe replays from afterSeq. At Start that is zero - the index
// holds no durable state, so a full replay of run.diff is a full rebuild.
// After dropped events it is the last consumed cursor, so recovery costs
// the gap and not the whole log. A bus without a log has nothing to
// replay and degrades to live events only.
func (i *Index) subscribe(ctx context.Context, afterSeq uint64) (events.Subscription, error) {
	opts := events.SubscribeOptions{
		Filter:   events.Filter{Types: []events.Type{events.TypeRunDiff, events.TypeRunStatus}},
		Replay:   true,
		AfterSeq: afterSeq,
	}
	sub, err := i.bus.Subscribe(ctx, opts)
	if errors.Is(err, events.ErrNoLog) {
		opts.Replay = false
		sub, err = i.bus.Subscribe(ctx, opts)
	}
	if err != nil {
		return nil, fmt.Errorf("overlap: subscribe: %w", err)
	}
	return sub, nil
}

// Close stops consuming. Idempotent, and safe before Start.
func (i *Index) Close() error {
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return nil
	}
	i.closed = true
	sub := i.sub
	i.mu.Unlock()
	if sub != nil {
		_ = sub.Close()
	}
	i.wg.Wait()
	return nil
}

func (i *Index) run() {
	defer i.wg.Done()
	ctx := context.Background()
	var cursor uint64
	for {
		i.mu.Lock()
		sub, closed := i.sub, i.closed
		i.mu.Unlock()
		if sub == nil || closed {
			return
		}
		dropped := sub.Dropped()
		lost := false
		for e := range sub.Events() {
			if d := sub.Dropped(); d > dropped {
				lost = true
				break
			}
			cursor = e.Seq
			if i.apply(e) {
				// Replayed history rebuilds today's overlap set; its
				// intermediate transitions already happened and must not
				// be announced a second time on every restart.
				i.refresh(ctx, e.Seq > i.rebuildUpto)
			}
		}
		if !lost {
			return
		}
		// The bus discarded buffered events, so some run's file set may be
		// stale. Replay the gap rather than carry a lie forward.
		_ = sub.Close()
		next, err := i.subscribe(ctx, cursor)
		if err != nil {
			slog.Warn("overlap: resubscribe after dropped events failed", "error", err)
			return
		}
		i.mu.Lock()
		if i.closed {
			i.mu.Unlock()
			_ = next.Close()
			return
		}
		i.sub = next
		i.mu.Unlock()
	}
}

// apply folds one event into the index, reporting whether it changed the
// state the overlap view is derived from.
func (i *Index) apply(e events.Event) bool {
	if e.RunID == "" {
		return false
	}
	switch p := e.Payload.(type) {
	case events.RunDiffPayload:
		if p.Repo != "" {
			return false
		}
		if p.NotCurrent != nil {
			return i.clear(e.RunID)
		}
		files := make(map[string]string, len(p.Files))
		for _, f := range p.Files {
			files[f.Path] = f.Status
		}
		i.mu.Lock()
		st := i.state[e.RunID]
		if st == nil {
			st = &runState{}
			i.state[e.RunID] = st
		}
		// Same paths can acquire a line conflict without a new overlap.
		st.base, st.tree = p.Base, p.Tree
		if st.live && st.workspace == e.WorkspaceID && maps.Equal(st.files, files) {
			i.mu.Unlock()
			return false
		}
		i.revision++
		st.revision = i.revision
		st.workspace, st.files, st.live = e.WorkspaceID, files, true
		i.mu.Unlock()
		return true
	case events.RunStatusPayload:
		return p.To.Terminal() && i.clear(e.RunID)
	}
	return false
}

func (i *Index) clear(id domain.RunID) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	st := i.state[id]
	if st == nil || !st.live {
		return false
	}
	st.files, st.live = nil, false
	return true
}

// Overlaps returns the current overlap set per run. Runs the store no
// longer reports as active are dropped first: a finished run's flags
// clear even if its terminal status event never reached the index.
func (i *Index) Overlaps(ctx context.Context) ([]Entry, error) {
	active, err := i.runs.ListActiveRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("overlap: list active sessions: %w", err)
	}
	member := make(map[domain.RunID]domain.MemberID, len(active))
	for _, r := range active {
		member[r.ID] = r.MemberID
	}
	i.mu.Lock()
	for id, st := range i.state {
		if _, ok := member[id]; !ok {
			st.files, st.live = nil, false
		}
	}
	i.mu.Unlock()

	view := i.refresh(ctx, true)
	out := make([]Entry, 0, len(view))
	for id, peers := range view {
		for n := range peers {
			peers[n].MemberID = member[peers[n].RunID]
		}
		out = append(out, Entry{RunID: id, With: peers})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].RunID < out[b].RunID })
	return out, nil
}

// MatchingFiles searches the latest usable snapshots, including files that
// only one session has touched. The caller filters by live peer permissions.
func (i *Index) MatchingFiles(workspace domain.WorkspaceID, path string, words []string) map[domain.RunID][]string {
	matches := make(map[domain.RunID][]string)
	// apply replaces whole file sets. Hold the radar lock only to take a
	// reference, never while scanning a workspace for search words.
	type snapshot struct {
		id    domain.RunID
		files map[string]string
	}
	var search []snapshot
	i.mu.Lock()
	for id, st := range i.state {
		if !st.live || st.workspace != workspace || workspace == "" {
			continue
		}
		if path != "" {
			if _, ok := st.files[path]; ok {
				matches[id] = []string{path}
			}
			continue
		}
		if len(st.files) != 0 {
			search = append(search, snapshot{id, st.files})
		}
	}
	i.mu.Unlock()
	for _, s := range search {
		id := s.id
		for file := range s.files {
			lower := strings.ToLower(file)
			for _, word := range words {
				if strings.Contains(lower, word) {
					matches[id] = append(matches[id], file)
					break
				}
			}
		}
		sort.Strings(matches[id])
	}
	return matches
}

// Snapshot returns the latest complete diff file set for one active run.
// The boolean is false when the index has no usable snapshot; callers must
// represent that as unavailable rather than treating it as an empty change
// set. This is a read-only view of the existing run.diff index.
func (i *Index) Snapshot(ctx context.Context, run domain.RunID) ([]string, bool, error) {
	if run == "" {
		return nil, false, nil
	}
	active, err := i.runs.ListActiveRuns(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("overlap: list active sessions: %w", err)
	}
	found := false
	for _, r := range active {
		if r != nil && r.ID == run {
			found = true
			break
		}
	}
	if !found {
		return nil, false, nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	st := i.state[run]
	if st == nil || !st.live || st.workspace == "" {
		return nil, false, nil
	}
	paths := make([]string, 0, len(st.files))
	for path := range st.files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, true, nil
}

// refresh recomputes the overlap view and returns it. When announce is
// set it publishes a run.overlap event for every run whose summary changed
// (an empty one means the overlap cleared); otherwise it only records the
// change, so a later live change still publishes the real delta. The event
// carries the summary and never the file lists, so its size does not grow
// with the files two runs share.
func (i *Index) refresh(ctx context.Context, announce bool) map[domain.RunID][]Peer {
	type change struct {
		run       domain.RunID
		workspace domain.WorkspaceID
		payload   events.OverlapPayload
	}
	i.mu.Lock()
	view := i.view()
	var changed []change
	for id, st := range i.state {
		payload := summarize(view[id])
		if reflect.DeepEqual(payload, i.announced[id]) {
			continue
		}
		if len(payload.With) == 0 {
			delete(i.announced, id)
		} else {
			i.announced[id] = payload
		}
		changed = append(changed, change{run: id, workspace: st.workspace, payload: payload})
	}
	for id, st := range i.state {
		if !st.live && len(i.announced[id].With) == 0 {
			delete(i.state, id)
		}
	}
	i.mu.Unlock()

	if !announce {
		return view
	}
	for _, c := range changed {
		if c.workspace == "" {
			continue
		}
		if _, err := i.bus.Publish(ctx, events.Event{
			WorkspaceID: c.workspace,
			RunID:       c.run,
			Payload:     c.payload,
		}); err != nil {
			slog.Warn("overlap: publish overlap change failed", "run", c.run, "error", err)
		}
	}
	return view
}

// workspaceFile is one path within one workspace's repository. Two runs
// conflict only when both parts match: the same path in two different
// workspaces is two different files.
type workspaceFile struct {
	workspace domain.WorkspaceID
	path      string
}

// summarize is what a run.overlap event says about one run's peers: per
// peer the first shared paths and how many there are, and how many
// distinct files the run shares in all.
func summarize(peers []Peer) events.OverlapPayload {
	var out events.OverlapPayload
	shared := make(map[string]struct{})
	for _, p := range peers {
		for _, f := range p.Files {
			shared[f] = struct{}{}
		}
		out.With = append(out.With, events.OverlapPeer{
			RunID:     p.RunID,
			Files:     slices.Clone(p.Files[:min(len(p.Files), events.OverlapSampleFiles)]),
			FileCount: len(p.Files),
		})
	}
	out.FileCount = len(shared)
	return out
}

// view derives run -> peers from the live file sets, each peer with every
// shared path in path order. Callers hold i.mu.
func (i *Index) view() map[domain.RunID][]Peer {
	byFile := make(map[workspaceFile][]domain.RunID)
	for id, st := range i.state {
		if !st.live || st.workspace == "" {
			continue
		}
		for f := range st.files {
			key := workspaceFile{workspace: st.workspace, path: f}
			byFile[key] = append(byFile[key], id)
		}
	}
	shared := make(map[domain.RunID]map[domain.RunID][]string)
	for f, ids := range byFile {
		if len(ids) < 2 {
			continue
		}
		for _, a := range ids {
			for _, b := range ids {
				if a == b {
					continue
				}
				if shared[a] == nil {
					shared[a] = make(map[domain.RunID][]string)
				}
				shared[a][b] = append(shared[a][b], f.path)
			}
		}
	}
	out := make(map[domain.RunID][]Peer, len(shared))
	for a, peers := range shared {
		list := make([]Peer, 0, len(peers))
		for b, files := range peers {
			sort.Strings(files)
			list = append(list, Peer{RunID: b, Files: files})
		}
		sort.Slice(list, func(x, y int) bool { return list[x].RunID < list[y].RunID })
		out[a] = list
	}
	return out
}
