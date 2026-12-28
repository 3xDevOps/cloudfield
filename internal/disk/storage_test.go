package disk

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCancelDuringTreeWalkDiscardsPartialUsage(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "team"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, "team", name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	owner := func(name string) (string, string) {
		if name == "team/a" || name == "team/b" {
			if ctx.Err() != nil {
				t.Fatal("continued to the second file after cancellation")
			}
			cancel()
		}
		return "tree", name
	}
	u := componentTreeOwners(ctx, root.FS(), newSeen(root), owner, []string{"team"})
	if ctx.Err() == nil || len(u.Entries) != 0 {
		t.Fatalf("expected a cancelled walk without partial usage, got %+v", u)
	}
}

func TestStoredTreeCancelsTopLevelListings(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "team"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".", "team"} {
		var served int
		ctx, cancel := context.WithCancel(t.Context())
		tree := sessionTrees{
			FS:  endlessStorage{FS: os.DirFS(dir), dir: name, served: &served},
			ctx: ctx, owner: componentOwner, all: true, listed: make(map[string]int),
		}
		cancel()
		if _, err := tree.ReadDir(name); !errors.Is(err, context.Canceled) || served > 1024 {
			t.Fatalf("listing %s read %d entries, error %v", name, served, err)
		}
	}
}

func TestPersistentBytesAndGlobalHardlinks(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, n int) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	shared := write("repos/workspace.git/object", 100)
	write("repos/workspace.git/independent-object", 100)
	for _, name := range []string{"repos/workspace.git/linked-object", "checkouts/run/shared", "checkouts/run.diffsnap/shared", "homes/member/shared", "evidence/shared", "profiles/shared", "transcripts/shared", "cloudfield.db-wal"} {
		target := write(name, 0)
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(shared, target); err != nil {
			t.Fatal(err)
		}
	}
	write("homes/member/private", 20)
	write("evidence/packet.transcript", 30)
	write("profiles/profile", 40)
	write("checkouts/run/work", 50)
	write("checkouts/run.diffsnap/object", 60)
	write("cloudfield.db", 70)
	u := components(dir)
	if u.RepoBytes != 200 || u.HomeBytes != 20 || u.EvidenceBytes != 30 || u.OtherBytes != 40 || u.WorktreeBytes != 110 || u.SnapshotBytes != 60 || u.DatabaseBytes != 70 || u.TranscriptBytes != 0 {
		t.Fatalf("persistent/hardlink accounting: %+v", u)
	}
	var attributed uint64
	for _, e := range u.Entries {
		attributed += e.Bytes
	}
	if attributed != 470 || len(u.Warnings) != 0 {
		t.Fatalf("attributed %d; warnings %v", attributed, u.Warnings)
	}
}

func TestMeasureDoesNotFollowSymlinkEscapes(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "credential")
	if err := os.WriteFile(secret, make([]byte, 1234), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "checkouts"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"homes": outside, "cloudfield.db": secret, "checkouts/escape": outside, "other-secret": secret} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	u := components(dir)
	if u.HomeBytes+u.DatabaseBytes+u.WorktreeBytes+u.OtherBytes+u.RepoBytes+u.TranscriptBytes+u.EvidenceBytes != 0 {
		t.Fatalf("symlink target bytes were inventoried: %+v", u)
	}
	if len(u.Entries) != 0 || len(u.Warnings) != 0 {
		t.Fatalf("skipped symlinks were inventoried: %+v", u)
	}
	report, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{outside, secret, "credential"} {
		if strings.Contains(string(report), private) {
			t.Fatalf("symlink target identifier leaked: %q", private)
		}
	}
}

func TestMeasureRootAliasDoesNotStealHomeOwnership(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "homes/member"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "homes/member/private"), []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("homes", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	u := components(dir)
	if u.HomeBytes != 4 || u.OtherBytes != 0 || len(u.Entries) != 1 || u.Entries[0].Kind != "home" || u.Entries[0].Key != "member" {
		t.Fatalf("alias stole real ownership: %+v", u)
	}
}

