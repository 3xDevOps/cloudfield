package workerdisks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// fileDisks is an image store that keeps a checkout disk as a plain file
// holding its key, and flattens one by copying it. during, when set, runs
// while a flatten is in the store.
type fileDisks struct {
	mu        sync.Mutex
	flattened []string
	during    func(path string)
}

func (d *fileDisks) NewCheckoutDisk(_ context.Context, key string, _ int64, _ func(context.Context) (uint64, error), _ func(context.Context, string) error, path string) (string, error) {
	return "prepared:" + key, os.WriteFile(path, []byte("disk of "+path), 0o600)
}

func (d *fileDisks) KeepCheckoutDisk(context.Context, string, string, string, int64, func(context.Context) (uint64, error), func(context.Context, string) error) error {
	return nil
}

func (d *fileDisks) KeptCheckoutDisks(string) ([]string, error) { return nil, nil }

func (d *fileDisks) ForgetCheckoutDisks(string) error { return nil }

func (d *fileDisks) FlattenCheckoutDisk(_ context.Context, path, base, dst string) (string, int64, error) {
	d.mu.Lock()
	d.flattened = append(d.flattened, path+" over "+base)
	during := d.during
	d.mu.Unlock()
	if during != nil {
		during(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data)), os.WriteFile(dst, data, 0o600)
}

func (d *fileDisks) RestoreCheckoutDisk(context.Context, string, string, string) (string, error) {
	return "", errors.New("this store restores no disk")
}

// stagedBinding stages, for team, the pack of a new repository's one
// commit and returns the binding of run-1 at generation over it.
func stagedBinding(t *testing.T, dataDir string, team teamkey.Key, generation int64) hostvm.Binding {
	t.Helper()
	return hostvm.Binding{
		Team: team, Run: "run-1", Generation: generation, Create: "create-" + team.String(),
		Checkout: stagedCheckout(t, dataDir, team, "of "+team.String()+"\n"),
	}
}

