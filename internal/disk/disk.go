// Package disk measures filesystem headroom and de-duplicated data-directory usage.
package disk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Usage separates filesystem headroom from apparent regular-file sizes; VM
// disks, sparse, count only what they hold. SnapshotBytes is included in
// WorktreeBytes and VMStateBytes in VMBytes. Entries attribute the component
// sizes, not additional usage or a promise that deletion reclaims those bytes.
type Usage struct {
	FreeBytes       uint64
	UsedBytes       uint64
	TotalBytes      uint64
	WorktreeBytes   uint64
	TranscriptBytes uint64
	DatabaseBytes   uint64
	RepoBytes       uint64
	HomeBytes       uint64
	CacheBytes      uint64
	EvidenceBytes   uint64
	ScratchBytes    uint64
	OtherBytes      uint64
	SnapshotBytes   uint64
	VMBytes         uint64
	VMStateBytes    uint64
	Warnings        []string
	Entries         []Entry
	Truncated       bool
	Docker          *DockerUsage
	// Containers are Docker writable layers, outside the data directory and
	// every category above. ContainersAt is nil until one measurement ends.
	Containers      []Container
	ContainersAt    *time.Time
	ContainersError string
	// Sessions are taken per reading, largest first, and overlap every
	// category above.
	Sessions []Session

	cappedWarnings   int
	vanishedWarnings int
}

// Session is what one session holds of the disk: its sandbox at the
// scheduler's last measure, with the limit it is held to, or, with Kept, the
// checkout the server keeps for a session that has no sandbox.
type Session struct {
	RunID      string
	MemberID   string
	Bytes      int64
	LimitBytes int64
	Kept       bool
}

// Container is the files one container wrote outside its mounted home,
// checkout and cache. MemberID owns the run or environment it belongs to.
type Container struct {
	OwnerKind string
	OwnerID   string
	MemberID  string
	Bytes     uint64
}

// Entry.Key is an internal lookup key, never a wire-visible filename.
// Uncounted marks a scratch or checkout entry of a session whose trees
// passed SessionDepth or SessionEntries, so its Bytes are partial.
type Entry struct {
	Kind          string
	Key           string
	OwnerKind     string
	OwnerID       string
	Pool          string
	Bytes         uint64
	RetainedUntil *time.Time
	Reason        string
	Error         string
	Uncounted     bool
}

// DockerUsage is daemon-wide, not restricted to Cloudfield-owned resources.
// Unknown values are nil; filesystem values must not be added to Usage totals.
type DockerUsage struct {
	UsedBytes        *uint64 `json:"used_bytes,omitempty"`
	TotalBytes       *uint64 `json:"total_bytes,omitempty"`
	FreeBytes        *uint64 `json:"free_bytes,omitempty"`
	ImagesBytes      *uint64 `json:"images_bytes,omitempty"`
	ContainersBytes  *uint64 `json:"containers_bytes,omitempty"`
	VolumesBytes     *uint64 `json:"volumes_bytes,omitempty"`
	BuildCacheBytes  *uint64 `json:"build_cache_bytes,omitempty"`
	ReclaimableBytes *uint64 `json:"reclaimable_bytes,omitempty"`
	SharedFilesystem *bool   `json:"shared_filesystem,omitempty"`
	Error            string  `json:"error,omitempty"`
}

const (
	checkoutsDir   = "checkouts"
	transcriptsDir = "transcripts"
	reposDir       = "repos"
	databaseFile   = "cloudfield.db"
	vmDir          = "vm"
	schedulerDir   = "scheduler"
	vmDatabasesDir = "vm-databases"
	// vmImagesDir holds the disks VMs and checkout disks share through hard
	// links, so it is measured before anything that links them.
	vmImagesDir = vmDir + "/images"
)

func components(dataDir string) Usage { return dataDirTrees(dataDir, nil) }

// sessionComponents measures only what the disk limit reads, the sessions'
// scratch and checkouts, after the repositories those checkouts hard-link
// objects from, so no other tree can hold the limit back. Every tree it
// reads is held to the session caps.
func sessionComponents(dataDir string) Usage {
	return dataDirTrees(dataDir, []string{reposDir, checkoutsDir, "scratch"})
}

