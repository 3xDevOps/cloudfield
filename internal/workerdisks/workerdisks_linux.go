// Package workerdisks holds the disks of the session VMs a worker makes
// under a create statement: a checkout on a disk of its own, made with git
// from the pack its team staged, and the directory of its state disk. It is
// both the machine's hostvm.Disks and its VM engine's record of checkout
// disks, and removes a generation's disks only for the removal they were
// tied to (hostvm.Dropper). Nothing attaches it yet.
package workerdisks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/hoststage"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sharedhost"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

const (
	// folder is the provider's folder in a team's own.
	folder = "disks"
	// stateDisk is the file the VM engine keeps a state disk in
	// (internal/runtime/vm stateDiskFile).
	stateDisk = "disk.img"
	// checkoutDisk is the file the git engine keeps a checkout's disk in.
	checkoutDisk = "disk.qcow2"
)

var runPattern = regexp.MustCompile(`^run-[0-9a-z]{1,58}$`)

var (
	_ hostvm.Disks     = (*Provider)(nil)
	_ hostvm.Dropper   = (*Provider)(nil)
	_ vm.CheckoutDisks = (*Provider)(nil)
)

// Provider is the disks of the sessions of one machine.
type Provider struct {
	dataDir     string
	disks       gitengine.VMDisks
	stateName   string
	stateTarget string
	// stopped counts, for each checkout key, the callers that say its VM
	// is not running now.
	stopped map[domain.RunID]int

	mu   sync.Mutex
	gits map[teamkey.Key]*gitengine.Engine
	// writing is the scratch files a call of this provider has not ended
	// with.
	writing map[string]struct{}

	// staging is held while a session is claimed for a create, and while a
	// ref of a team's repository is written here.
	staging sync.Mutex
}

// New returns the provider of the machine whose data directory is dataDir
// and whose image store is disks. Every state disk holds the one directory
// a controller names stateName, which appears in its VM at stateTarget:
// the pair is this machine's own configuration.
func New(dataDir string, disks gitengine.VMDisks, stateName, stateTarget string) *Provider {
	return &Provider{
		dataDir: dataDir, disks: disks, stateName: stateName, stateTarget: stateTarget,
		gits: map[teamkey.Key]*gitengine.Engine{}, stopped: map[domain.RunID]int{}, writing: map[string]struct{}{},
	}
}

// guest is what a team's git engine learns of a checkout's VM: that it is
// not running, for a checkout whose caller says so (whileStopped), and
// nothing of any other.
func (p *Provider) guest(_ context.Context, key domain.RunID) (*guest.Git, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped[key] > 0 {
		return nil, guest.ErrVMNotRunning
	}
	return nil, errors.New("worker disks: the provider reaches no VM's git service")
}

// whileStopped runs do with the git engine told that the VM of checkout
// key is not running. Its caller holds the engine's lock of that VM with
// its unit down, or knows that no VM of the checkout's create exists.
func (p *Provider) whileStopped(key domain.RunID, do func() error) error {
	p.mu.Lock()
	p.stopped[key]++
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.stopped[key]--; p.stopped[key] == 0 {
			delete(p.stopped, key)
		}
	}()
	return do()
}

// Close closes every team's git engine.
func (p *Provider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var errs []error
	for team, g := range p.gits {
		errs = append(errs, g.Close())
		delete(p.gits, team)
	}
	return errors.Join(errs...)
}

