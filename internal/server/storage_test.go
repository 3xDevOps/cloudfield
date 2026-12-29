package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/evidence"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestServerDiskDurableOwnershipAndPrivacy(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	write := func(name string, body []byte) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	finished, future, past := now.Add(-96*time.Hour), now.Add(time.Hour), now.Add(-time.Hour)
	cases := []struct {
		name    string
		kept    bool
		pending bool
		corrupt bool
		reason  string
	}{
		{name: "ended", reason: "Checkout of an ended session"},
		{name: "sandbox kept by an older server", kept: true, reason: "Sandbox of an ended session"},
		{name: "evidence pending", pending: true, reason: "Evidence preservation pending"},
		{name: "unknown lifecycle", corrupt: true},
	}
	runs := make([]*domain.Run, 0, len(cases))
	for _, tc := range cases {
		run := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Task: tc.name, Harness: "fake", Mode: domain.LaunchHeadless, Status: domain.RunCompleted, FinishedAt: &finished}
		if err := s.db.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		run.Worktree = filepath.Join(root, "checkouts", string(run.ID))
		if err := s.db.UpdateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join("checkouts", string(run.ID), "result"), []byte("retained work"))
		write(filepath.Join("checkouts", string(run.ID)+".diffsnap", "object"), []byte("history"))
		write(filepath.Join("transcripts", string(run.ID)+".cast"), []byte("run transcript"))
		if tc.kept || tc.pending {
			body, err := json.Marshal(map[string]any{"run_id": run.ID, "container_id": "retained-container", "retained": true, "retained_until": future, "evidence_pending": tc.pending})
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join("scheduler", string(run.ID)+".json"), body)
		} else if tc.corrupt {
			write(filepath.Join("scheduler", string(run.ID)+".json"), []byte("not JSON"))
		}
		runs = append(runs, run)
	}
	write(filepath.Join("homes", string(admin.ID), "private-token"), []byte("secret content"))
	for _, pool := range []string{"runs", "terminal"} {
		write(filepath.Join("home-caches", string(admin.ID), pool, "data", "package"), []byte("cache"))
	}
	write("profiles/profile", []byte("profile bytes"))
	packet := &store.EvidencePacket{WorkspaceID: workspace.ID, RunID: runs[0].ID, CreatorID: admin.ID, Trigger: store.EvidenceFinish, Objective: "evidence", ExpiresAt: &past, IdempotencyKey: "storage-expiry"}
	if err := s.db.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join("evidence", evidence.StorageKey(packet)+".transcript"), []byte("durable evidence"))
	readDisk := func(member domain.MemberID) (protocol.ServerDiskResult, string) {
		t.Helper()
		raw, err := s.ssh.Local(member).Call(t.Context(), protocol.MethodServerDisk, nil)
		if err != nil {
			t.Fatal(err)
		}
		var result protocol.ServerDiskResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result, string(raw)
	}
	result, raw := readDisk(admin.ID)
	if result.TotalBytes == 0 || result.HomeBytes == 0 || result.EvidenceBytes == 0 || result.OtherBytes == 0 || result.SnapshotBytes == 0 || result.SnapshotBytes >= result.WorktreeBytes {
		t.Fatalf("missing storage data: %+v", result)
	}
	if result.CacheBytes != 10 {
		t.Fatalf("cache aggregate = %d, want independent pool bytes", result.CacheBytes)
	}
	cachePools := make(map[string]bool)
	for _, entry := range result.Entries {
		if entry.Kind != "cache" {
			continue
		}
		cachePools[entry.Pool] = true
		if entry.OwnerKind != "member" || entry.OwnerID != string(admin.ID) || entry.Bytes != 5 || entry.Reason == "" {
			t.Fatalf("cache pool attribution: %+v", entry)
		}
		if entry.Error == "" || entry.RetainedUntil != "" {
			t.Fatalf("missing ownership metadata must not promise age-based cleanup: %+v", entry)
		}
	}
	if !cachePools["runs"] || !cachePools["terminal"] || len(cachePools) != 2 {
		t.Fatalf("missing cache ownership pools: %v", cachePools)
	}
	if result.Docker == nil || result.Docker.Error == "" || result.Docker.ImagesBytes != nil {
		t.Fatalf("unavailable Docker was presented as measured: %+v", result.Docker)
	}
	for _, private := range []string{root, "private-token", "secret content", "retained-container"} {
		if strings.Contains(raw, private) {
			t.Fatalf("inventory leaked %q", private)
		}
	}
	for i, tc := range cases {
		for _, kind := range []string{"checkout", "snapshot", "transcript"} {
			found := false
			for _, entry := range result.Entries {
				if entry.OwnerID == string(runs[i].ID) && entry.Kind == kind {
					found = true
					if kind != "checkout" {
						if entry.RetainedUntil != "" || entry.Error != "" {
							t.Errorf("history inherited compute expiry or uncertainty: %+v", entry)
						}
						continue
					}
					if entry.RetainedUntil != "" || !strings.HasPrefix(entry.Reason, tc.reason) {
						t.Errorf("%s: checkout = %+v, want no deadline and a reason starting %q", tc.name, entry, tc.reason)
					}
					if tc.corrupt && entry.Error == "" {
						t.Errorf("corrupt ownership has no error: %+v", entry)
					}
				}
			}
			if !found {
				t.Errorf("missing %s/%s", tc.name, kind)
			}
		}
	}
	foundEvidence := false
	for _, entry := range result.Entries {
		if entry.Kind == "evidence" && entry.OwnerID == string(runs[0].ID) && strings.Contains(entry.Reason, "expiry passed") && entry.RetainedUntil == past.Format(time.RFC3339Nano) {
			foundEvidence = true
		}
	}
	if !foundEvidence {
		t.Fatal("durable evidence expiry/owner not attributed")
	}
	for _, role := range []domain.Role{domain.RoleCollaborator, domain.RoleViewer} {
		member := &domain.Member{DisplayName: string(role), TailnetLogin: fmt.Sprintf("%s@example.test", role), Role: role}
		if err := s.db.CreateMember(t.Context(), member); err != nil {
			t.Fatal(err)
		}
		got, body := readDisk(member.ID)
		if got.CacheBytes != result.CacheBytes {
			t.Fatalf("%s did not receive safe aggregate cache usage", role)
		}
		if len(got.Entries) != 0 || got.Truncated || strings.Contains(body, string(runs[0].ID)) || strings.Contains(body, string(admin.ID)) {
			t.Fatalf("%s received private owners: %s", role, body)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "checkouts", string(runs[0].ID), "result")); err != nil {
		t.Fatalf("report removed expired data: %v", err)
	}
}

