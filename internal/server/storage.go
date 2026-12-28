package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

const storageEntryLimit = 50

type storageRuntime interface {
	StorageUsage(context.Context, string) disk.DockerUsage
}

type containerSizer interface {
	ContainerSizes(context.Context) (map[string]uint64, error)
}

type sandboxReader interface {
	Sandbox(domain.RunID) protocol.RunSandbox
}

const (
	containerSizeTTL     = 5 * time.Minute
	containerSizeTimeout = 2 * time.Minute
)

// containerSizes keeps the last completed measurement by creation key, at
// the time it began. The daemon walks every writable layer, which can
// outlast a request, so read never waits. Owners are resolved per reading: a
// handoff must show at once.
type containerSizes struct {
	mu      sync.Mutex
	sizes   map[string]uint64
	at      *time.Time
	err     string
	started time.Time
	running bool
}

func (c *containerSizes) read(rt containerSizer) (map[string]uint64, *time.Time, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && time.Since(c.started) >= containerSizeTTL {
		c.running, c.started = true, time.Now()
		go c.measure(rt)
	}
	return c.sizes, c.at, c.err
}

// measure keeps the previous sizes when the daemon fails.
func (c *containerSizes) measure(rt containerSizer) {
	began := time.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), containerSizeTimeout)
	defer cancel()
	sizes, err := rt.ContainerSizes(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running = false
	if err != nil {
		c.err = err.Error()
		return
	}
	c.sizes, c.at, c.err = sizes, &began, ""
}

// storageGauge answers server.disk: the cached walk of the data directory,
// plus container sizes whose owners are resolved per reading. The disk
// limit reads its own walk of the session trees alone, sessionWalks, which
// a slow walk of the rest cannot hold back.
type storageGauge struct {
	walks        *disk.Cache
	sessionWalks *disk.Cache
	store        store.Store
	runtime      containerSizer
	containers   containerSizes
	sandboxes    sandboxReader

	// files is each session's checkouts and /tmp from the last session
	// walk, which began no earlier than filesAt, when the walk before it
	// ended. walkFiles is the same from the last walk of the whole data
	// directory, for Insights. layersErr is the daemon failure
	// sessionDisks last logged.
	mu        sync.Mutex
	files     map[domain.RunID]runtime.DiskParts
	filesAt   time.Time
	walkedAt  time.Time
	walkFiles map[domain.RunID]runtime.DiskParts
	layersErr string
}

func newStorageGauge(d Deps) *storageGauge {
	g := &storageGauge{store: d.Spares, walkedAt: time.Now().UTC()}
	enrich := storageEnricher(d)
	g.walks = disk.NewCache(d.DataDir, 0, func(u *disk.Usage) {
		files := sessionFiles(u.Entries)
		g.mu.Lock()
		g.walkFiles = files
		g.mu.Unlock()
		enrich(u)
	})
	g.sessionWalks = disk.NewSessionCache(d.DataDir, 0, func(u *disk.Usage) {
		files := sessionFiles(u.Entries)
		g.mu.Lock()
		defer g.mu.Unlock()
		g.files, g.filesAt, g.walkedAt = files, g.walkedAt, time.Now().UTC()
	})
	g.runtime, _ = d.Runtime.(containerSizer)
	if d.Runs != nil {
		g.sandboxes = d.Runs
	}
	return g
}

// sessionFiles is each session's checkouts and /tmp among entries, taken
// before the enricher cuts the entry list.
func sessionFiles(entries []disk.Entry) map[domain.RunID]runtime.DiskParts {
	files := make(map[domain.RunID]runtime.DiskParts)
	for _, e := range entries {
		switch {
		case e.Kind == "checkout":
			run, _ := domain.ParentRun(domain.RunID(e.Key))
			parts := files[run]
			parts.Checkouts += int64(e.Bytes)
			parts.Uncounted = parts.Uncounted || e.Uncounted
			files[run] = parts
		case e.Kind == "scratch" && !strings.HasPrefix(e.Key, "terminal-"):
			parts := files[domain.RunID(e.Key)]
			parts.Data += int64(e.Bytes)
			parts.Uncounted = parts.Uncounted || e.Uncounted
			files[domain.RunID(e.Key)] = parts
		}
	}
	return files
}