func TestMeasureAggregatesTranscriptSegments(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "transcripts", "run.items.jsonl.images"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"run.cast", "run.items.jsonl", "run.items.jsonl.images/picture", "run.~first.cast", "run.~second.cast"} {
		if err := os.WriteFile(filepath.Join(dir, "transcripts", name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u := components(dir)
	if u.TranscriptBytes != 20 || len(u.Entries) != 1 || u.Entries[0].Kind != "transcript" || u.Entries[0].Key != "run" || u.Entries[0].Bytes != 20 {
		t.Fatalf("transcript segments were not aggregated: %+v", u)
	}
}

type unreadableStorage struct{ fs.FS }

func (f unreadableStorage) Open(name string) (fs.File, error) {
	if name == "homes/member" {
		return nil, &fs.PathError{Op: "open", Path: "private-credential-path", Err: fs.ErrPermission}
	}
	return f.FS.Open(name)
}

func TestPartialMeasurementKeepsReadableBytesAndFailedOwner(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "homes/member"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cloudfield.db"), []byte("database"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	u := componentTree(unreadableStorage{FS: root.FS()}, newSeen(root))
	if u.DatabaseBytes != 8 || len(u.Warnings) != 1 || strings.Contains(u.Warnings[0], "private-credential-path") {
		t.Fatalf("partial measurement: %+v", u)
	}
	if _, _, _, err = usageBytes(u, nil); err == nil {
		t.Fatal("usage accepted a permission error")
	}
	for _, e := range u.Entries {
		if e.Kind == "home" && e.Key == "member" && e.Error != "" && e.Bytes == 0 {
			return
		}
	}
	t.Fatal("failed owner omitted from partial inventory")
}

func TestCachePoolsShareGlobalInodeAccountingWithoutFollowingLinks(t *testing.T) {
	dir := t.TempDir()
	cacheRoot := filepath.Join(dir, "home-caches")
	write := func(name string, size int) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	repo := write("repos/ws.git/object", 31)
	run := write("home-caches/launcher/runs/data/build", 17)
	write("home-caches/launcher/terminal/data/private", 13)
	write("homes/account/credential", 7)
	for target, source := range map[string]string{
		"home-caches/launcher/runs/data/repo":       repo,
		"home-caches/launcher/terminal/data/shared": run,
	} {
		if err := os.Link(source, filepath.Join(dir, target)); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(cacheRoot, "launcher/runs/data/escape")); err != nil {
		t.Fatal(err)
	}
	u := components(dir)
	if u.CacheBytes != 30 || u.RepoBytes != 31 || u.HomeBytes != 7 || len(u.Warnings) != 0 {
		t.Fatalf("cache attribution counted a shared inode or symlink target: %+v", u)
	}
	entries := make(map[string]uint64)
	for _, entry := range u.Entries {
		if entry.Kind == "cache" {
			entries[entry.Key] = entry.Bytes
		}
	}
	if entries["launcher/runs"] != 17 || entries["launcher/terminal"] != 13 {
		t.Fatalf("wrong pool attribution: %v", entries)
	}
	pools, err := MeasureCachePools(cacheRoot)
	if err != nil || len(pools) != 2 || pools["launcher/runs"] != 48 || pools["launcher/terminal"] != 13 {
		t.Fatalf("cache-only inode walk: %v, %v", pools, err)
	}
	missing := filepath.Join(dir, "missing")
	if pools, err := MeasureCachePools(missing); err != nil || len(pools) != 0 {
		t.Fatalf("uncreated cache root: %v, %v", pools, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("measurement created the missing root: %v", err)
	}
	broken := filepath.Join(dir, "broken")
	if err := os.Symlink(missing, broken); err != nil {
		t.Fatal(err)
	}
	if _, err := MeasureCachePools(broken); err == nil {
		t.Fatal("dangling cache root was reported as an empty inventory")
	}
	file := write("not-a-directory", 1)
	if _, err := MeasureCachePools(file); err == nil {
		t.Fatal("invalid cache root was reported as an empty inventory")
	}
}

func TestEitherDatabaseNameCountsAsTheDatabase(t *testing.T) {
	for _, name := range []string{"cloudfield.db", "cloudfield.db-wal", "cloudfield.db", "cloudfield.db-wal", "cloudfield.db-shm"} {
		if kind, _ := componentOwner(name); kind != "database" {
			t.Errorf("%s counts as %s, want database", name, kind)
		}
	}
}

func TestAddCappedHoldsAtTheLargestSize(t *testing.T) {
	if got := addCapped(math.MaxUint64-1, 2); got != math.MaxUint64 {
		t.Errorf("addCapped past the largest size = %d", got)
	}
	if got := addCapped(1, 2); got != 3 {
		t.Errorf("addCapped(1, 2) = %d", got)
	}
}

func TestComponentOwnerNamesTheAssistantDirectory(t *testing.T) {
	for _, name := range []string{"assistant/mem-1", "assistant/mem-1/home/.claude/projects/a.jsonl", "assistant/mem-1/vm-databases/k/db.img"} {
		if kind, key := componentOwner(name); kind != "assistant" || key != "mem-1" {
			t.Errorf("%s belongs to %s %q, want assistant mem-1", name, kind, key)
		}
	}
}

// endlessStorage serves dir as a directory of empty files without end and
// counts the entries it hands out; asked for all of them, it fails.
type endlessStorage struct {
	fs.FS
	dir    string
	served *int
}

func (f endlessStorage) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil || name != f.dir {
		return file, err
	}
	return endlessDir{File: file, served: f.served}, nil
}

type endlessDir struct {
	fs.File
	served *int
}

func (d endlessDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		return nil, errors.New("asked for every entry of a directory that has no end")
	}
	list := make([]fs.DirEntry, n)
	for i := range list {
		list[i] = emptyFile{}
	}
	*d.served += n
	return list, nil
}

type emptyFile struct{}

func (emptyFile) Name() string               { return "f" }
func (emptyFile) IsDir() bool                { return false }
func (emptyFile) Type() fs.FileMode          { return 0 }
func (emptyFile) Info() (fs.FileInfo, error) { return emptyFile{}, nil }
func (emptyFile) Size() int64                { return 0 }
func (emptyFile) Mode() fs.FileMode          { return 0 }
func (emptyFile) ModTime() time.Time         { return time.Time{} }
func (emptyFile) Sys() any                   { return nil }

// A session's /tmp nested deeper than SessionDepth, or a checkout with
// more than SessionEntries entries, stops the walk in that session's
// trees and marks them, while another session and a home as deep are
// measured whole.
func TestASessionsTreePastTheCapsIsMarkedAndTheWalkMovesOn(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, size int) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	chain := strings.Repeat("d/", SessionDepth+2)
	write("scratch/run-deep/top.bin", 10)
	write("scratch/run-deep/"+chain+"bottom.bin", 1000)
	write("homes/member/"+chain+"bottom.bin", 1000)
	write("checkouts/run-wide/main.go", 20)
	if err := os.MkdirAll(filepath.Join(dir, "checkouts/run-wide/many"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("scratch/run-honest/a.bin", 100)
	write("checkouts/run-honest/main.go", 200)
	write("checkouts/run-honest-r1/lib.go", 30)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	var served int
	u := componentTree(endlessStorage{FS: root.FS(), dir: "checkouts/run-wide/many", served: &served}, newSeen(root))
	if served > SessionEntries+1 {
		t.Fatalf("the walk read %d entries of one session's directory, want at most %d", served, SessionEntries+1)
	}
	type got struct {
		bytes     uint64
		uncounted bool
	}
	want := map[[2]string]got{
		{"scratch", "run-deep"}:       {10, true},
		{"checkout", "run-wide"}:      {20, true},
		{"scratch", "run-honest"}:     {100, false},
		{"checkout", "run-honest"}:    {200, false},
		{"checkout", "run-honest-r1"}: {30, false},
		{"home", "member"}:            {1000, false},
	}
	for _, e := range u.Entries {
		if w, ok := want[[2]string{e.Kind, e.Key}]; ok {
			if (got{e.Bytes, e.Uncounted}) != w {
				t.Errorf("%s %s = %d bytes, uncounted %v; want %d, %v", e.Kind, e.Key, e.Bytes, e.Uncounted, w.bytes, w.uncounted)
			}
			delete(want, [2]string{e.Kind, e.Key})
		}
	}
	if len(want) != 0 {
		t.Errorf("entries missing: %v", want)
	}
	controller, sessions, partial, err := usageBytes(u, nil)
	if err != nil || !partial || controller != 1360 || sessions != 0 {
		t.Fatalf("capped usage: controller %d, sessions %d, partial %v, error %v", controller, sessions, partial, err)
	}
	if !slices.Contains(u.Warnings, "scratch: partial measurement: "+errTooDeep.Error()) || !slices.Contains(u.Warnings, "checkout: partial measurement: "+errTooMany.Error()) {
		t.Errorf("warnings = %q; want each cap named", u.Warnings)
	}
}

type vanishedStorage struct{ fs.FS }

func (f vanishedStorage) Open(name string) (fs.File, error) {
	if name == "temporary" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return f.FS.Open(name)
}

func TestUsageVanishedEntry(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"temporary", "kept"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	u := componentTree(vanishedStorage{root.FS()}, newSeen(root))
	controller, _, partial, err := usageBytes(u, nil)
	if err != nil || partial || controller != 4 {
		t.Fatalf("usage after removal: controller %d, partial %v, error %v", controller, partial, err)
	}
}
