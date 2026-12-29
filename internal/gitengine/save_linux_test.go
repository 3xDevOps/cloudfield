package gitengine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type runningSave struct {
	carriedSession
	run          *domain.Run
	archive, dir string
	kept         []artifact.Digest
	keep         func([]artifact.Digest) error
}

func startSaving(t *testing.T) *runningSave {
	t.Helper()
	s := newProofSession(t)
	run := capturedRun(s)
	archive := savedRepo(s.repo, run.ID)
	return &runningSave{carriedSession: s, run: run, archive: archive, dir: captureDir(archive, run.ID)}
}

func (s *runningSave) save(t *testing.T, n byte) ([]string, error) {
	t.Helper()
	writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), strconv.Itoa(int(n)))
	c := artifact.Capture{Run: s.run.ID, Generation: s.run.VMGeneration, Wake: 1, At: time.Unix(int64(n), 0), Live: true}
	return s.e.SaveRunning(t.Context(), s.run, c, SavedState{Point: artifact.Digest{n}, Conversation: "conversation-" + strconv.Itoa(int(n)), Keep: func(points ...artifact.Digest) error {
		if s.keep != nil {
			if err := s.keep(points); err != nil {
				return err
			}
		}
		s.kept = points
		return nil
	}})
}

func (s *runningSave) mustSave(t *testing.T, n byte, partial bool) {
	t.Helper()
	if left, err := s.save(t, n); err != nil || (len(left) > 0) != partial {
		t.Fatalf("save %d left out %v, %v", n, left, err)
	}
}

func (s *runningSave) check(t *testing.T, n byte) {
	t.Helper()
	digest, m, err := savedCapture(s.archive, s.run)
	if err != nil || m.State != (artifact.Digest{n}) || !slices.Contains(s.kept, m.State) {
		t.Fatalf("save %d: manifest %q, state %v, kept %v, %v", n, digest, m.State, s.kept, err)
	}
	if got, stateErr := s.e.SavedState(s.run); stateErr != nil || got != m.State {
		t.Fatalf("state disk %v, %v; want %v", got, stateErr, m.State)
	}
	if _, err = s.e.verifiedCapture(t.Context(), s.run.ID, s.archive, digest); err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, s.archive, "cat-file", "-p", m.Tree+":work.txt"); got != strconv.Itoa(int(n)) {
		t.Fatalf("work = %q, want %d", got, n)
	}
	at, err := s.e.LastSave(t.Context(), s.run)
	if err != nil || !at.Equal(time.Unix(int64(n), 0)) {
		t.Fatalf("last save = %v, %v; want %d", at, err, n)
	}
}

func (s carriedSession) conflict(t *testing.T) {
	t.Helper()
	g := &recoveryCheckout{t: t, dir: s.checkout}
	id := g.git("", strings.NewReader("theirs"), "hash-object", "-w", "--stdin")
	g.git("", strings.NewReader("100644 "+id+" 2\tconflicted.txt\n100644 "+id+" 3\tconflicted.txt\n"), "update-index", "--index-info")
}