// sessionDisks is each session's writable layer, checkouts and /tmp, and
// the start of the older of the two readings they come from, the session
// walk and the container sizes. It starts the next reading of either once
// the last is old, and gives nothing until both have finished once. While
// the daemon's last reading failed it gives the session walk's alone,
// without the layers, and logs that failure once.
func (g *storageGauge) sessionDisks(ctx context.Context) (map[domain.RunID]runtime.DiskParts, time.Time, error) {
	_, err := g.sessionWalks.Usage(ctx)
	if errors.Is(err, disk.ErrMeasuring) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("server: measure session disks: %w", err)
	}
	layers, layersAt, failure := g.containers.read(g.runtime)
	g.mu.Lock()
	defer g.mu.Unlock()
	if failure != "" && failure != g.layersErr {
		slog.Warn("server: measure session disks without their writable layers", "error", failure)
	}
	g.layersErr = failure
	if g.files == nil || layersAt == nil && failure == "" {
		return nil, time.Time{}, nil
	}
	disks := maps.Clone(g.files)
	if failure != "" {
		return disks, g.filesAt, nil
	}
	for key, size := range layers {
		if strings.HasPrefix(key, "terminal:") {
			continue
		}
		parts := disks[domain.RunID(key)]
		parts.Root = int64(size)
		disks[domain.RunID(key)] = parts
	}
	at := g.filesAt
	if layersAt.Before(at) {
		at = *layersAt
	}
	return disks, at, nil
}

func (g *storageGauge) Usage(ctx context.Context) (disk.Usage, error) {
	u, err := g.walks.Usage(ctx)
	if err != nil {
		return u, err
	}
	if u.Sessions, err = g.sessions(ctx); err != nil {
		u.Warnings = append(slices.Clip(u.Warnings), "Session sizes are incomplete: "+err.Error())
	}
	if g.runtime == nil {
		return u, nil
	}
	sizes, at, failure := g.containers.read(g.runtime)
	owned, lookup := attributeContainers(ctx, g.store, sizes)
	u.Containers, u.ContainersAt = owned, at
	u.ContainersError = strings.Join(nonemptyStorageErrors(failure, lookup), "; ")
	return u, nil
}

// sessions is what each session holds, largest first: an open session's
// sandbox at the scheduler's last measure, and the checkout kept for one
// with no sandbox, from the last walk.
func (g *storageGauge) sessions(ctx context.Context) ([]disk.Session, error) {
	if g.sandboxes == nil {
		return nil, nil
	}
	active, err := g.store.ListActiveRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open sessions: %w", err)
	}
	var out []disk.Session
	for _, r := range active {
		if d := g.sandboxes.Sandbox(r.ID).Disk; d != nil && !r.Spare {
			out = append(out, disk.Session{RunID: string(r.ID), MemberID: string(r.MemberID), Bytes: d.Bytes, LimitBytes: d.LimitBytes})
		}
	}
	g.mu.Lock()
	files := g.walkFiles
	g.mu.Unlock()
	for run, parts := range files {
		if parts.Checkouts == 0 || g.sandboxes.Sandbox(run).State != protocol.SandboxNone {
			continue
		}
		r, readErr := g.store.GetRun(ctx, run)
		if errors.Is(readErr, store.ErrNotFound) {
			continue
		}
		if readErr != nil {
			return out, fmt.Errorf("read session %s: %w", run, readErr)
		}
		if !r.Spare {
			out = append(out, disk.Session{RunID: string(r.ID), MemberID: string(r.MemberID), Bytes: parts.Checkouts, Kept: true})
		}
	}
	slices.SortFunc(out, func(a, b disk.Session) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.RunID, b.RunID))
	})
	return out, nil
}

func storageEnricher(d Deps) func(*disk.Usage) {
	return func(u *disk.Usage) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if len(u.Entries) > storageEntryLimit {
			u.Entries = u.Entries[:storageEntryLimit:storageEntryLimit]
			u.Truncated = true
		}
		attributeStorage(ctx, d, u, time.Now().UTC())
		if rt, ok := d.Runtime.(storageRuntime); ok {
			usage := rt.StorageUsage(ctx, d.DataDir)
			u.Docker = &usage
		} else {
			u.Docker = &disk.DockerUsage{Error: "Docker storage reporting is unavailable for this runtime."}
		}
	}
}

