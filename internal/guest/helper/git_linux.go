package helper

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/gitview"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/mdlayher/vsock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// gitDir holds the checkouts the git service works on, the identity
	// of each and its snapshot store, on the data disk and out of the
	// session's reach.
	gitDir = dataRoot + "/git"
	// disksDir is where each checkout's disk is mounted.
	disksDir = privateDir + "/checkouts"
	// changedInterval spaces the file change reports of one watch.
	changedInterval = time.Second
	preparedHead    = "ref: refs/heads/" + gitengine.PreparedBranch + "\n"
	// gitServiceArg starts the git service, which runs as a process of its
	// own: PID 1 reaps every child it has, which would take the exit of a
	// git the engine started from under the engine's own wait.
	gitServiceArg = "git-service"
)

// gitLimits bound the memory of every git the service runs: a file over
// 16 MiB is streamed rather than read whole, and pack-objects keeps one
// thread and 64 MiB of delta candidates.
var gitLimits = []string{"core.bigFileThreshold=16m", "pack.windowMemory=64m", "pack.threads=1"}

// superviseGit runs the git service in cgroup and starts it again whenever
// it ends, waiting longer after each start that did not last.
func superviseGit(procs *processes, cgroup *os.File) {
	delay := time.Second
	for n := 0; ; n++ {
		started := time.Now()
		p, err := procs.spawn(spawnSpec{
			ProcessSpec: guest.ProcessSpec{
				ID:   "git-" + strconv.Itoa(n),
				Argv: []string{"/proc/self/exe", "guest", gitServiceArg},
				// The heap goal keeps garbage from crowding the git
				// service's cgroup.
				Env: []string{"PATH=" + defaultPath, "GOMEMLIMIT=64MiB"},
			},
			log: os.Stderr, cgroup: cgroup,
		})
		if err != nil {
			slog.Error("guest: start the git service", "error", err)
		} else {
			<-p.done
			// A git the dead service started would race the next service
			// over the same files.
			if killErr := os.WriteFile(filepath.Join(cgroup.Name(), "cgroup.kill"), []byte("1"), 0); killErr != nil {
				slog.Error("guest: end what the git service started", "error", killErr)
			}
			slog.Warn("guest: the git service exited; starting it again", "code", p.code, "in", delay)
		}
		if time.Since(started) > time.Minute {
			delay = time.Second
		}
		time.Sleep(delay)
		delay = min(2*delay, 30*time.Second)
	}
}

// serveGit is the git service's process: it serves the checkouts the kernel
// command line mounted.
func serveGit() error {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return err
	}
	cfg, err := guest.ParseCmdline(string(cmdline))
	if err != nil {
		return err
	}
	// A live overlay's endpoint keeps its staging there.
	if err = os.Setenv("MUTAGEN_DATA_DIRECTORY", filepath.Join(gitDir, "mutagen")); err != nil {
		return err
	}
	view, err := gitengine.NewView("git", gitDir)
	if err != nil {
		return err
	}
	svc, err := newGitService(gitengine.Config{ReposDir: filepath.Join(gitDir, "repos"), CheckoutsDir: gitDir, GitConfig: gitLimits, View: view}, cfg.Checkouts)
	if err != nil {
		return err
	}
	svc.disks = disksDir
	if cfg.Helpers {
		svc.slots = slotPaths{records: slotRecordsDir, disks: disksDir, trees: slotTreesDir}
	}
	listener, err := vsock.Listen(guest.GitPort, nil)
	if err != nil {
		return fmt.Errorf("listen on vsock port %d: %w", guest.GitPort, err)
	}
	// A guest short of memory can be slow to read the host's ping reply,
	// and a connection the ping drops fails the long git work it carries.
	server := newGRPCServer(8<<20, time.Minute)
	guestpb.RegisterGitServer(server, svc)
	return server.Serve(hostOnly{listener})
}