func TestSaveAfterAnInterruptedOrDamagedCapture(t *testing.T) {
	for _, tc := range []struct {
		name, slot, fault string
		stop              bool
	}{
		{"damaged partial manifest", capturePartial, "damage", false},
		{"missing partial manifest", capturePartial, "missing", false},
		{"damaged partial pointer", capturePartial, "pointer", false},
		{"partial pointer names the whole save", capturePartial, "other", false},
		{"partial manifest read error", capturePartial, "io", true},
		{"partial pointer read error", capturePartial, "pointer io", true},
		{"damaged whole manifest", carryLatest, "damage", true},
		{"missing whole manifest", carryLatest, "missing", true},
		{"damaged whole pointer", carryLatest, "pointer", true},
		{"whole pointer names the partial save", carryLatest, "other", true},
		{"whole manifest read error", carryLatest, "io", true},
		{"whole pointer read error", carryLatest, "pointer io", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := startSaving(t)
			s.mustSave(t, 1, false)
			s.conflict(t)
			s.mustSave(t, 2, true)
			runCheckoutGit(t, s.checkout, "read-tree", "HEAD")
			s.check(t, 1)
			read := func(path string) string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			pointer := filepath.Join(s.dir, tc.slot)
			path := filepath.Join(s.dir, read(pointer)+".json")
			switch tc.fault {
			case "pointer", "pointer io", "other":
				path = pointer
			}
			good := read(path)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			switch tc.fault {
			case "damage", "pointer":
				writeCarryFile(t, path, "")
			case "io", "pointer io":
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			case "other":
				other := carryLatest
				if tc.slot == carryLatest {
					other = capturePartial
				}
				writeCarryFile(t, path, read(filepath.Join(s.dir, other)))
			}
			if tc.slot == capturePartial {
				s.check(t, 1)
			} else {
				if at, err := s.e.LastSave(t.Context(), s.run); err == nil || !at.IsZero() {
					t.Errorf("read damaged whole save as %v, %v", at, err)
				}
				if _, err := s.e.SavedState(s.run); err == nil {
					t.Error("recovered despite a damaged whole save")
				}
			}
			if tc.stop {
				if _, err := s.save(t, 3); err == nil {
					t.Fatal("a save went ahead despite a read failure")
				}
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
				writeCarryFile(t, path, good)
				s.check(t, 1)
				if !slices.Contains(s.kept, artifact.Digest{2}) {
					t.Fatal("the partial disk was dropped")
				}
			}
			s.mustSave(t, 4, false)
			s.check(t, 4)
			if _, err := os.Stat(filepath.Join(s.dir, capturePartial)); !errors.Is(err, fs.ErrNotExist) || !slices.Equal(s.kept, []artifact.Digest{{4}}) {
				t.Fatalf("partial after replacement: %v, kept %v", err, s.kept)
			}
		})
	}
}

func TestADamagedPartialAloneCanBeReplaced(t *testing.T) {
	s := startSaving(t)
	s.conflict(t)
	s.mustSave(t, 1, true)
	pointer := filepath.Join(s.dir, capturePartial)
	digest, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(s.dir, string(digest)+".json"), "")
	if _, err = s.e.SavedState(s.run); err == nil {
		t.Fatal("a damaged save was treated as no save")
	}
	fail := errors.New("cannot pin disk")
	s.keep = func([]artifact.Digest) error { return fail }
	var pins int
	for n := byte(2); n <= 3; n++ {
		if _, err = s.save(t, n); !errors.Is(err, fail) {
			t.Fatalf("failed retry: %v", err)
		}
		now := len(strings.Fields(runCheckoutGit(t, s.archive, "for-each-ref", "--format=%(refname)", capturePins, carryPins)))
		if pins > 0 && now > pins {
			t.Errorf("a failed retry left %d pins, up from %d", now, pins)
		}
		pins = now
	}
	if _, err = s.e.SavedState(s.run); err == nil {
		t.Error("a failed retry made a damaged save disappear")
	}
	s.keep = nil
	s.mustSave(t, 4, true)
	if got, err := s.e.SavedState(s.run); err != nil || got != (artifact.Digest{4}) {
		t.Fatalf("replacement state %v, %v", got, err)
	}
	if at, err := s.e.LastSave(t.Context(), s.run); err != nil || !at.IsZero() {
		t.Fatalf("partial advanced last save to %v, %v", at, err)
	}
}

func TestASaveCanBeRetriedAtEachPublicationStep(t *testing.T) {
	for _, step := range []string{"archive", "fork", "pack", "carry refs", "carry manifest", "tree ref", "capture manifest", "keep both", "keep latest"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			s := startSaving(t)
			s.mustSave(t, 1, false)
			gitBefore := checkoutGitState(t, s.checkout)
			fail := errors.New("storage interrupted")
			under := map[string]string{
				"archive":          filepath.Join(s.archive, "objects", "info"),
				"fork":             pinsPath(s.repo, savedBaseRef(s.run.ID, s.base)),
				"pack":             filepath.Join(s.archive, "objects", "pack"),
				"carry refs":       pinsPath(s.archive, carryPrefix(s.run.ID)),
				"carry manifest":   carryDir(s.archive, s.run.ID),
				"tree ref":         pinsPath(s.archive, capturePrefix(s.run.ID)),
				"capture manifest": s.dir,
			}
			s.e.synced = func(path string) error {
				if root := under[step]; root != "" && (path == root || strings.HasPrefix(path, root+string(filepath.Separator))) {
					return fail
				}
				return nil
			}
			s.keep = func(points []artifact.Digest) error {
				if step == "keep both" && len(points) == 2 || step == "keep latest" && len(points) == 1 {
					return fail
				}
				return nil
			}
			if _, err := s.save(t, 2); !errors.Is(err, fail) {
				t.Fatalf("interrupt at %s: %v", step, err)
			}
			s.e.synced, s.keep = nil, nil
			if step == "keep latest" {
				s.check(t, 2)
				if !slices.Contains(s.kept, artifact.Digest{1}) {
					t.Fatal("previous disk dropped before cleanup")
				}
			} else {
				s.check(t, 1)
			}
			s.mustSave(t, 3, false)
			s.check(t, 3)
			if !slices.Equal(s.kept, []artifact.Digest{{3}}) || checkoutGitState(t, s.checkout) != gitBefore {
				t.Fatal("retry left extra disks or changed the checkout")
			}
		})
	}
}