func dataDirTrees(dataDir string, only []string) Usage {
	var u Usage
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		u.Warnings = []string{"data directory: " + measurementError(err)}
		return u
	}
	defer func() { _ = root.Close() }()
	return componentTreeOwners(context.Background(), root.FS(), newSeen(root), componentOwner, only)
}

func componentTree(tree fs.FS, counted seen) Usage {
	return componentTreeOwners(context.Background(), tree, counted, componentOwner, nil)
}

// componentTreeOwners walks every top-level tree, or with only those named
// and each held to the session caps.
func componentTreeOwners(ctx context.Context, tree fs.FS, counted seen, owner func(string) (string, string), only []string) Usage {
	var u Usage
	tree = sessionTrees{FS: tree, ctx: ctx, owner: owner, listed: make(map[string]int), all: only != nil}
	top, err := fs.ReadDir(tree, ".")
	if err != nil {
		u.Warnings = []string{"data directory: " + measurementError(err)}
		return u
	}
	// Repositories own hard-linked clone objects even when another tree is
	// encountered first lexically. Every other category shares the same set.
	sort.SliceStable(top, func(i, j int) bool { return top[i].Name() == reposDir && top[j].Name() != reposDir })
	var roots []string
	for _, dir := range top {
		if ctx.Err() != nil {
			return Usage{}
		}
		// WalkDir opens its root to stat it. Skip links, sockets and other
		// special files before that open can follow a link, fail or block.
		if !dir.IsDir() && !dir.Type().IsRegular() || only != nil && !slices.Contains(only, dir.Name()) {
			continue
		}
		roots = append(roots, dir.Name())
		if dir.Name() == vmDir && dir.IsDir() {
			inner, _ := fs.ReadDir(tree, vmDir)
			if slices.ContainsFunc(inner, func(e fs.DirEntry) bool { return e.Name() == "images" && e.IsDir() }) {
				roots = slices.Insert(roots, 0, vmImagesDir)
			}
		}
	}
	entries := make(map[[2]string]*Entry)
	warnings := make(map[string]bool)
	for _, root := range roots {
		walkErr := fs.WalkDir(tree, root, func(name string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if name == vmImagesDir && root != vmImagesDir {
				return fs.SkipDir
			}
			kind, key := owner(name)
			index := [2]string{kind, key}
			e := entries[index]
			if e == nil {
				e = &Entry{Kind: kind, Key: key, OwnerKind: "server", Reason: "Ownership has not been resolved"}
				entries[index] = e
			}
			if err == nil && d.Type().IsRegular() {
				var info fs.FileInfo
				info, err = d.Info()
				var claimed bool
				var n uint64
				if err == nil && info.Mode().IsRegular() {
					n = uint64(info.Size())
					if strings.HasPrefix(kind, "vm") || kind == "scratch" || kind == "checkout" {
						n = stored(info)
					}
				}
				if n > 0 {
					claimed, err = counted.claim(name, info)
				}
				if err == nil && claimed {
					e.Bytes = addCapped(e.Bytes, n)
					switch kind {
					case "repo":
						u.RepoBytes += n
					case "checkout":
						u.WorktreeBytes += n
					case "snapshot":
						u.WorktreeBytes += n
						u.SnapshotBytes += n
					case "transcript":
						u.TranscriptBytes += n
					case "database":
						u.DatabaseBytes += n
					case "home":
						u.HomeBytes += n
					case "cache":
						u.CacheBytes += n
					case "evidence":
						u.EvidenceBytes += n
					case "scratch":
						u.ScratchBytes += n
					case "vm-image", "vm-cache", "vm", "vm-db":
						u.VMBytes += n
					case "vm-state":
						u.VMBytes += n
						u.VMStateBytes += n
					default:
						u.OtherBytes += n
					}
				}
			}
			if err != nil {
				capped := errors.Is(err, errTooDeep) || errors.Is(err, errTooMany)
				e.Uncounted = e.Uncounted || capped
				e.Error = measurementError(err)
				warning := kind + ": partial measurement: " + e.Error
				if !warnings[warning] {
					switch {
					case capped:
						u.cappedWarnings++
					case errors.Is(err, fs.ErrNotExist):
						u.vanishedWarnings++
					}
					warnings[warning] = true
					u.Warnings = append(u.Warnings, warning)
				}
			}
			return nil
		})
		if ctx.Err() != nil {
			return Usage{}
		}
		if walkErr != nil {
			u.Warnings = append(u.Warnings, "data directory: "+measurementError(walkErr))
		}
	}
	for _, entry := range entries {
		if entry.Bytes > 0 || entry.Error != "" || entry.Kind == "cache" {
			u.Entries = append(u.Entries, *entry)
		}
	}
	sort.Slice(u.Entries, func(i, j int) bool {
		a, b := u.Entries[i], u.Entries[j]
		if a.Bytes != b.Bytes {
			return a.Bytes > b.Bytes
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Key < b.Key
	})
	return u
}

// SessionDepth and SessionEntries bound what the walk reads of one
// session's /tmp and checkouts, which its agent writes: the walk's cost
// grows with the square of a tree's depth and with every entry, and one
// walk serves every session's reading. Honest trees stay far below both:
// this repository's checkout with the dashboard's node_modules holds about
// 42,000 entries at most 12 deep.
const (
	SessionDepth   = 256
	SessionEntries = 2_000_000
)

var (
	errTooDeep = fmt.Errorf("folders nested more than %d deep, too deep to measure", SessionDepth)
	errTooMany = fmt.Errorf("more than %d files and folders, too many to measure", SessionEntries)
)

// sessionTrees lists a session's scratch and checkout directories, or
// with all every tree's, no deeper than SessionDepth and only until
// SessionEntries entries of that session or tree are listed, counted when
// listed so no one directory is read whole. Past either it lists nothing
// more and reports why.
type sessionTrees struct {
	fs.FS
	ctx    context.Context
	owner  func(string) (string, string)
	listed map[string]int
	all    bool
}

func (t sessionTrees) ReadDir(name string) ([]fs.DirEntry, error) {
	kind, key := t.owner(name)
	if !t.all && kind != "scratch" && kind != "checkout" || !strings.Contains(name, "/") {
		var list []fs.DirEntry
		var err error
		if t.all && t.ctx.Done() != nil {
			// The parent and team listings have no per-session entry cap.
			list, err = t.readDir(name, math.MaxInt-1)
		} else {
			list, err = fs.ReadDir(t.FS, name)
		}
		if w, ok := t.FS.(without); ok && name == w.dir {
			list = slices.DeleteFunc(list, func(e fs.DirEntry) bool { return e.Name() == w.entry })
		}
		return list, err
	}
	if kind == "checkout" {
		run, _ := domain.ParentRun(domain.RunID(key))
		kind, key = "scratch", string(run)
	}
	if strings.Count(name, "/")-1 > SessionDepth {
		return nil, errTooDeep
	}
	key = kind + "/" + key
	left := SessionEntries - t.listed[key]
	if left < 0 {
		return nil, errTooMany
	}
	list, err := t.readDir(name, left)
	t.listed[key] += len(list)
	if err == nil && t.listed[key] > SessionEntries {
		err = errTooMany
	}
	return list, err
}

func (t sessionTrees) readDir(name string, left int) ([]fs.DirEntry, error) {
	f, err := t.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	dir, ok := f.(fs.ReadDirFile)
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: errors.ErrUnsupported}
	}
	n := left + 1
	if t.ctx.Done() != nil {
		n = min(n, 1024)
	}
	list, err := dir.ReadDir(n)
	for err == nil && len(list) <= left && t.ctx.Done() != nil {
		if err = t.ctx.Err(); err != nil {
			return nil, err
		}
		var batch []fs.DirEntry
		batch, err = dir.ReadDir(min(n, left+1-len(list)))
		list = append(list, batch...)
		if len(batch) == 0 {
			break
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return list, err
}

func componentOwner(name string) (kind, key string) {
	top, rest, _ := strings.Cut(name, "/")
	key, _, _ = strings.Cut(rest, "/")
	switch top {
	case reposDir:
		return "repo", strings.TrimSuffix(key, ".git")
	case checkoutsDir:
		if strings.HasSuffix(key, ".diffsnap") {
			return "snapshot", strings.TrimSuffix(key, ".diffsnap")
		}
		return "checkout", key
	case transcriptsDir:
		key = strings.TrimSuffix(key, ".items.jsonl.images")
		key = strings.TrimSuffix(strings.TrimSuffix(key, ".items.jsonl"), ".cast")
		key, _, _ = strings.Cut(key, ".~")
		return "transcript", key
	case "homes":
		return "home", key
	case "assistant":
		return "assistant", key
	case "home-caches":
		return cachePoolOwner(rest)
	case "evidence":
		return "evidence", strings.TrimSuffix(strings.TrimSuffix(key, ".captures"), ".transcript")
	case "coord":
		return "coord", key
	case "scratch":
		return "scratch", key
	case vmDir:
		return vmOwner(rest)
	case schedulerDir:
		if run, ok := strings.CutPrefix(rest, vmDatabasesDir+"/"); ok {
			run, _, _ = strings.Cut(run, "/")
			// A session's carried starts have a state disk of their own.
			return "vm-db", strings.TrimSuffix(run, ".carried")
		}
		return "other", ""
	case databaseFile, databaseFile + "-wal", databaseFile + "-shm":
		return "database", ""
	default:
		return "other", ""
	}
}

// vmOwner sorts <data dir>/vm: the image store's base, helper and cache
// disks, each VM's own disks and saved state by VM key, and the server's own
// files beside them.
func vmOwner(rest string) (kind, key string) {
	key, inner, inDir := strings.Cut(rest, "/")
	if !inDir {
		return "other", ""
	}
	if key == "images" {
		if pool, ok := strings.CutPrefix(inner, "caches/"); ok {
			pool, _, _ = strings.Cut(pool, "/")
			return "vm-cache", pool
		}
		return "vm-image", ""
	}
	if inner == "snapshot" || strings.HasPrefix(inner, "snapshot/") {
		return "vm-state", key
	}
	return "vm", key
}

// MeasureCachePools measures only the managed cache root, sharing one inode
// set across pools. Partial results are accompanied by an error and must not
// be interpreted as complete pressure or cleanup eligibility information.
// A root not yet created is an empty cache inventory, not a failed scan.
func MeasureCachePools(cacheRoot string) (map[string]uint64, error) {
	root, err := os.OpenRoot(cacheRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// OpenRoot also reports ENOENT for an existing dangling symlink.
			// Only an absent root itself is a legitimate empty inventory.
			if _, statErr := os.Lstat(cacheRoot); errors.Is(statErr, fs.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, err
	}
	defer func() { _ = root.Close() }()
	u := componentTreeOwners(context.Background(), root.FS(), newSeen(root), cachePoolOwner, nil)
	pools := make(map[string]uint64)
	for _, entry := range u.Entries {
		if entry.Kind == "cache" {
			pools[entry.Key] = entry.Bytes
		}
	}
	if len(u.Warnings) != 0 {
		return pools, errors.New(strings.Join(u.Warnings, "; "))
	}
	return pools, nil
}

// MeasureTree measures parent/name by its top-level entries: apparent
// file sizes, what a VM database disk holds, a hard-linked file once.
// Below each entry it reads no deeper than SessionDepth and no more than
// SessionEntries entries; past either, uncounted is true and the sizes are
// partial. A size past math.MaxInt64 counts as math.MaxInt64. A missing
// tree is empty.
func MeasureTree(parent, name string) (sizes map[string]int64, uncounted bool, err error) {
	return measureTree(context.Background(), parent, name, "tree", "", nil)
}

// MeasureStoredTree is MeasureTree by what each file holds on disk: a
// sparse file counts the blocks it has written, not its length. The
// top-level entry except, when set, is not read at all: a file linked
// from inside it counts for the entry that also has it.
func MeasureStoredTree(parent, name, except string) (sizes map[string]int64, uncounted bool, err error) {
	return MeasureStoredTreeContext(context.Background(), parent, name, except)
}

// MeasureStoredTreeContext discards partial sizes when the walk is cancelled.
func MeasureStoredTreeContext(ctx context.Context, parent, name, except string) (sizes map[string]int64, uncounted bool, err error) {
	return measureTree(ctx, parent, name, "vm", except, nil)
}

// without is FS with entry missing from the listing of dir.
type without struct {
	fs.FS
	dir, entry string
}

// FileSet shares hard link ownership across the walks of one observation.
type FileSet struct{ counted seen }

func measureTree(ctx context.Context, parent, name, kind, except string, files *FileSet) (sizes map[string]int64, uncounted bool, err error) {
	if err = ctx.Err(); err != nil {
		return nil, false, err
	}
	root, err := os.OpenRoot(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]int64{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	if _, err = root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return map[string]int64{}, false, nil
	}
	if files == nil {
		files = &FileSet{counted: newSeen(root)}
	}
	return files.measureFS(ctx, root.FS(), name, kind, except)
}

func (files *FileSet) measureFS(ctx context.Context, tree fs.FS, name, kind, except string) (sizes map[string]int64, uncounted bool, err error) {
	if except != "" {
		tree = without{FS: tree, dir: name, entry: except}
	}
	u := componentTreeOwners(ctx, tree, files.counted, func(path string) (string, string) {
		_, rest, _ := strings.Cut(path, "/")
		part, _, _ := strings.Cut(rest, "/")
		if part == vmDatabasesDir {
			return "vm-db", part
		}
		return kind, part
	}, []string{name})
	if err = ctx.Err(); err != nil {
		return nil, false, err
	}
	sizes = make(map[string]int64)
	for _, e := range u.Entries {
		sizes[e.Key] = int64(min(addCapped(uint64(sizes[e.Key]), e.Bytes), math.MaxInt64))
		uncounted = uncounted || e.Uncounted
	}
	var failed []string
	for _, w := range u.Warnings {
		if !strings.HasSuffix(w, errTooDeep.Error()) && !strings.HasSuffix(w, errTooMany.Error()) {
			failed = append(failed, w)
		}
	}
	if len(failed) != 0 {
		return sizes, uncounted, errors.New(strings.Join(failed, "; "))
	}
	return sizes, uncounted, nil
}

// addCapped adds two sizes, holding at math.MaxUint64 where the sum would
// wrap.
func addCapped(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

func cachePoolOwner(name string) (string, string) {
	member, poolPath, _ := strings.Cut(name, "/")
	pool, _, _ := strings.Cut(poolPath, "/")
	if member != "" && CachePoolName(pool) {
		return "cache", member + "/" + pool
	}
	return "other", ""
}

// CarriedCachePrefix starts the name of a pool that only a member's confined
// sessions in one workspace mount: the prefix and the workspace ID.
const CarriedCachePrefix = "carried-"

// CachePoolName reports whether pool names a member's cache pool: runs,
// terminal, or CarriedCachePrefix and a workspace ID.
func CachePoolName(pool string) bool {
	if pool == "runs" || pool == "terminal" {
		return true
	}
	ws, ok := strings.CutPrefix(pool, CarriedCachePrefix)
	if !ok || ws == "" || len(ws) > 128 || ws[0] == '.' || ws[0] == '-' || strings.Contains(ws, "..") {
		return false
	}
	for _, c := range []byte(ws) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

func measurementError(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return err.Error()
}

func (u Usage) withComponents(c Usage) Usage {
	c.FreeBytes, c.UsedBytes, c.TotalBytes = u.FreeBytes, u.UsedBytes, u.TotalBytes
	return c
}

func Free(path string) (uint64, error) {
	u, err := filesystem(path)
	if err != nil {
		return 0, err
	}
	return u.FreeBytes, nil
}

// Filesystem reads only headroom, without walking Docker's private data root.
func Filesystem(path string) (Usage, error) { return filesystem(path) }