func TestServerDiskBoundsLargestUnknownOwners(t *testing.T) {
	s, root, admin, _ := newWorkspaceDeletionServer(t)
	var expected uint64
	for i := 1; i <= 60; i++ {
		path := filepath.Join(root, "checkouts", fmt.Sprintf("unknown-%02d", i), "file")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, i), 0o600); err != nil {
			t.Fatal(err)
		}
		expected += uint64(i)
	}
	raw, err := s.ssh.Local(admin.ID).Call(t.Context(), protocol.MethodServerDisk, nil)
	if err != nil {
		t.Fatal(err)
	}
	var result protocol.ServerDiskResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != storageEntryLimit || !result.Truncated || result.WorktreeBytes != expected {
		t.Fatalf("bounded inventory lost aggregate usage: %+v", result)
	}
	var previous = ^uint64(0)
	for _, entry := range result.Entries {
		if entry.Bytes > previous {
			t.Fatal("inventory is not largest first")
		}
		previous = entry.Bytes
		if entry.Kind == "checkout" && (entry.OwnerID != "" || !strings.Contains(entry.Reason, "No durable owner")) {
			t.Fatalf("unknown storage given deletion authority: %+v", entry)
		}
	}
	if strings.Contains(string(raw), "unknown-") {
		t.Fatal("unowned private directory names leaked")
	}
}

func TestHistoryRetentionIsIndependentOfCheckout(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	now := time.Now().UTC()
	finished := now.Add(-30 * 24 * time.Hour)
	run := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Task: "durable history", Harness: "fake", Mode: domain.LaunchHeadless, Status: domain.RunCompleted, FinishedAt: &finished}
	if err := s.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	deps := Deps{Store: s.db, Spares: s.db.WithSpares(), Runs: s.sched, DataDir: root}
	for _, checkout := range []string{filepath.Join(root, "checkouts", string(run.ID)), ""} {
		run.Worktree = checkout
		if err := s.db.UpdateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		u := disk.Usage{Entries: []disk.Entry{
			{Kind: "transcript", Key: string(run.ID)},
			{Kind: "snapshot", Key: string(run.ID)},
		}}
		attributeStorage(t.Context(), deps, &u, now)
		for _, entry := range u.Entries {
			if entry.OwnerKind != "run" || entry.OwnerID != string(run.ID) || entry.RetainedUntil != nil || entry.Error != "" {
				t.Fatalf("history inherited checkout cleanup policy: %+v", entry)
			}
		}
	}
}