func TestASaveReplacesInterruptedWrites(t *testing.T) {
	s := startSaving(t)
	s.mustSave(t, 1, false)
	index, err := s.e.snapshotStorePath(s.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	carry := carryDir(s.archive, s.run.ID)
	objects := filepath.Join(s.archive, "objects")
	temps := []string{
		filepath.Join(index, commitIndexName+".lock"),
		filepath.Join(s.dir, "latest.tmp-123"),
		filepath.Join(s.dir, "partial.tmp-123"),
		filepath.Join(s.dir, "capture.json.tmp-123"),
		filepath.Join(carry, "latest.tmp-123"),
		filepath.Join(carry, "carry.json.tmp-123"),
	}
	for _, path := range temps {
		writeCarryFile(t, path, "interrupted")
	}
	writeCarryFile(t, filepath.Join(carry, carryLatest), "")
	writeCarryFile(t, filepath.Join(objects, "info", "alternates"), "")
	runCheckoutGit(t, s.repo, "update-ref", "-d", savedBaseRef(s.run.ID, s.base))
	s.mustSave(t, 2, false)
	s.check(t, 2)
	for _, path := range temps {
		if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s survived: %v", path, err)
		}
	}
	if got := runCheckoutGit(t, s.repo, "rev-parse", savedBaseRef(s.run.ID, s.base)); got != s.base {
		t.Fatalf("fork = %s", got)
	}
}

func TestCompactionDropsInterruptedWrites(t *testing.T) {
	for _, name := range []string{"incoming", "tmp_pack_left", "tmp_idx_left", "pack-" + strings.Repeat("a", 40) + ".idx", "pack-" + strings.Repeat("b", 40) + ".rev"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := startSaving(t)
			s.mustSave(t, 1, false)
			objects := filepath.Join(s.archive, "objects")
			path := filepath.Join(objects, "pack", name)
			left := path
			if name == "incoming" {
				incoming, err := os.MkdirTemp(objects, "tmp_objdir-incoming-")
				if err != nil {
					t.Fatal(err)
				}
				if err = os.Mkdir(filepath.Join(incoming, "pack"), 0o700); err != nil {
					t.Fatal(err)
				}
				path, left = filepath.Join(incoming, "pack", "tmp_pack_left"), incoming
			}
			runCheckoutGit(t, s.repo, "config", boundKey, "65536")
			writeCarryFile(t, path, strings.Repeat("x", 160<<10))
			s.mustSave(t, 2, false)
			s.check(t, 2)
			if _, err := os.Stat(left); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("left after compaction: %v", err)
			}
		})
	}
}

func TestASaveVerifiesEachDependencyBeforeRecovery(t *testing.T) {
	s := startSaving(t)
	s.mustSave(t, 1, false)
	digest, m, err := savedCapture(s.archive, s.run)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("unavailable packs", func(t *testing.T) {
		pack := filepath.Join(s.archive, "objects", "pack")
		away := filepath.Join(t.TempDir(), "pack")
		if moveErr := os.Rename(pack, away); moveErr != nil {
			t.Fatal(moveErr)
		}
		if _, verifyErr := s.e.verifiedCapture(t.Context(), s.run.ID, s.archive, digest); verifyErr == nil {
			t.Error("verified a save without its packs")
		}
		if moveErr := os.Rename(away, pack); moveErr != nil {
			t.Fatal(moveErr)
		}
		s.check(t, 1)
	})
	for name, path := range map[string]string{
		"tree ref":       pinsPath(s.archive, capturePrefix(s.run.ID)+digest+captureTree),
		"carry ref":      pinsPath(s.archive, carryPrefix(s.run.ID)+m.Carry+"/0"),
		"carry manifest": filepath.Join(carryDir(s.archive, s.run.ID), m.Carry+".json"),
	} {
		t.Run(name, func(t *testing.T) {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			writeCarryFile(t, path, "")
			if _, verifyErr := s.e.verifiedCapture(t.Context(), s.run.ID, s.archive, digest); verifyErr == nil {
				t.Error("verified a damaged save")
			}
			writeCarryFile(t, path, string(data))
			s.check(t, 1)
		})
	}
}