// stagedCheckout stages, for team, the pack of a new repository's one
// commit, of a file holding text, and returns the checkout a create of that
// commit names.
func stagedCheckout(t *testing.T, dataDir string, team teamkey.Key, text string) *hostpb.CheckoutStage {
	t.Helper()
	work := t.TempDir()
	git := func(stdin []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Stdin = work, bytes.NewReader(stdin)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + work, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	git(nil, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	git(nil, "add", "-A")
	git(nil, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", "initial")
	commit := strings.TrimSpace(string(git(nil, "rev-parse", "HEAD")))
	pack := git([]byte(commit+"\n"), "pack-objects", "--revs", "--stdout", "--quiet")
	stage, err := sharedhost.StageDir(dataDir, team)
	if err != nil {
		t.Fatal(err)
	}
	path := (&hoststage.Stager{Dir: stage}).PackPath(commit)
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, pack, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pack)
	return &hostpb.CheckoutStage{
		PackDigest: "sha256:" + hex.EncodeToString(sum[:]), Commit: commit, Branch: "work", BaseBranch: "main", Target: "/workspace", Uid: 1000, Gid: 1000,
	}
}

func TestTheGuestGetsTheOriginOfItsStagedCheckout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := New(dir, &fileDisks{}, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	b := stagedBinding(t, dir, teamA, 1)
	b.Checkout.Origin = "https://example.org/team/repo.git"
	if err := p.Prepare(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	held, err := p.Held(b.Team, b.Run, b.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if held.Checkout.Origin != b.Checkout.GetOrigin() {
		t.Error("the guest received a different origin")
	}
	if _, err = p.Bound(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	b.Checkout.Origin = "https://example.org/team/other.git"
	if _, err = p.Bound(t.Context(), b); err == nil {
		t.Error("a different origin matched the same binding")
	}
}

// Two teams' sessions of one ID have two checkouts on the machine. Each is
// flattened for exactly its own create, and only that one's VM is taken
// as stopped, and only while its flatten runs.
func TestFlattenCheckoutReadsOnlyTheCheckoutBoundToItsCreate(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	disks := &fileDisks{}
	p := New(dataDir, disks, "var/lib/state", "/var/lib/state")
	t.Cleanup(func() { _ = p.Close() })
	if name, target := p.State(); name != "var/lib/state" || target != "/var/lib/state" {
		t.Fatalf("the state directory is %q at %q", name, target)
	}
	a, b := stagedBinding(t, dataDir, teamA, 2), stagedBinding(t, dataDir, teamB, 2)
	for _, binding := range []hostvm.Binding{a, b} {
		if err := p.Prepare(ctx, binding); err != nil {
			t.Fatal(err)
		}
	}
	keyA, keyB := domain.RunID(checkoutKey(teamA, "run-1")), domain.RunID(checkoutKey(teamB, "run-1"))
	rootA, err := p.root(teamA)
	if err != nil {
		t.Fatal(err)
	}
	diskA := filepath.Join(checkoutPath(rootA, string(keyA)), checkoutDisk)
	stopped := func(key domain.RunID) bool {
		_, guestErr := p.guest(ctx, key)
		return errors.Is(guestErr, guest.ErrVMNotRunning)
	}
	if stopped(keyA) || stopped(keyB) {
		t.Fatal("a VM was taken as stopped with no flatten running")
	}

	dst := filepath.Join(t.TempDir(), "disk.raw")
	for name, ask := range map[string]func() (gitengine.FlatDisk, error){
		"another generation":      func() (gitengine.FlatDisk, error) { return p.FlattenCheckout(ctx, teamA, "run-1", 3, a.Create, dst) },
		"another create":          func() (gitengine.FlatDisk, error) { return p.FlattenCheckout(ctx, teamA, "run-1", 2, b.Create, dst) },
		"no create":               func() (gitengine.FlatDisk, error) { return p.FlattenCheckout(ctx, teamA, "run-1", 2, "", dst) },
		"a session with no disks": func() (gitengine.FlatDisk, error) { return p.FlattenCheckout(ctx, teamA, "run-2", 2, a.Create, dst) },
		"no session":              func() (gitengine.FlatDisk, error) { return p.FlattenCheckout(ctx, teamA, "../run-1", 2, a.Create, dst) },
	} {
		if flat, askErr := ask(); askErr == nil || flat != (gitengine.FlatDisk{}) {
			t.Errorf("a flatten of %s = %+v, %v", name, flat, askErr)
		}
	}
	if len(disks.flattened) != 0 {
		t.Fatalf("a refused flatten reached the store: %v", disks.flattened)
	}
	if _, err = os.Lstat(dst); err == nil {
		t.Fatal("a refused flatten wrote an image")
	}

	disks.during = func(string) {
		if !stopped(keyA) || stopped(keyB) {
			t.Errorf("while team A's checkout is flattened: its VM stopped=%v, team B's stopped=%v", stopped(keyA), stopped(keyB))
		}
	}
	flat, err := p.FlattenCheckout(ctx, teamA, "run-1", 2, a.Create, dst)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(diskA)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	sum := sha256.Sum256(want)
	if err != nil || !bytes.Equal(got, want) || flat != (gitengine.FlatDisk{Path: dst, Digest: hex.EncodeToString(sum[:]), Size: int64(len(want))}) {
		t.Fatalf("flattened %+v holding %q, %v; want the %d bytes of %s", flat, got, err, len(want), diskA)
	}
	if len(disks.flattened) != 1 || !strings.HasPrefix(disks.flattened[0], diskA+" over prepared:") {
		t.Fatalf("the store flattened %v, want team A's disk over its recorded base", disks.flattened)
	}
	if stopped(keyA) || stopped(keyB) {
		t.Fatal("a VM stayed taken as stopped after its flatten")
	}
	// The checkout and its binding are as they were.
	if _, err = p.Bound(ctx, a); err != nil {
		t.Fatalf("the flatten changed the binding: %v", err)
	}

	// Two flattens at once, each of its own team's checkout.
	disks.during = nil
	var wg sync.WaitGroup
	results := make([]error, 2)
	images := []string{filepath.Join(t.TempDir(), "a.raw"), filepath.Join(t.TempDir(), "b.raw")}
	for i, binding := range []hostvm.Binding{a, b} {
		wg.Go(func() {
			_, results[i] = p.FlattenCheckout(ctx, binding.Team, binding.Run, binding.Generation, binding.Create, images[i])
		})
	}
	wg.Wait()
	for i, team := range []teamkey.Key{teamA, teamB} {
		data, readErr := os.ReadFile(images[i])
		if results[i] != nil || readErr != nil || !strings.Contains(string(data), checkoutKey(team, "run-1")) {
			t.Fatalf("team %s's image holds %q: %v, %v", team, data, results[i], readErr)
		}
	}
}