// checkGitView starts git once in a view of dir, as the git service
// does before it serves, so that a kernel that cannot make the view fails
// the boot with the view's own error. PID 1 runs it before it reaps its
// children, whose exits would otherwise not reach this wait.
func checkGitView(dir string) error {
	git, err := lookPath("git", defaultPath, "/")
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp(filepath.Dir(dir), ".git-view-check-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(root) }()
	_, err = gitview.New(git, root, gitview.View{Binds: []gitview.Bind{{Target: dir, Source: dir}}})
	return err
}

// endSession kills every process left in the session cgroup once the main
// process exited, as a container's end kills its processes: the VM may stay
// up a while for the server's last git work, which nothing of the session
// may change meanwhile.
func endSession(cgroup *sessionCgroup) {
	if cgroup == nil {
		return
	}
	if err := os.WriteFile(filepath.Join(cgroup.dir, "cgroup.kill"), []byte("1"), 0); err != nil {
		slog.Warn("guest: end the session's processes after the main process exited", "error", err)
	}
}

// dropCaches hands the guest's clean page cache back to the host.
func dropCaches() {
	if err := os.WriteFile("/proc/sys/vm/drop_caches", []byte("3"), 0); err != nil {
		slog.Warn("guest: drop the page cache", "error", err)
	}
}

// mountCheckouts mounts each checkout's disk and binds its checkout under
// gitDir, for the git service, and at its target, for the session.
func mountCheckouts(mounts []guest.CheckoutMount) error {
	if len(mounts) == 0 {
		return nil
	}
	if err := mountVolume(guest.VolumeData, dataRoot, nil, nil); err != nil {
		return fmt.Errorf("mount the data volume: %w", err)
	}
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		return err
	}
	var errs []error
	for _, m := range mounts {
		if err := mountCheckout(m); err != nil {
			errs = append(errs, fmt.Errorf("mount checkout %s at %s: %w", m.Key, m.Target, err))
		}
	}
	return errors.Join(errs...)
}

func mountCheckout(m guest.CheckoutMount) error {
	device, _, err := diskBySerial(m.Serial)
	if err != nil {
		return err
	}
	disk := filepath.Join(disksDir, m.Key)
	fstype, options := checkoutFS(device)
	if err := mountOnce(mountSpec{device, disk, fstype, 0, options}); err != nil {
		return err
	}
	for _, target := range []string{filepath.Join(gitDir, m.Key), m.Target} {
		if err := bind(disk, guest.Mount{Volume: guest.VolumeData, Source: gitengine.PreparedDir, Target: target}); err != nil {
			return err
		}
	}
	copies := filepath.Join(disk, copiesDir)
	if _, err := os.Stat(copies); err != nil {
		return nil
	}
	return bindCopies(copies, m.Target+copiesSuffix)
}

// checkoutFS is the filesystem on the checkout disk at device and the
// options it mounts with: XFS where its superblock starts with XFS's magic,
// else ext4, whose mount then says what is wrong with the disk. Two disks
// made from one prepared disk share its UUID, which XFS mounts once only
// without nouuid.
func checkoutFS(device string) (fstype, options string) {
	f, err := os.Open(device)
	if err != nil {
		return "ext4", guestDiskOptions
	}
	defer func() { _ = f.Close() }()
	magic := make([]byte, 4)
	if _, err = f.ReadAt(magic, 0); err == nil && string(magic) == "XFSB" {
		return "xfs", guestDiskOptions + ",nouuid"
	}
	return "ext4", guestDiskOptions
}

// gitService runs the server's git engine over the VM's checkouts. Its
// engine relays each snapshot and moved HEAD to the server through the
// checkout's Watch, and counts it as delivered once the server says so.
type gitService struct {
	guestpb.UnimplementedGitServer
	engine *gitengine.Engine
	dir    string
	// targets are where the session sees each checkout; the checkout's
	// owner cannot reach dir.
	targets map[string]string
	// slots is where the helpers' records and trees are; its records are
	// empty in a guest booted without helpers.
	slots slotPaths
	// A reconnect can retry Setup before the previous call returns.
	settingUp sync.Mutex
	// cutting serializes Cut and Park.
	cutting sync.Mutex
	// disks is where each checkout's disk is mounted, which holds its
	// working copies.
	disks string
	// copying serializes the calls on working copies, which showCopies
	// shows the session.
	copying    copyLock
	showCopies func(copies, shown string) error
	// syncFS syncs the filesystem a directory is on.
	syncFS func(dir string) error

	mu         sync.Mutex
	watches    map[string]*gitWatch
	workspaces map[string]domain.WorkspaceID
	seq        atomic.Uint64
	// watched holds what each checkout's Flush waits on. The checkout's next
	// server watch to start closes it once it registers or fails to, and any
	// watch of the checkout that registers closes it.
	watched map[string]chan struct{}
}