// attributeContainers keeps run and environment containers, largest first.
// Short-lived updater containers have no durable owner.
func attributeContainers(ctx context.Context, db store.Store, sizes map[string]uint64) ([]disk.Container, string) {
	var containers []disk.Container
	var failure string
	for key, size := range sizes {
		if member, ok := strings.CutPrefix(key, "terminal:"); ok {
			containers = append(containers, disk.Container{OwnerKind: "member", OwnerID: member, MemberID: member, Bytes: size})
			continue
		}
		run, err := db.GetRun(ctx, domain.RunID(key))
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			failure = "Container owner lookup failed"
			continue
		}
		// A spare session is in nobody's list, as it is in no session list.
		if run.Spare {
			continue
		}
		containers = append(containers, disk.Container{OwnerKind: "run", OwnerID: string(run.ID), MemberID: string(run.MemberID), Bytes: size})
	}
	slices.SortFunc(containers, func(a, b disk.Container) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.OwnerID, b.OwnerID))
	})
	return containers, failure
}

func attributeStorage(ctx context.Context, d Deps, u *disk.Usage, now time.Time) {
	active, activeErr := d.Spares.ListActiveRuns(ctx)
	inUse := make(map[string]bool, len(active))
	for _, run := range active {
		if run.Worktree != "" {
			inUse[filepath.Clean(run.Worktree)] = true
		}
		for _, extra := range run.Extras {
			if extra.Worktree != "" {
				inUse[filepath.Clean(extra.Worktree)] = true
			}
		}
	}
	var caches map[string]scheduler.CacheRetentionInfo
	var cacheErr error
	if d.Runs != nil {
		caches, cacheErr = d.Runs.CacheRetentions(ctx)
	}
	if cacheErr != nil {
		u.Warnings = append(u.Warnings, "Cache retention lookup is incomplete; unknown pools remain protected")
	}
	for i := range u.Entries {
		e := &u.Entries[i]
		switch e.Kind {
		case "database":
			e.Reason = "Persistent database and event history; a session's events go when the session is deleted"
		case "other":
			e.Reason = "Other server state, profiles and caches; no general deletion policy"
		case "cache":
			e.OwnerKind = "member"
			e.OwnerID, e.Pool, _ = strings.Cut(e.Key, "/")
			e.Reason = "Cache ownership is unknown; pool protected"
			if retention, ok := caches[e.Key]; ok {
				e.RetainedUntil, e.Reason = retention.RetainedUntil, retention.Reason
				e.Error = strings.Join(nonemptyStorageErrors(e.Error, retention.Error), "; ")
			} else if cacheErr != nil || d.Runs == nil {
				e.Error = strings.Join(nonemptyStorageErrors(e.Error, "Cache retention lookup failed"), "; ")
			}
		case "home":
			member, err := d.Spares.GetMember(ctx, domain.MemberID(e.Key))
			if err != nil {
				unknownStorageOwner(e, err)
				continue
			}
			e.OwnerKind, e.OwnerID = "member", string(member.ID)
			e.Reason = "Persistent member environment and credentials; no automatic expiry"
		case "scratch":
			if member, ok := strings.CutPrefix(e.Key, "terminal-"); ok {
				e.OwnerKind, e.OwnerID = "member", member
				e.Reason = "Environment /tmp; emptied each time the environment starts"
				continue
			}
			run, err := d.Spares.GetRun(ctx, domain.RunID(e.Key))
			if err != nil {
				unknownStorageOwner(e, err)
				continue
			}
			if spareOwner(e, run) {
				continue
			}
			e.OwnerKind, e.OwnerID = "run", string(run.ID)
			e.Reason = "Session /tmp; removed when the session's sandbox is removed"
		case "repo":
			workspace, err := d.Spares.GetWorkspace(ctx, domain.WorkspaceID(e.Key))
			if err != nil {
				unknownStorageOwner(e, err)
				continue
			}
			e.OwnerKind, e.OwnerID = "workspace", string(workspace.ID)
			e.Reason = "Persistent repository, session branches and shared clone objects; no automatic expiry"
		case "vm-image":
			e.Reason = "Disks session VMs boot from, stored once and shared by every VM; cleanup deletes those no image tag or VM still uses"
		case "vm-cache":
			e.Reason = "Package cache new session VMs start from; rebuildable"
		case "vm", "vm-state", "vm-db":
			if strings.HasPrefix(e.Key, "dictation-") {
				e.Reason = "Dictation engine VM disks; deleted after 10 minutes without a clip and when the server stops"
				continue
			}
			if strings.HasPrefix(e.Key, "login-signin-") {
				e.Reason = "VM of an agent login's sign-in; deleted when the sign-in ends"
				continue
			}
			if attributeMemberVM(ctx, d.Spares, e) {
				continue
			}
			run, err := d.Spares.GetRun(ctx, domain.RunID(e.Key))
			if err != nil {
				unknownStorageOwner(e, err)
				continue
			}
			if spareOwner(e, run) {
				continue
			}
			e.OwnerKind, e.OwnerID = "run", string(run.ID)
			switch e.Kind {
			case "vm-state":
				e.Reason = "Memory file of a session VM that has slept, which a woken VM keeps running from; deleted when the VM stops or is deleted"
				continue
			case "vm-db":
				e.Reason = "Agent databases of a session VM; kept across its VMs, deleted with the session"
				continue
			}
			e.Reason = "Session VM disks; deleted with the session's VM"
			if d.Runs == nil {
				continue
			}
			reason, err := d.Runs.StorageRetention(ctx, run.ID)
			if err != nil {
				e.Error = "Session retention lookup failed"
				continue
			}
			if reason != "" {
				e.Reason = reason
			}
		case "checkout", "snapshot", "transcript", "coord":
			owner, _ := domain.ParentRun(domain.RunID(e.Key))
			run, err := d.Spares.GetRun(ctx, owner)
			if err != nil {
				unknownStorageOwner(e, err)
				continue
			}
			if spareOwner(e, run) {
				continue
			}
			e.OwnerKind, e.OwnerID = "run", string(run.ID)
			if e.Kind == "snapshot" || e.Kind == "transcript" {
				e.Reason = "Session history retained until explicit deletion"
				continue
			}
			if e.Kind == "checkout" {
				expected := filepath.Join(d.DataDir, "checkouts", e.Key)
				worktree := run.Worktree
				if domain.RunID(e.Key) != run.ID {
					worktree = ""
					for _, extra := range run.Extras {
						if string(extra.Key) == e.Key {
							worktree = extra.Worktree
						}
					}
				}
				if worktree == "" || filepath.Clean(worktree) != filepath.Clean(expected) {
					e.Reason = "Session does not own this checkout in durable state; cleanup eligibility unknown"
					continue
				}
				if activeErr != nil {
					e.Reason = "Active checkout ownership could not be checked"
					e.Error = "Session ownership lookup failed"
					continue
				}
				if inUse[filepath.Clean(worktree)] {
					e.Reason = "Checkout is in use by an active session"
					continue
				}
			}
			if d.Runs == nil {
				e.Reason = "Lifecycle ownership is unavailable; cleanup eligibility unknown"
				continue
			}
			reason, err := d.Runs.StorageRetention(ctx, run.ID)
			if err != nil {
				e.Reason, e.Error = "Lifecycle ownership could not be checked", "Session retention lookup failed"
				continue
			}
			switch {
			case reason != "":
				e.Reason = reason
			case e.Kind == "coord":
				e.Reason = "Session coordination assets await owned lifecycle cleanup"
			default:
				e.Reason = "Checkout of an ended session; deleted once a check finds all its work on the session's branch"
			}
		case "evidence":
			e.Reason = "Evidence owner is unknown; cleanup eligibility unknown"
		}
	}
	attributeEvidence(ctx, d.Spares, u, now)
}

