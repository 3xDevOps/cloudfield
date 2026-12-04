package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// replacedRuntime keeps, as the VM runtime does, the Docker containers VMs
// replaced as members' terminals.
type replacedRuntime struct {
	*cacheImageRuntime
	mu sync.Mutex
	// kept is the image each container holds, as Docker makes every
	// container do, by the container's creation key. running says that
	// they would not stop.
	kept    map[string]string
	running bool
}

func (r *replacedRuntime) RemoveReplacedContainer(_ context.Context, key string, onlyStopped bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	image, ok := r.kept[key]
	if !ok || onlyStopped && r.running {
		return false, nil
	}
	delete(r.kept, key)
	r.holdImage(image, false)
	return true, nil
}

func (r *replacedRuntime) left() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.kept)
}

func (r *replacedRuntime) setRunning(running bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running = running
}

// dockerEra is what a server that moved to session VMs finds in Docker.
type dockerEra struct {
	rt *replacedRuntime
	// other is a second member. Its replaced terminal container holds
	// heldUntagged, a save of its own that Docker left without a tag.
	other domain.MemberID
	// current is the first member's saved image and orphan a save of theirs
	// Docker left without a tag. Their replaced terminal container holds
	// heldTag, an older save.
	current, orphan, heldTag, heldUntagged string
	// unowned are images Cloudfield did not commit for this server's
	// members: tagged and untagged ones without its labels, and an untagged
	// save of another server's member.
	unowned []string
}

func newDockerEraEnv(t *testing.T, mutate func(*Config)) (*testEnv, *replacedRuntime) {
	t.Helper()
	rt := &replacedRuntime{}
	e := newTestEnv(t, func(cfg *Config) {
		rt.cacheImageRuntime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
		cfg.Runtime = rt
		if mutate != nil {
			mutate(cfg)
		}
	})
	return e, rt
}

func newDockerEra(t *testing.T, e *testEnv, rt *replacedRuntime) dockerEra {
	t.Helper()
	other := &domain.Member{DisplayName: "Bo", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	repo, key, otherKey := memberImageRepo(e.member.ID), terminalCreationKey(e.member.ID), terminalCreationKey(other.ID)
	era := dockerEra{
		other:   other.ID,
		current: repo + ":current", orphan: "sha256:orphan", heldTag: repo + ":docker", heldUntagged: "sha256:held",
		unowned: []string{"registry.example/unrelated:v1", "sha256:unrelated", "sha256:elsewhere"},
	}
	if err := e.db.UpdateMemberImage(t.Context(), e.member.ID, era.current); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.images = map[string]string{era.current: "image", era.heldTag: "image", era.unowned[0]: "image"}
	e.rt.untagged = map[string]string{era.orphan: key, era.heldUntagged: otherKey, era.unowned[1]: "", era.unowned[2]: "terminal:mem-elsewhere"}
	e.rt.mu.Unlock()
	e.rt.holdImage(era.heldTag, true)
	e.rt.holdImage(era.heldUntagged, true)
	rt.mu.Lock()
	rt.kept = map[string]string{key: era.heldTag, otherKey: era.heldUntagged}
	rt.mu.Unlock()
	era.rt = rt
	return era
}

func (era dockerEra) requireKept(t *testing.T, when string, images ...string) {
	t.Helper()
	for _, image := range images {
		if !era.rt.hasImage(image) {
			t.Fatalf("%s removed %s", when, image)
		}
	}
}

func TestSweepRemovesUntaggedSavedImagesNoContainerUses(t *testing.T) {
	e, rt := newDockerEraEnv(t, nil)
	era := newDockerEra(t, e, rt)
	e.sched.sweepCaches(t.Context(), false)
	if era.rt.hasImage(era.orphan) {
		t.Fatal("one cleanup pass kept an untagged saved image no container uses")
	}
	era.requireKept(t, "the cleanup", append(era.unowned, era.current)...)
}

func TestSweepLeavesImagesAReplacedContainerHolds(t *testing.T) {
	e, rt := newDockerEraEnv(t, nil)
	era := newDockerEra(t, e, rt)
	handler := &recordingSlogHandler{}
	previous := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(previous) })
	for range 3 {
		e.sched.sweepCaches(t.Context(), false)
	}
	era.requireKept(t, "a cleanup pass", era.heldTag, era.heldUntagged)
	if handler.hasMessage("scheduler: clean member environment images") {
		t.Fatal("a cleanup pass warned about an image a replaced container still holds")
	}
	for _, member := range []domain.MemberID{e.member.ID, era.other} {
		info, err := e.sched.cfg.Homes.ReadCache(member, "terminal")
		if err != nil || info.CleanupError != "" {
			t.Fatalf("cache status of %s after the cleanup = %q, %v, want no failed cleanup", member, info.CleanupError, err)
		}
	}
	if era.rt.left() != 2 {
		t.Fatal("the hourly cleanup removed a replaced container")
	}
}