type gitWatch struct {
	stream grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]
	// counts says the server answers held events.
	counts bool
	sendMu sync.Mutex
	mu     sync.Mutex
	acks   map[uint64]chan *guestpb.WatchAck
	done   chan struct{}
}

// newGitService runs an engine over the checkouts in cfg.CheckoutsDir,
// which mounts placed there.
func newGitService(cfg gitengine.Config, mounts []guest.CheckoutMount) (*gitService, error) {
	s := &gitService{
		dir: cfg.CheckoutsDir, targets: map[string]string{}, syncFS: syncFilesystem, showCopies: bindCopies,
		watches: map[string]*gitWatch{}, watched: map[string]chan struct{}{}, workspaces: map[string]domain.WorkspaceID{},
	}
	for _, m := range mounts {
		s.targets[m.Key] = m.Target
	}
	cfg.Relay = s
	engine, err := gitengine.New(cfg)
	if err != nil {
		return nil, err
	}
	s.engine = engine
	// A service that started again after a crash knows the checkouts Setup
	// adopted from their identities on the data disk.
	for _, m := range mounts {
		if ws, wsErr := engine.CheckoutWorkspace(domain.RunID(m.Key)); wsErr == nil {
			s.workspaces[m.Key] = ws
		}
		if err = engine.ClearStaleLocks(domain.RunID(m.Key)); err != nil {
			return nil, fmt.Errorf("checkout %s: %w", m.Key, err)
		}
	}
	return s, nil
}

// Setup gives each checkout on its first boot the run branch, records its
// identity and starts its watch, all before the session's first process.
func (s *gitService) Setup(ctx context.Context, req *guestpb.SetupRequest) (*guestpb.SetupReply, error) {
	resets, err := s.setup(ctx, req.GetCheckouts())
	if err != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "set up checkouts: %v", err)
	}
	return &guestpb.SetupReply{Resets: resets}, nil
}

func (s *gitService) setup(ctx context.Context, checkouts []*guestpb.Checkout) ([]*guestpb.CheckoutReset, error) {
	s.settingUp.Lock()
	defer s.settingUp.Unlock()
	var resets []*guestpb.CheckoutReset
	for _, c := range checkouts {
		id := guest.Checkout{
			Key: c.GetKey(), Workspace: c.GetWorkspace(), Branch: c.GetBranch(), Base: c.GetBase(),
			BaseBranch: c.GetBaseBranch(), Origin: c.GetOrigin(), UID: int(c.GetUid()), GID: int(c.GetGid()), Spare: c.GetSpare(), Head: c.GetHead(), Advance: c.GetAdvance(),
		}
		if !guest.ValidCheckoutKey(id.Key) {
			return nil, fmt.Errorf("checkout key %q is invalid", id.Key)
		}
		if err := ownCheckout(filepath.Join(s.dir, id.Key), id.UID, id.GID); err != nil {
			return nil, fmt.Errorf("checkout %s: %w", id.Key, err)
		}
		dir, ok := s.targets[id.Key]
		if !ok {
			dir = filepath.Join(s.dir, id.Key)
		}
		if settings := c.GetSettings(); len(settings) > 0 {
			reset, err := gitengine.ResetCarriedGit(dir, id.Base, gitengine.FreshSettings{Config: settings, Exclude: c.GetExclude(), Token: c.GetResetToken(), Agent: c.GetResetAgent()}, func(inCheckout bool, input []byte, args ...string) (string, error) {
				if !inCheckout {
					args = append([]string{"-C", "/"}, args...)
				}
				return gitengine.ResetGitCall(ctx, args, func(ctx context.Context) (string, error) {
					return ownerGitOutput(ctx, dir, bytes.NewReader(input), args...)
				})
			})
			if err != nil {
				return nil, fmt.Errorf("checkout %s: %s: %w", id.Key, domain.ResetFailed, err)
			}
			resets = append(resets, &guestpb.CheckoutReset{Key: id.Key, Removed: reset.Removed, Notes: reset.Notes})
		} else if c.GetResetToken() != "" {
			if err := gitengine.RemoveResetPlan(dir); err != nil {
				return nil, fmt.Errorf("checkout %s: %w", id.Key, err)
			}
		}
		if err := prepareBranch(ctx, dir, id); err != nil {
			return nil, fmt.Errorf("checkout %s: %w", id.Key, err)
		}
		if err := reorigin(ctx, dir, id.Origin); err != nil {
			return nil, fmt.Errorf("checkout %s: %w", id.Key, err)
		}
		if err := s.engine.AdoptCheckout(id); err != nil {
			return nil, err
		}
		if err := s.engine.WatchCheckout(ctx, domain.WorkspaceID(id.Workspace), domain.RunID(id.Key)); err != nil {
			return nil, fmt.Errorf("checkout %s: %w", id.Key, err)
		}
		s.mu.Lock()
		s.workspaces[id.Key] = domain.WorkspaceID(id.Workspace)
		s.mu.Unlock()
	}
	return resets, nil
}