// record is one binding as the provider keeps it, written once its disks
// are ready: who the create is of, and each field of its checkout.
type record struct {
	Team string `json:"team"`
	Run  string `json:"run"`
	// CheckoutKey is the checkout's key on this machine and in its VM, of
	// which Run is the ID a receipt names it by.
	CheckoutKey string `json:"checkout_key"`
	Generation  int64  `json:"generation"`
	Create      string `json:"create"`
	PackDigest  string `json:"pack_digest"`
	Commit      string `json:"commit"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
	Origin      string `json:"origin,omitempty"`
	Target      string `json:"target"`
	UID         uint32 `json:"uid"`
	GID         uint32 `json:"gid"`
	DraftDigest string `json:"draft_digest,omitempty"`
	DraftFile   string `json:"draft_file,omitempty"`
}

func recordOf(b hostvm.Binding) record {
	c := b.Checkout
	if c == nil {
		return record{Team: b.Team.String(), Run: b.Run, Generation: b.Generation, Create: b.Create}
	}
	return record{
		Team: b.Team.String(), Run: b.Run, CheckoutKey: checkoutKey(b.Team, b.Run), Generation: b.Generation, Create: b.Create,
		PackDigest: c.GetPackDigest(), Commit: c.GetCommit(), Branch: c.GetBranch(), BaseBranch: c.GetBaseBranch(), Origin: c.GetOrigin(),
		Target: c.GetTarget(), UID: c.GetUid(), GID: c.GetGid(),
	}
}

// Held is what the machine holds for one generation of a team's session.
type Held struct {
	// Create is the ID of the create statement the disks are bound to.
	Create string
	// Run is the ID a receipt names the session's checkout by.
	Run string
	// Checkout is the checkout as its VM records it. Its Key is the
	// team's own on this machine, which the binding's record maps to Run.
	Checkout guest.Checkout
	// CheckoutDisk is the checkout's disk.
	CheckoutDisk string
	// StateDir holds StateDisk, which the VM engine makes at the create.
	StateDir  string
	StateDisk string
}

func (p *Provider) root(team teamkey.Key) (string, error) {
	own, err := teamslice.Dir(p.dataDir, team)
	if err != nil {
		return "", err
	}
	return filepath.Join(own, folder), nil
}

func recordPath(root, run string) string { return filepath.Join(root, "bindings", run+".json") }

// repoPath is the repository of team's git engine, which names it by the
// engine's one workspace.
func repoPath(root, team string) string { return filepath.Join(root, "repos", team+".git") }

func checkoutPath(root, key string) string { return filepath.Join(root, "checkouts", key) }

// checkoutKey is the key of the checkout of team's session run on this
// machine and in its VM. A team key holds no "-", so two teams' sessions of
// one ID have two keys.
func checkoutKey(team teamkey.Key, run string) string { return team.String() + "-" + run }

// bound is the team and the session of a checkout key, whose binding's
// record names that key.
func (p *Provider) bound(key string) (teamkey.Key, record, string, error) {
	name, run, _ := strings.Cut(key, "-")
	team := teamkey.Key(name)
	if !team.Valid() {
		return "", record{}, "", fmt.Errorf("worker disks: %q is no team's checkout key", key)
	}
	rec, root, err := p.load(team, run)
	if err == nil && rec.CheckoutKey != key {
		err = fmt.Errorf("worker disks: the binding of session %s of team %s is of checkout %q, not %q", run, team, rec.CheckoutKey, key)
	}
	return team, rec, root, err
}

func statePath(root, run string, generation int64) string {
	return filepath.Join(root, "state", run, strconv.FormatInt(generation, 10))
}

// git is team's git engine, whose repository and checkouts are in the
// team's own folder. Its one workspace is named by the team's key, so no
// prepared disk in the image store is another team's too.
func (p *Provider) git(team teamkey.Key) (*gitengine.Engine, string, error) {
	root, err := p.root(team)
	if err != nil {
		return nil, "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if g := p.gits[team]; g != nil {
		return g, root, nil
	}
	g, err := gitengine.New(gitengine.Config{
		ReposDir: filepath.Join(root, "repos"), CheckoutsDir: filepath.Join(root, "checkouts"),
		VM: &gitengine.VM{Disks: p.disks, Guest: p.guest},
	})
	if err != nil {
		return nil, "", err
	}
	p.gits[team] = g
	return g, root, nil
}

// load is the record of team's binding of run, which fails when there is
// none.
func (p *Provider) load(team teamkey.Key, run string) (record, string, error) {
	if !runPattern.MatchString(run) {
		return record{}, "", fmt.Errorf("worker disks: %q is not a session ID", run)
	}
	return p.readBinding(team, run)
}

func (p *Provider) readBinding(team teamkey.Key, run string) (record, string, error) {
	root, err := p.root(team)
	if err != nil {
		return record{}, "", err
	}
	if !runPattern.MatchString(run) && !draftRun(run) {
		return record{}, "", errors.New("worker disks: invalid disk owner")
	}
	raw, err := os.ReadFile(recordPath(root, run))
	if err != nil {
		return record{}, "", fmt.Errorf("worker disks: session %s of team %s has no bound disks: %w", run, team, err)
	}
	var rec record
	if err = json.Unmarshal(raw, &rec); err != nil {
		return record{}, "", fmt.Errorf("worker disks: binding of session %s of team %s: %w", run, team, err)
	}
	if rec.Team != team.String() || rec.Run != run {
		return record{}, "", fmt.Errorf("worker disks: the binding kept for session %s of team %s is for %s of %s", run, team, rec.Run, rec.Team)
	}
	return rec, root, nil
}

// Prepare makes the disks of exactly the create b names ready on this
// machine, from the pack b's team staged for the checkout's commit. The
// machine's harness calls it before the create arrives. It refuses a pack
// whose bytes are not of the digest the checkout names, a session that has
// disks bound already, at any generation, and one staged for another
// create: nothing here replaces or removes a disk.
func (p *Provider) Prepare(ctx context.Context, b hostvm.Binding) error {
	c := b.Checkout
	switch {
	case !b.Team.Valid() || !runPattern.MatchString(b.Run) || b.Generation < 1 || b.Create == "" || c == nil:
		return errors.New("worker disks: a binding names a team, a session, a generation, a create and a checkout")
	case sharedhost.ByDigest(c.GetPackDigest(), nil) != nil:
		return fmt.Errorf("worker disks: %q is not the sha256 digest of a pack", c.GetPackDigest())
	case c.GetBranch() == "" || c.GetBaseBranch() == "" || !filepath.IsAbs(c.GetTarget()):
		return errors.New("worker disks: a checkout names its branch, its base branch and its target")
	}
	key := checkoutKey(b.Team, b.Run)
	if !guest.ValidCheckoutKey(key) {
		return fmt.Errorf("worker disks: %q is too long a checkout key", key)
	}
	g, root, err := p.git(b.Team)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(recordPath(root, b.Run)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("worker disks: session %s of team %s has disks bound already: %w", b.Run, b.Team, errors.Join(err, os.ErrExist))
	}
	if err = p.claim(root, b); err != nil {
		return err
	}
	stage, err := sharedhost.StageDir(p.dataDir, b.Team)
	if err != nil {
		return err
	}
	ws := domain.WorkspaceID(b.Team.String())
	repo, err := g.InitWorkspaceRepo(ctx, ws)
	if err != nil {
		return err
	}
	if err = p.unpack(ctx, repo, (&hoststage.Stager{Dir: stage}).PackPath(c.GetCommit()), b); err != nil {
		return err
	}
	checkout, branch, err := g.CreateNamedRunCheckoutAt(ctx, ws, domain.RunID(key), c.GetCommit(), c.GetBaseBranch(), c.GetBranch(), c.GetOrigin(), false)
	if err != nil {
		return err
	}
	if branch != c.GetBranch() || checkout != checkoutPath(root, key) {
		return fmt.Errorf("worker disks: the checkout of session %s was made on %q at %s", b.Run, branch, checkout)
	}
	if _, _, ok, diskErr := g.VMCheckoutDisk(ctx, checkout, c.GetTarget(), int(c.GetUid()), int(c.GetGid())); diskErr != nil || !ok {
		return fmt.Errorf("worker disks: the checkout of session %s has no disk of its own: %w", b.Run, errors.Join(diskErr, os.ErrNotExist))
	}
	return bindRecord(root, b)
}

// unpack puts the objects of the staged pack at path into repo and points
// the checkout's base branch at its commit: the branch names the commit of
// the newest checkout made from it, and a checkout made earlier keeps the
// commit it was made at. Its caller has claimed the checkout, so the base
// branch is no held session's branch. It reads a private copy of the
// pack, taken while its digest was counted and named as b's create's own,
// and gives git nothing when the digest is not the one b's checkout names.
func (p *Provider) unpack(ctx context.Context, repo, path string, b hostvm.Binding) error {
	c := b.Checkout
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("worker disks: no pack is staged for commit %s: %w", c.GetCommit(), errors.Join(err, os.ErrNotExist))
	}
	staged, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = staged.Close() }()
	private, done, err := p.scratch(filepath.Dir(repo), b)
	if err != nil {
		return err
	}
	defer func() {
		_ = private.Close()
		done()
	}()
	sum := sha256.New()
	if _, err = io.Copy(io.MultiWriter(private, sum), staged); err != nil {
		return err
	}
	if got := "sha256:" + hex.EncodeToString(sum.Sum(nil)); got != c.GetPackDigest() {
		return fmt.Errorf("worker disks: the pack staged for commit %s has digest %s, not the checkout's %s", c.GetCommit(), got, c.GetPackDigest())
	}
	if _, err = private.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = runGit(ctx, repo, private, "index-pack", "--stdin", "--strict"); err != nil {
		return err
	}
	if err = runGit(ctx, repo, nil, "cat-file", "-e", c.GetCommit()+"^{commit}"); err != nil {
		return fmt.Errorf("worker disks: the staged pack does not hold commit %s: %w", c.GetCommit(), err)
	}
	p.staging.Lock()
	defer p.staging.Unlock()
	return runGit(ctx, repo, nil, "update-ref", "refs/heads/"+c.GetBaseBranch(), c.GetCommit())
}

// runGit runs git in the bare repository repo with no configuration but
// the repository's own.
func runGit(ctx context.Context, repo string, stdin io.Reader, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir", repo}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Dir(repo), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	cmd.Dir, cmd.Stdin = repo, stdin
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("worker disks: git %s: %w: %s", args[0], err, out)
	}
	return nil
}

// Bound is the disks Prepare made ready for exactly the create b names. It
// makes nothing: a binding of another team, session, generation, create or
// checkout, or one whose checkout disk or state directory is gone, is an
// error.
func (p *Provider) Bound(_ context.Context, b hostvm.Binding) (hostvm.Bound, error) {
	if b.Checkout == nil {
		return hostvm.Bound{}, errors.New("worker disks: the create names no checkout")
	}
	rec, root, err := p.load(b.Team, b.Run)
	if err != nil {
		return hostvm.Bound{}, err
	}
	if rec != recordOf(b) {
		return hostvm.Bound{}, fmt.Errorf("worker disks: the disks of session %s of team %s are bound to another create", b.Run, b.Team)
	}
	bound := hostvm.Bound{Checkout: checkoutPath(root, rec.CheckoutKey), State: statePath(root, b.Run, b.Generation), StateTarget: p.stateTarget}
	if info, statErr := os.Lstat(filepath.Join(bound.Checkout, checkoutDisk)); statErr != nil || !info.Mode().IsRegular() {
		return hostvm.Bound{}, fmt.Errorf("worker disks: the checkout disk of session %s is not ready: %w", b.Run, errors.Join(statErr, os.ErrNotExist))
	}
	if info, statErr := os.Lstat(bound.State); statErr != nil || !info.IsDir() {
		return hostvm.Bound{}, fmt.Errorf("worker disks: the state directory of session %s is not ready: %w", b.Run, errors.Join(statErr, os.ErrNotExist))
	}
	return bound, nil
}

// Held is what the machine holds for session run of team at exactly
// generation, and an error when its disks are bound to no create of that
// generation.
func (p *Provider) Held(team teamkey.Key, run string, generation int64) (Held, error) {
	rec, root, err := p.load(team, run)
	if err != nil {
		return Held{}, err
	}
	if rec.Generation != generation {
		return Held{}, fmt.Errorf("worker disks: the disks of session %s of team %s are of generation %d, not %d", run, team, rec.Generation, generation)
	}
	g, _, err := p.git(team)
	if err != nil {
		return Held{}, err
	}
	checkout, ok, err := g.VMCheckout(domain.RunID(rec.CheckoutKey), int(rec.UID), int(rec.GID))
	if err != nil || !ok {
		return Held{}, fmt.Errorf("worker disks: session %s of team %s has no checkout on a disk: %w", run, team, errors.Join(err, os.ErrNotExist))
	}
	state := statePath(root, run, generation)
	return Held{
		Create: rec.Create, Run: rec.Run, Checkout: checkout, CheckoutDisk: filepath.Join(checkoutPath(root, rec.CheckoutKey), checkoutDisk),
		StateDir: state, StateDisk: filepath.Join(state, stateDisk),
	}, nil
}

// VMCheckoutDisk is the disk of the bound checkout at path. It never
// answers that a checkout is shared from this machine's files.
func (p *Provider) VMCheckoutDisk(ctx context.Context, path, target string, uid, gid int) (string, guest.Checkout, bool, error) {
	team, rec, root, err := p.bound(filepath.Base(path))
	if err != nil {
		return "", guest.Checkout{}, false, err
	}
	run := rec.Run
	if path != checkoutPath(root, rec.CheckoutKey) || target != rec.Target || uid != int(rec.UID) || gid != int(rec.GID) {
		return "", guest.Checkout{}, false, fmt.Errorf("worker disks: %s at %s for %d:%d is not the checkout bound for session %s", path, target, uid, gid, run)
	}
	g, _, err := p.git(team)
	if err != nil {
		return "", guest.Checkout{}, false, err
	}
	disk, checkout, ok, err := g.VMCheckoutDisk(ctx, path, target, uid, gid)
	if err == nil && !ok {
		err = fmt.Errorf("worker disks: the checkout of session %s has no disk of its own", run)
	}
	return disk, checkout, err == nil, err
}

// VMCheckout is who the bound checkout key is. It never answers that the
// checkout is gone.
func (p *Provider) VMCheckout(key domain.RunID, uid, gid int) (guest.Checkout, bool, error) {
	team, _, _, err := p.bound(string(key))
	if err != nil {
		return guest.Checkout{}, false, err
	}
	g, _, err := p.git(team)
	if err != nil {
		return guest.Checkout{}, false, err
	}
	checkout, ok, err := g.VMCheckout(key, uid, gid)
	if err == nil && !ok {
		err = fmt.Errorf("worker disks: session %s has no checkout on a disk", key)
	}
	return checkout, err == nil, err
}

var errNoCarry = errors.New("worker disks: a bound checkout starts at its base and carries no git work")

func (p *Provider) InstallVMCheckoutHead(context.Context, domain.RunID, *guest.Git) error {
	return errNoCarry
}

func (p *Provider) CheckoutReset(domain.RunID, guest.Reset) error { return errNoCarry }

func (p *Provider) RestoreVMCheckoutCarry(context.Context, domain.RunID, *guest.Git) error {
	return errNoCarry
}