// memberVMs are the VMs that run for a member rather than a session, by the
// prefix of their name; the member's ID follows, then, for the agent
// updater, "-<agent>".
var memberVMs = []struct{ prefix, reason string }{
	{"terminal-", "Environment VM disks, with what the member installed; deleted when the environment is removed"},
	{"assistant-install-", "VM that installs the assistant's agent; deleted when the install ends"},
	{"assistant-next-", "Assistant VM disks, of the second VM the assistant takes turns with; deleted when the member's assistant is removed, or 5 minutes after the last start while it waits unused"},
	{"assistant-", "Assistant VM disks; deleted when the member's assistant is removed"},
	{"harness-update-", "Agent updater VM disks; deleted when the update ends"},
}

// attributeMemberVM gives a member VM's entry its member, reporting whether
// the key names one. Member IDs may hold dashes, so the updater's member is
// the longest prefix of the rest that is a member.
func attributeMemberVM(ctx context.Context, db store.Store, e *disk.Entry) bool {
	for _, kind := range memberVMs {
		rest, ok := strings.CutPrefix(e.Key, kind.prefix)
		if !ok {
			continue
		}
		candidates := []string{rest}
		if kind.prefix == "harness-update-" {
			candidates = nil
			for i := strings.LastIndex(rest, "-"); i > 0; i = strings.LastIndex(rest[:i], "-") {
				candidates = append(candidates, rest[:i])
			}
		}
		err := store.ErrNotFound
		for _, id := range candidates {
			var member *domain.Member
			if member, err = db.GetMember(ctx, domain.MemberID(id)); err == nil {
				e.OwnerKind, e.OwnerID, e.Reason = "member", string(member.ID), kind.reason
				return true
			}
			if !errors.Is(err, store.ErrNotFound) {
				break
			}
		}
		unknownStorageOwner(e, err)
		return true
	}
	return false
}