// reorigin points a booted checkout's origin at origin when one of the two
// is the carried endpoint and they differ, on every boot, adding it when
// the checkout has none, and removes an origin at the endpoint when origin
// is empty: a kept disk carries the origin of the sandbox before. Any
// other origin stays what the session made it. A boot at the carried
// endpoint also drops the checkout's redirects (gitengine.DropRedirects).
func reorigin(ctx context.Context, dir, origin string) error {
	if origin == gitengine.NoCheckoutOrigin {
		origin = ""
	}
	if domain.CarriedOrigin(origin) {
		if err := gitengine.DropRedirects(dir, func(args ...string) (string, error) { return ownerGitOutput(ctx, dir, nil, args...) }); err != nil {
			return fmt.Errorf("reset redirects: %w", err)
		}
	}
	current, err := ownerGitOutput(ctx, dir, nil, "remote", "get-url", "origin")
	if err != nil {
		remotes, listErr := ownerGitOutput(ctx, dir, nil, "remote")
		if listErr != nil {
			return fmt.Errorf("list remotes: %w", listErr)
		}
		if slices.Contains(strings.Fields(remotes), "origin") {
			return fmt.Errorf("read origin: %w", err)
		}
		current = ""
	}
	current = strings.TrimSpace(current)
	if current == origin || !domain.CarriedOrigin(origin) && !domain.CarriedOrigin(current) {
		return nil
	}
	if origin == "" {
		if _, err = ownerGitOutput(ctx, dir, nil, "remote", "remove", "origin"); err != nil {
			return fmt.Errorf("remove origin: %w", err)
		}
		return nil
	}
	verb := "set-url"
	if current == "" {
		verb = "add"
	}
	if _, err = ownerGitOutput(ctx, dir, nil, "remote", verb, "origin", origin); err != nil {
		msg := strings.ReplaceAll(err.Error(), origin, "<origin>")
		if current != "" {
			msg = strings.ReplaceAll(msg, current, "<origin>")
		}
		return fmt.Errorf("set origin: %s", msg)
	}
	return nil
}

// ownCheckout gives the checkout at dir to the session user when its top
// directory belongs to someone else, as after the session started again
// from an image with another user.
func ownCheckout(dir string, uid, gid int) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if st := info.Sys().(*syscall.Stat_t); int(st.Uid) == uid && int(st.Gid) == gid {
		return nil
	}
	return gitengine.ChownCheckout(dir, uid, gid)
}