func TestAnInterruptedCompactionKeepsThePreviousPacks(t *testing.T) {
	s := startSaving(t)
	s.mustSave(t, 1, false)
	pack := filepath.Join(s.archive, "objects", "pack")
	before, err := os.ReadDir(pack)
	if err != nil || len(before) == 0 {
		t.Fatalf("original pack files: %v, %v", before, err)
	}
	writeCarryFile(t, filepath.Join(pack, "tmp_pack_left"), strings.Repeat("x", 160<<10))
	runCheckoutGit(t, s.repo, "config", boundKey, "65536")
	fail := errors.New("cannot sync new pack")
	s.e.synced = func(path string) error {
		if filepath.Dir(path) == pack && filepath.Ext(path) == ".pack" {
			return fail
		}
		return nil
	}
	if _, err = s.save(t, 2); !errors.Is(err, fail) {
		t.Fatalf("interrupted compaction: %v", err)
	}
	s.e.synced = nil
	for _, file := range before {
		if _, err = os.Stat(filepath.Join(pack, file.Name())); err != nil {
			t.Fatal(err)
		}
	}
	s.check(t, 1)
	s.mustSave(t, 3, false)
	s.check(t, 3)
}

func TestASaveLeavesAnExistingGitLockAlone(t *testing.T) {
	s := startSaving(t)
	s.mustSave(t, 1, false)
	lock := pinsPath(s.repo, savedBaseRef(s.run.ID, s.base)) + ".lock"
	writeCarryFile(t, lock, "held")
	if _, err := s.save(t, 2); err == nil {
		t.Fatal("a save replaced a locked ref")
	}
	if data, err := os.ReadFile(lock); err != nil || string(data) != "held" {
		t.Fatalf("lock %q, %v", data, err)
	}
	s.check(t, 1)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	s.mustSave(t, 3, false)
	s.check(t, 3)
}

func TestPublishLastWholeSaveAfterMachineRemoval(t *testing.T) {
	for _, tc := range []struct {
		name, damaged  string
		whole, publish bool
	}{
		{"later partial missing", capturePartial, true, true},
		{"only partial missing", capturePartial, false, false},
		{"whole missing", carryLatest, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := startSaving(t)
			var whole string
			if tc.whole {
				s.mustSave(t, 1, false)
				var err error
				whole, _, err = namedCapture(s.archive, s.run.ID, carryLatest)
				if err != nil || whole == "" {
					t.Fatalf("whole save %q: %v", whole, err)
				}
			}
			s.conflict(t)
			s.mustSave(t, 2, true)
			damaged, _, err := namedCapture(s.archive, s.run.ID, tc.damaged)
			if err != nil || damaged == "" {
				t.Fatalf("save to remove %q: %v", damaged, err)
			}
			if err = os.Remove(filepath.Join(s.dir, damaged+".json")); err != nil {
				t.Fatal(err)
			}
			saved, err := s.e.LastSaved(s.run)
			if !tc.publish {
				if err == nil || saved.Digest != "" {
					t.Fatalf("selected %+v without a readable save: %v", saved, err)
				}
				return
			}
			if err != nil || saved.Digest != whole || saved.State != (artifact.Digest{1}) || saved.Conversation != "conversation-1" || len(saved.LeftOut) != 0 {
				t.Fatalf("selected %+v, %v; want the whole save %s", saved, err, whole)
			}
			published, err := s.e.PublishSaved(t.Context(), s.run, saved.Digest, "saved work", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := runCheckoutGit(t, s.repo, "show", published.Commit+":work.txt"); got != "1" {
				t.Fatalf("published %q, want the whole save", got)
			}
		})
	}
}