type sizedRuntime struct {
	runtime.Runtime
	sizes   map[string]uint64
	err     error
	calls   *atomic.Int32
	release chan struct{}
}

func (r sizedRuntime) ContainerSizes(context.Context) (map[string]uint64, error) {
	if r.calls != nil {
		r.calls.Add(1)
		<-r.release
	}
	return r.sizes, r.err
}

func TestServerDiskAttributesContainerSizes(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	run := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Task: "scratch in /tmp", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := s.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	spare := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Harness: "fake", Mode: domain.LaunchACP, Status: domain.RunRunning, Spare: true}
	if err := s.db.CreateRun(t.Context(), spare); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	rt := sizedRuntime{calls: &calls, release: make(chan struct{}), sizes: map[string]uint64{
		"terminal:" + string(admin.ID):       2 << 20,
		string(run.ID):                       47 << 30,
		string(spare.ID):                     3 << 20,
		"harness-update-" + string(admin.ID): 5,
	}}
	gauge := newStorageGauge(Deps{Store: s.db, Spares: s.db.WithSpares(), Runtime: rt, DataDir: root})
	read := func() disk.Usage {
		t.Helper()
		u, err := gauge.Usage(t.Context())
		if err != nil {
			t.Fatalf("Usage: %v", err)
		}
		return u
	}
	for range 2 {
		if waiting := read(); waiting.ContainersAt != nil || len(waiting.Containers) != 0 {
			t.Fatalf("a reading waited for the measurement: %+v", waiting)
		}
	}
	close(rt.release)
	var u disk.Usage
	for deadline := time.Now().Add(10 * time.Second); u.ContainersAt == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("container sizes were never reported")
		}
		u = read()
	}
	want := []disk.Container{
		{OwnerKind: "run", OwnerID: string(run.ID), MemberID: string(admin.ID), Bytes: 47 << 30},
		{OwnerKind: "member", OwnerID: string(admin.ID), MemberID: string(admin.ID), Bytes: 2 << 20},
	}
	if !slices.Equal(u.Containers, want) || u.ContainersError != "" {
		t.Fatalf("containers = %+v (%q), want %+v", u.Containers, u.ContainersError, want)
	}

	heir := &domain.Member{DisplayName: "Grace", TailnetLogin: "grace@example.test", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(t.Context(), heir); err != nil {
		t.Fatal(err)
	}
	if err := s.db.TransferRun(t.Context(), run.ID, heir.ID); err != nil {
		t.Fatal(err)
	}
	// Within the walk's TTL: the handoff still shows on the next reading.
	u = read()
	if len(u.Containers) != 2 || u.Containers[0].MemberID != string(heir.ID) {
		t.Fatalf("handed-off run kept its previous owner: %+v", u.Containers)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("readings started %d measurements, want one", got)
	}
}