// prepareBranch turns a checkout still on its prepared disk's branch into
// the run's, at id.Head when it is set, as the checkout's owner, so every
// file git writes stays the session's. A checkout that booted before keeps
// whatever the session made of it.
func prepareBranch(ctx context.Context, dir string, id guest.Checkout) error {
	head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD"))
	if err != nil || string(head) != preparedHead {
		return err
	}
	git := func(args ...string) (string, error) {
		out, gitErr := ownerGitOutput(ctx, dir, nil, args...)
		return strings.TrimSpace(out), gitErr
	}
	if id.Advance {
		// Only Setup writes this new checkout. A previous service may
		// have died holding a lock before it could move HEAD.
		root, openErr := os.OpenRoot(dir)
		if openErr != nil {
			return openErr
		}
		defer func() { _ = root.Close() }()
		for _, name := range []string{
			"index", "HEAD", "config", "packed-refs",
			"refs/heads/" + id.Branch, "refs/heads/" + id.BaseBranch, "refs/remotes/origin/" + id.BaseBranch,
		} {
			if err = root.Remove(".git/" + name + ".lock"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove stale %s lock: %w", name, err)
			}
		}
		// Attribute changes always use a new prepared disk.
		if _, err = git("read-tree", "--reset", "-u", id.Base); err != nil {
			return err
		}
		if _, err = git("update-ref", "refs/remotes/origin/"+id.BaseBranch, id.Base); err != nil {
			return err
		}
		// A clone also has a local branch when this was its default.
		ref := "refs/heads/" + id.BaseBranch
		name, refErr := git("for-each-ref", "--format=%(refname)", ref)
		if refErr != nil {
			return refErr
		}
		if name == ref {
			if _, err = git("update-ref", ref, id.Base); err != nil {
				return err
			}
		}
	}
	if err = gitengine.SetCheckoutOrigin(git, id.Origin, id.BaseBranch, id.Base); err != nil {
		return err
	}
	steps := gitengine.VMCheckoutSettings(id)
	// The index holds the stat data of the server that made the disk, so
	// git reads every file to tell that none changed. A spare does that
	// here, while nobody waits, and not in the Switch of its claim.
	if id.Spare {
		steps = append(steps, []string{"update-index", "-q", "--refresh"})
	}
	for _, args := range steps {
		if _, err = git(args...); err != nil {
			return err
		}
	}
	// The branch comes last: until it, the next boot sets the checkout up
	// again.
	if id.Advance {
		// A branch rename can leave HEAD dangling across a stop. Publish
		// the destination first so a retry still has a valid HEAD.
		ref := "refs/heads/" + id.Branch
		if _, err = git("update-ref", ref, id.Base); err != nil {
			return err
		}
		if _, err = git("symbolic-ref", "HEAD", ref); err != nil {
			return err
		}
		_, err = git("branch", "-D", gitengine.PreparedBranch)
		return err
	}
	if id.Head == "" {
		_, err = git("branch", "-m", gitengine.PreparedBranch, id.Branch)
		return err
	}
	changed, err := git("diff", "--name-only", "--no-renames", "-z", "HEAD", id.Head)
	if err != nil {
		return err
	}
	checkout := []string{"checkout", "--quiet", "-B", id.Branch, id.Head}
	if id.Branch == "HEAD" {
		checkout = []string{"checkout", "--quiet", "--detach", id.Head}
	}
	if _, err = git(checkout...); err != nil {
		return err
	}
	if _, err = reconvert(git, changed, id.Head); err != nil {
		return err
	}
	_, err = git("branch", "-D", gitengine.PreparedBranch)
	return err
}

func (s *gitService) workspace(key string) (domain.WorkspaceID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, ok := s.workspaces[key]
	if !ok {
		return "", status.Errorf(codes.NotFound, "no checkout %q", key)
	}
	return ws, nil
}

func (s *gitService) Watch(stream grpc.BidiStreamingServer[guestpb.WatchAck, guestpb.WatchEvent]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	key := first.GetKey()
	ws, err := s.workspace(key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	flushes := s.watched[key]
	delete(s.watched, key)
	s.mu.Unlock()
	if err := s.engine.WatchCheckout(stream.Context(), ws, domain.RunID(key)); err != nil {
		if flushes != nil {
			close(flushes)
		}
		return gitStatus(err)
	}
	w := &gitWatch{stream: stream, counts: first.GetCounts(), acks: map[uint64]chan *guestpb.WatchAck{}, done: make(chan struct{})}
	s.mu.Lock()
	if old := s.watches[key]; old != nil {
		old.close()
	}
	s.watches[key] = w
	if flushes != nil {
		close(flushes)
	}
	if later := s.watched[key]; later != nil {
		close(later)
		delete(s.watched, key)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.watches[key] == w {
			delete(s.watches, key)
		}
		s.mu.Unlock()
		w.close()
	}()
	go s.reportChanges(stream.Context(), key, w)
	received := make(chan error, 1)
	go func() {
		for {
			ack, err := stream.Recv()
			if err != nil {
				received <- err
				return
			}
			w.mu.Lock()
			reply := w.acks[ack.GetSeq()]
			delete(w.acks, ack.GetSeq())
			w.mu.Unlock()
			if reply != nil {
				reply <- ack
			}
		}
	}()
	select {
	case err := <-received:
		return err
	case <-w.done:
		return status.Error(codes.Aborted, "another watch of this checkout replaced this one")
	}
}

func (w *gitWatch) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.done:
	default:
		close(w.done)
	}
}