func nonemptyStorageErrors(values ...string) []string {
	out := values[:0]
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

// spareOwner attributes what a spare session holds to the member it is
// kept for, as their terminal is: no member can open the session.
func spareOwner(e *disk.Entry, run *domain.Run) bool {
	if !run.Spare {
		return false
	}
	e.OwnerKind, e.OwnerID = "member", string(run.MemberID)
	e.Reason = "Spare session kept ready for the member's next launch; removed after 15 minutes without one"
	return true
}

func unknownStorageOwner(e *disk.Entry, err error) {
	e.Reason = "No durable owner found; cleanup eligibility unknown"
	if !errors.Is(err, store.ErrNotFound) {
		e.Error = "Storage owner lookup failed"
	}
}

func attributeEvidence(ctx context.Context, db store.Store, u *disk.Usage, now time.Time) {
	wanted := make(map[string]*disk.Entry)
	for i := range u.Entries {
		if e := &u.Entries[i]; e.Kind == "evidence" {
			wanted[e.Key] = e
		}
	}
	if len(wanted) == 0 {
		return
	}
	fail := func() {
		for _, e := range wanted {
			e.Error = "Evidence ownership lookup failed or incomplete"
		}
	}
	packets, ok := db.(store.EvidencePacketStore)
	if !ok {
		fail()
		return
	}
	workspaces, err := db.ListWorkspaces(ctx)
	if err != nil {
		fail()
		return
	}
	for _, workspace := range workspaces {
		cursor := ""
		for {
			page, err := packets.ListEvidencePackets(ctx, workspace.ID, "", cursor, store.MaxCollaborationPageSize)
			if err != nil {
				fail()
				return
			}
			for _, packet := range page.Items {
				key := evidence.StorageKey(packet)
				if e := wanted[key]; e != nil {
					setEvidenceOwner(e, packet.RunID, packet.WorkspaceID, packet.ExpiresAt, now)
					if packet.Availability == store.EvidenceExpired {
						e.Reason = "Evidence expired; residual artifacts await cleanup"
					}
					delete(wanted, key)
				}
			}
			if len(wanted) == 0 || page.NextBefore == "" {
				break
			}
			cursor = page.NextBefore
		}
		if len(wanted) == 0 {
			return
		}
	}
	if staging, ok := db.(store.EvidenceStagingStore); ok {
		rows, err := staging.ListEvidenceStaging(ctx, now, store.MaxCollaborationPageSize)
		if err != nil {
			fail()
			return
		}
		for _, row := range rows {
			if e := wanted[row.ID]; e != nil {
				setEvidenceOwner(e, row.RunID, row.WorkspaceID, &row.ExpiresAt, now)
				e.Reason = "Evidence capture staging; " + e.Reason
				delete(wanted, row.ID)
			}
		}
		if len(rows) == store.MaxCollaborationPageSize {
			fail()
		}
	}
}

func setEvidenceOwner(e *disk.Entry, run domain.RunID, workspace domain.WorkspaceID, until *time.Time, now time.Time) {
	e.OwnerKind, e.OwnerID = "workspace", string(workspace)
	if run != "" {
		e.OwnerKind, e.OwnerID = "run", string(run)
	}
	e.RetainedUntil = until
	switch {
	case until == nil:
		e.Reason = "Evidence retained without automatic expiry"
	case now.Before(*until):
		e.Reason = "Evidence retained until its durable expiry"
	default:
		e.Reason = "Evidence expiry passed; awaiting owned cleanup"
	}
}