func TestTheGaugeReadsEachSessionsLayerCheckoutsAndTmp(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	var runs [2]domain.RunID
	for i := range runs {
		run := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Harness: "fake", Mode: domain.LaunchACP, Status: domain.RunRunning}
		if err := s.db.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		runs[i] = run.ID
	}
	for name, size := range map[string]int{
		filepath.Join("checkouts", string(runs[0]), "main.go"):                          100,
		filepath.Join("checkouts", string(domain.RepoKey(runs[0], 1)), "lib.go"):        20,
		filepath.Join("checkouts", string(runs[0])+".diffsnap", "index"):                7,
		filepath.Join("scratch", string(runs[0]), "build.out"):                          300,
		filepath.Join("scratch", "terminal-"+string(admin.ID), "notes"):                 5,
		filepath.Join("transcripts", string(runs[0])+".cast"):                           9,
		filepath.Join("home-caches", string(admin.ID), "runs", "go-build", "cache.bin"): 11,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A /tmp nested past the walk's cap is not counted, and says so.
	deep := filepath.Join(root, "scratch", string(runs[1]), strings.Repeat("d/", disk.SessionDepth+2))
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "bottom"), make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	// Larger entries than the session's own, past the list's cut.
	for i := range storageEntryLimit {
		if err := os.WriteFile(filepath.Join(root, "transcripts", fmt.Sprintf("old-%d.cast", i)), make([]byte, 1000), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rt := sizedRuntime{sizes: map[string]uint64{
		string(runs[0]): 4000, string(runs[1]): 50, "terminal:" + string(admin.ID): 2,
	}}
	before := time.Now().UTC()
	gauge := newStorageGauge(Deps{Store: s.db, Spares: s.db.WithSpares(), Runtime: rt, DataDir: root})
	var got map[domain.RunID]runtime.DiskParts
	var at time.Time
	for deadline := time.Now().Add(10 * time.Second); got == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the session disks were never read")
		}
		var err error
		if got, at, err = gauge.sessionDisks(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	want := map[domain.RunID]runtime.DiskParts{
		runs[0]: {Root: 4000, Data: 300, Checkouts: 120},
		runs[1]: {Root: 50, Uncounted: true},
	}
	if !maps.Equal(got, want) {
		t.Fatalf("session disks = %+v, want %+v", got, want)
	}
	if at.Before(before) || at.After(time.Now()) {
		t.Fatalf("read at %v, want between the gauge's start %v and now", at, before)
	}

	// A failed daemon reading leaves the walk's parts to judge on, and is
	// logged once.
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	gauge.containers.measure(sizedRuntime{err: errors.New("docker container sizes unavailable")})
	want = map[domain.RunID]runtime.DiskParts{
		runs[0]: {Data: 300, Checkouts: 120},
		runs[1]: {Uncounted: true},
	}
	for range 2 {
		var err error
		if got, at, err = gauge.sessionDisks(t.Context()); !maps.Equal(got, want) || err != nil || at.Before(before) {
			t.Fatalf("a failed daemon reading gave %+v at %v, %v; want %+v from the walk", got, at, err, want)
		}
	}
	if n := strings.Count(logged.String(), "docker container sizes unavailable"); n != 1 {
		t.Fatalf("the daemon's failure was logged %d times, want once:\n%s", n, logged.String())
	}
}

// heldStorage holds the walk of the whole data directory in its Docker
// storage reading until the test ends.
type heldStorage struct {
	sizedRuntime
	held chan struct{}
}

func (r heldStorage) StorageUsage(context.Context, string) disk.DockerUsage {
	<-r.held
	return disk.DockerUsage{}
}

// The disk limit reads its own walk of the session trees, so a walk of the
// whole data directory that never ends does not hold it back.
func TestSessionDisksAreReadWhileTheWholeWalkIsHeld(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	run := &domain.Run{WorkspaceID: workspace.ID, MemberID: admin.ID, Harness: "fake", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err := s.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{
		filepath.Join("scratch", string(run.ID), "build.out"):       300,
		filepath.Join("checkouts", string(run.ID), "main.go"):       100,
		filepath.Join("homes", string(admin.ID), ".cache", "blob"):  9,
		filepath.Join("home-caches", string(admin.ID), "runs", "c"): 11,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	rt := heldStorage{sizedRuntime{sizes: map[string]uint64{string(run.ID): 4000}}, held}
	before := time.Now().UTC()
	gauge := newStorageGauge(Deps{Store: s.db, Spares: s.db.WithSpares(), Runtime: rt, DataDir: root})
	var got map[domain.RunID]runtime.DiskParts
	var at time.Time
	for deadline := time.Now().Add(10 * time.Second); got == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the session disks were never read while the whole walk was held")
		}
		var err error
		if got, at, err = gauge.sessionDisks(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if want := (runtime.DiskParts{Root: 4000, Data: 300, Checkouts: 100}); len(got) != 1 || got[run.ID] != want || at.Before(before) || at.After(time.Now()) {
		t.Fatalf("session disks = %+v at %v, want %v for %s read after %v", got, at, want, run.ID, before)
	}
	short, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := gauge.walks.Usage(short); !errors.Is(err, disk.ErrMeasuring) {
		t.Fatalf("the whole walk answered %v; want it still held", err)
	}
}

func TestContainerSizesKeepLastMeasurementThroughFailure(t *testing.T) {
	// A recent start keeps read from launching its own measurement.
	c := containerSizes{started: time.Now()}
	c.measure(sizedRuntime{sizes: map[string]uint64{"run-1": 1}})
	first, at, failure := c.read(sizedRuntime{})
	if first["run-1"] != 1 || at == nil || failure != "" {
		t.Fatalf("first measurement = %v at %v (%q)", first, at, failure)
	}

	c.measure(sizedRuntime{err: errors.New("docker container sizes unavailable")})
	kept, keptAt, failure := c.read(sizedRuntime{})
	if kept["run-1"] != 1 || keptAt != at || failure != "docker container sizes unavailable" {
		t.Fatalf("failed measurement = %v at %v (%q), want the previous sizes", kept, keptAt, failure)
	}

	c.measure(sizedRuntime{sizes: map[string]uint64{"run-1": 2}})
	recovered, _, failure := c.read(sizedRuntime{})
	if recovered["run-1"] != 2 || failure != "" {
		t.Fatalf("recovered measurement = %v (%q)", recovered, failure)
	}
}

type measuredSandboxes map[domain.RunID]protocol.RunSandbox

func (m measuredSandboxes) Sandbox(run domain.RunID) protocol.RunSandbox {
	if sandbox, ok := m[run]; ok {
		return sandbox
	}
	return protocol.RunSandbox{State: protocol.SandboxNone}
}

// server.disk lists what each session holds, largest first: an open
// session's sandbox at its last measure with its limit, and the checkout
// kept for one with no sandbox; a member sees only their own.
func TestServerDiskListsEachSessionLargestFirst(t *testing.T) {
	s, root, admin, workspace := newWorkspaceDeletionServer(t)
	other := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.test", Role: domain.RoleCollaborator}
	if err := s.db.CreateMember(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	session := func(member domain.MemberID, status domain.RunStatus, spare bool, checkout int) domain.RunID {
		t.Helper()
		run := &domain.Run{WorkspaceID: workspace.ID, MemberID: member, Harness: "fake", Mode: domain.LaunchACP, Status: status, Spare: spare}
		if err := s.db.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		if checkout > 0 {
			p := filepath.Join(root, "checkouts", string(run.ID), "main.go")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, make([]byte, checkout), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return run.ID
	}
	measured := func(state string, bytes int64) protocol.RunSandbox {
		return protocol.RunSandbox{State: state, Disk: &protocol.RunDisk{Bytes: bytes, LimitBytes: 32 << 30}}
	}
	large := session(admin.ID, domain.RunRunning, false, 0)
	small := session(other.ID, domain.RunNeedsAttention, false, 0)
	spare := session(admin.ID, domain.RunRunning, true, 0)
	awake := session(admin.ID, domain.RunRunning, false, 4096)
	kept := session(admin.ID, domain.RunCompleted, false, 64<<10)
	session(admin.ID, domain.RunCompleted, false, 0)
	s.disk.sandboxes = measuredSandboxes{
		large: measured(protocol.SandboxAwake, 20<<30),
		small: measured(protocol.SandboxAsleep, 1<<30),
		spare: measured(protocol.SandboxAwake, 9<<30),
		awake: {State: protocol.SandboxAwake},
	}
	readDisk := func(member domain.MemberID) protocol.ServerDiskResult {
		t.Helper()
		raw, err := s.ssh.Local(member).Call(t.Context(), protocol.MethodServerDisk, nil)
		if err != nil {
			t.Fatal(err)
		}
		var result protocol.ServerDiskResult
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := readDisk(admin.ID)
	var keptBytes int64
	for _, e := range result.Entries {
		if e.Kind == "checkout" && e.OwnerID == string(kept) {
			keptBytes = int64(e.Bytes)
		}
	}
	want := []protocol.ServerDiskSession{
		{RunID: string(large), Bytes: 20 << 30, LimitBytes: 32 << 30},
		{RunID: string(small), Bytes: 1 << 30, LimitBytes: 32 << 30},
		{RunID: string(kept), Bytes: keptBytes, Kept: true},
	}
	if keptBytes < 64<<10 || !slices.Equal(result.Sessions, want) {
		t.Fatalf("sessions = %+v, want %+v", result.Sessions, want)
	}
	if got := readDisk(other.ID).Sessions; !slices.Equal(got, want[1:2]) {
		t.Fatalf("a member's sessions = %+v, want only their own %+v", got, want[1:2])
	}
}