func (w *gitWatch) send(ev *guestpb.WatchEvent) error {
	w.sendMu.Lock()
	defer w.sendMu.Unlock()
	return w.stream.Send(ev)
}

// reportChanges tells the server, at most once per changedInterval, that a
// file of the checkout changed.
func (s *gitService) reportChanges(ctx context.Context, key string, w *gitWatch) {
	tick := time.NewTicker(changedInterval)
	defer tick.Stop()
	var reported time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.done:
			return
		case <-tick.C:
		}
		changed, ok := s.engine.LastFileChange(domain.RunID(key))
		if !ok || !changed.After(reported) {
			continue
		}
		if err := w.send(&guestpb.WatchEvent{Kind: &guestpb.WatchEvent_Changed{Changed: true}}); err != nil {
			return
		}
		reported = changed
	}
}

// deliver sends ev on key's watch and waits for the server's answer. It
// fails at once while no server watches: the engine holds the checkout's
// snapshot lock meanwhile, and records a gap that it retries.
func (s *gitService) deliver(ctx context.Context, key domain.RunID, ev *guestpb.WatchEvent) error {
	s.mu.Lock()
	w := s.watches[string(key)]
	s.mu.Unlock()
	if w == nil {
		return fmt.Errorf("no server watches checkout %s", key)
	}
	err := s.deliverTo(ctx, w, ev)
	if errors.Is(err, errWatchGone) {
		return fmt.Errorf("checkout %s: %w", key, err)
	}
	return err
}

var errWatchGone = errors.New("the server's watch ended")

func (s *gitService) deliverTo(ctx context.Context, w *gitWatch, ev *guestpb.WatchEvent) error {
	_, err := s.ask(ctx, w, ev)
	return err
}

// ask sends ev on w and returns the server's acknowledgement of it, failing
// when the server refused it: with the reason the server named, if any.
func (s *gitService) ask(ctx context.Context, w *gitWatch, ev *guestpb.WatchEvent) (*guestpb.WatchAck, error) {
	ev.Seq = s.seq.Add(1)
	reply := make(chan *guestpb.WatchAck, 1)
	w.mu.Lock()
	w.acks[ev.Seq] = reply
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.acks, ev.Seq)
		w.mu.Unlock()
	}()
	if err := w.send(ev); err != nil {
		return nil, errWatchGone
	}
	select {
	case ack := <-reply:
		refused := ack.GetError()
		switch {
		case refused == "":
			return ack, nil
		case ack.GetReason() != "":
			return nil, &guest.GitError{Reason: guest.GitReason(ack.GetReason()), Message: "the server refused: " + refused}
		default:
			return nil, fmt.Errorf("the server refused: %s", refused)
		}
	case <-w.done:
		return nil, errWatchGone
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *gitService) Snapshot(ctx context.Context, key domain.RunID, payload events.RunDiffPayload) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if len(data) > guest.MaxDiffEventBytes {
		return fmt.Errorf("diff snapshot of %d bytes exceeds %d", len(data), guest.MaxDiffEventBytes)
	}
	return s.deliver(ctx, key, &guestpb.WatchEvent{Kind: &guestpb.WatchEvent_Diff{Diff: data}})
}

func (s *gitService) BranchMoved(ctx context.Context, key domain.RunID, head string) error {
	return s.deliver(ctx, key, &guestpb.WatchEvent{Kind: &guestpb.WatchEvent_Head{Head: head}})
}

type heldKey struct{}

// withHeld makes held answer the counts of the engine work ctx carries, as
// a Counted call does.
func withHeld(ctx context.Context, held guest.Held) context.Context {
	return context.WithValue(ctx, heldKey{}, held)
}