func TestReclaimDiskRemovesReplacedTerminalsLastOneAtATime(t *testing.T) {
	e, rt := newDockerEraEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	era := newDockerEra(t, e, rt)
	run := closeRetained(t, e, "closed session")
	var free atomic.Uint64
	// enough frees the disk once reclaim has brought it about.
	reclaim := func(enough func() bool) {
		t.Helper()
		free.Store(1 << 30)
		e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			if enough() {
				free.Store(80 << 30)
			}
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free.Load()}, nil
		}
		e.sched.reclaimDisk(t.Context(), "")
	}

	free.Store(14 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if era.rt.left() != 2 {
		t.Fatal("reclaim removed a replaced container above the floor's headroom")
	}

	reclaim(func() bool { return e.rt.byName(string(run.ID)) == nil })
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("reclaim below the floor kept the closed session's container")
	}
	if era.rt.left() != 2 {
		t.Fatal("reclaim removed a replaced container when a closed session's container was enough")
	}
	era.requireKept(t, "reclaim that an earlier step satisfied", era.heldTag, era.heldUntagged)

	reclaim(func() bool { return era.rt.left() < 2 })
	if left := era.rt.left(); left != 1 {
		t.Fatalf("reclaim that one replaced container satisfied left %d of 2", left)
	}
	era.requireKept(t, "reclaim that stopped before its closing image sweep", era.heldTag, era.heldUntagged)

	// A pass sweeps what nobody loses at most every reclaimSweepEvery, so
	// from here only the ladder's closing sweep removes an image.
	oneImage := func() bool { return era.rt.hasImage(era.heldTag) != era.rt.hasImage(era.heldUntagged) }
	era.rt.setRunning(true)
	reclaim(oneImage)
	if era.rt.left() != 1 {
		t.Fatal("reclaim removed a replaced container that is still running")
	}
	if !oneImage() {
		t.Fatal("the closing sweep did not remove exactly the image the removed container held")
	}

	era.rt.setRunning(false)
	reclaim(func() bool { return false })
	if era.rt.left() != 0 {
		t.Fatal("reclaim that every earlier step left short kept a stopped replaced container")
	}
	if era.rt.hasImage(era.heldTag) || era.rt.hasImage(era.heldUntagged) {
		t.Fatal("reclaim kept an image only a replaced container held")
	}
	era.requireKept(t, "reclaim", append(era.unowned, era.current)...)
}

// A reset or a removal ends a member's environment container, and so the
// one the server kept in Docker for a switch back, running or not.
func TestResetAndMemberRemovalRemoveTheReplacedTerminal(t *testing.T) {
	e, rt := newDockerEraEnv(t, nil)
	era := newDockerEra(t, e, rt)
	era.rt.setRunning(true)
	if err := e.sched.ResetEnvironment(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if era.rt.left() != 1 || era.rt.hasImage(era.heldTag) || !era.rt.hasImage(era.heldUntagged) {
		t.Fatal("a reset did not remove exactly the member's replaced container and the image it held")
	}

	if err := e.sched.WithStoppedTerminal(t.Context(), era.other, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if era.rt.left() != 0 {
		t.Fatal("removing a member kept their replaced container")
	}
	e.sched.sweepCaches(t.Context(), false)
	if era.rt.hasImage(era.heldUntagged) {
		t.Fatal("the cleanup after a member's removal kept the image their replaced container held")
	}
	era.requireKept(t, "a reset and a removal", era.unowned...)
}