// fromOldServer marks the engine work of a unary call that counts: only a
// server older than Counted makes one, and it answers no held query.
func fromOldServer(ctx context.Context) context.Context {
	if _, ok := ctx.Value(heldKey{}).(guest.Held); ok {
		return ctx
	}
	return withHeld(ctx, func(context.Context, []string) ([]string, error) { return nil, gitengine.ErrServerOutdated })
}

// Missing asks the server which of ids the workspace repository lacks:
// through the Counted call ctx belongs to, or else through key's watch.
func (s *gitService) Missing(ctx context.Context, key domain.RunID, ids []string, start bool) ([]string, error) {
	if held, ok := ctx.Value(heldKey{}).(guest.Held); ok {
		return held(ctx, ids)
	}
	s.mu.Lock()
	w := s.watches[string(key)]
	s.mu.Unlock()
	switch {
	case w == nil:
		return nil, fmt.Errorf("no server watches checkout %s to say which content it holds", key)
	case !w.counts:
		return nil, gitengine.ErrServerOutdated
	}
	ack, err := s.ask(ctx, w, &guestpb.WatchEvent{Kind: &guestpb.WatchEvent_Held{Held: &guestpb.HeldQuery{Ids: ids, Start: start}}})
	if errors.Is(err, errWatchGone) {
		return nil, fmt.Errorf("checkout %s: %w", key, err)
	}
	if err != nil {
		return nil, err
	}
	return ack.GetMissing(), nil
}

// Flush takes the checkout's last snapshot once a server watches it, as only
// a watch carries the snapshot to the server, once the first watch to start
// after the call failed, or once ctx ends.
func (s *gitService) Flush(ctx context.Context, req *guestpb.FlushRequest) (*guestpb.FlushReply, error) {
	key := req.GetKey()
	if _, err := s.workspace(key); err != nil {
		return nil, err
	}
	s.mu.Lock()
	_, watching := s.watches[key]
	attempted, waiting := s.watched[key]
	if !watching && !waiting {
		attempted = make(chan struct{})
		s.watched[key] = attempted
	}
	s.mu.Unlock()
	if !watching {
		select {
		case <-attempted:
		case <-ctx.Done():
		}
	}
	s.engine.FinishWatch(ctx, domain.RunID(key))
	return &guestpb.FlushReply{}, nil
}

// SnapshotNow returns once the watch delivered its snapshot: its relay,
// Snapshot, waits for the server's acknowledgement, which the server sends
// after it published the run.diff.
func (s *gitService) SnapshotNow(ctx context.Context, req *guestpb.SnapshotNowRequest) (*guestpb.SnapshotNowReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	s.engine.SnapshotNow(ctx, domain.RunID(req.GetKey()))
	return &guestpb.SnapshotNowReply{}, nil
}

func (s *gitService) Objects(req *guestpb.ObjectsRequest, stream grpc.ServerStreamingServer[guestpb.Chunk]) error {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return err
	}
	out := bufio.NewWriterSize(chunkWriter{stream}, guest.ObjectsChunk)
	if err := s.engine.PackObjects(stream.Context(), domain.RunID(req.GetKey()), req.GetWants(), req.GetHaves(), out); err != nil {
		return gitStatus(err)
	}
	return out.Flush()
}

type chunkWriter struct {
	stream grpc.ServerStreamingServer[guestpb.Chunk]
}

func (w chunkWriter) Write(p []byte) (int, error) {
	if err := w.stream.Send(&guestpb.Chunk{Data: p}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *gitService) Patch(ctx context.Context, req *guestpb.PatchRequest) (*guestpb.PatchReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	p, err := s.engine.RunPatch(fromOldServer(ctx), domain.RunID(req.GetKey()), gitengine.PatchRequest{From: req.GetFrom(), MaxBytes: int(req.GetMaxBytes())})
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.PatchReply{Base: p.Base, Text: p.Text, Truncated: p.Truncated, ForkTree: p.ForkTree}, nil
}

func (s *gitService) Head(ctx context.Context, req *guestpb.HeadRequest) (*guestpb.HeadReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	head, err := s.engine.CheckoutHead(ctx, domain.RunID(req.GetKey()))
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.HeadReply{Commit: head}, nil
}

func (s *gitService) RefreshObjects(ctx context.Context, req *guestpb.RefreshObjectsRequest) (*guestpb.RefreshObjectsReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	if err := s.engine.RefreshCheckoutObjects(ctx, domain.RunID(req.GetKey())); err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.RefreshObjectsReply{}, nil
}

func (s *gitService) Observe(ctx context.Context, req *guestpb.ObserveRequest) (*guestpb.ObserveReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	seen, err := s.engine.ObserveCheckout(ctx, domain.RunID(req.GetKey()))
	if err != nil {
		return nil, gitStatus(err)
	}
	return &guestpb.ObserveReply{Head: seen.Head, Clean: seen.Clean}, nil
}

func (s *gitService) Uncarried(ctx context.Context, req *guestpb.UncarriedRequest) (*guestpb.UncarriedReply, error) {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return nil, err
	}
	found, err := s.engine.ListUncarried(ctx, domain.RunID(req.GetKey()))
	if err != nil {
		return nil, gitStatus(err)
	}
	copies, err := s.uncarriedCopies(ctx, req.GetKey())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list the working copies: %v", err)
	}
	found = append(found, copies...)
	reply := &guestpb.UncarriedReply{}
	for _, w := range found {
		reply.Work = append(reply.Work, &guestpb.UncarriedWork{Kind: w.Kind, Name: w.Name, Commit: w.Commit})
	}
	return reply, nil
}

// carryPartBytes is about how many bytes of names and ids one part of a
// Carry listing holds.
const carryPartBytes = 1 << 20

func (s *gitService) Carry(req *guestpb.CarryRequest, stream grpc.ServerStreamingServer[guestpb.CarryReply]) error {
	if _, err := s.workspace(req.GetKey()); err != nil {
		return err
	}
	listing, err := s.engine.ListCarry(stream.Context(), domain.RunID(req.GetKey()))
	if err != nil {
		return gitStatus(err)
	}
	part, size := &guestpb.CarryReply{HeadRef: listing.HeadRef, Head: listing.Head}, 0
	sent := func(added int) error {
		if size += added; size < carryPartBytes {
			return nil
		}
		full := part
		part, size = &guestpb.CarryReply{}, 0
		return stream.Send(full)
	}
	// part changes as parts are sent, so each entry finds its list anew.
	refs := func(list func(*guestpb.CarryReply) *[]*guestpb.CarriedRef, in []guest.CarriedRef) error {
		for _, r := range in {
			to := list(part)
			*to = append(*to, &guestpb.CarriedRef{Name: r.Name, Id: r.ID})
			if sendErr := sent(len(r.Name) + len(r.ID)); sendErr != nil {
				return sendErr
			}
		}
		return nil
	}
	if err = refs(func(p *guestpb.CarryReply) *[]*guestpb.CarriedRef { return &p.Refs }, listing.Refs); err != nil {
		return err
	}
	if err = refs(func(p *guestpb.CarryReply) *[]*guestpb.CarriedRef { return &p.Worktrees }, listing.Worktrees); err != nil {
		return err
	}
	if err = refs(func(p *guestpb.CarryReply) *[]*guestpb.CarriedRef { return &p.Operations }, listing.Operations); err != nil {
		return err
	}
	if err = refs(func(p *guestpb.CarryReply) *[]*guestpb.CarriedRef { return &p.Staged }, listing.Staged); err != nil {
		return err
	}
	for _, id := range listing.Stashes {
		part.Stashes = append(part.Stashes, id)
		if err = sent(len(id)); err != nil {
			return err
		}
	}
	return stream.Send(part)
}

// gitStatus keeps the reason of an engine error the server has a name for,
// and sends the error as a person reads it (gitengine.ReasonText).
func gitStatus(err error) error {
	if reason := gitengine.GitReason(err); reason != "" {
		return guest.GitStatus(&guest.GitError{Reason: reason, Message: gitengine.ReasonText(err)})
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	if failure := (*guest.GitError)(nil); errors.As(err, &failure) {
		return guest.GitStatus(err)
	}
	return status.Error(codes.Internal, gitengine.ReasonText(err))
}
