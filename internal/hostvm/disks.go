package hostvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sharedhost"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// Disks holds, on this machine, the disks of the session VMs that are made
// with a checkout and a state disk. A machine has none until BindDisks gives
// it one, and then makes such a VM only under a create statement (Stated).
type Disks interface {
	// Bound is the disks held ready for exactly the create b names. Any
	// error refuses the create: nothing is made or looked for elsewhere.
	Bound(ctx context.Context, b Binding) (Bound, error)
}

// Binding names one create of a session VM with disks. Team is the team of
// the link the create came on and Create the ID of the statement its
// controller signed for it; neither is read from the request.
type Binding struct {
	Team       teamkey.Key
	Run        string
	Generation int64
	Create     string
	Checkout   *hostpb.CheckoutStage
}

// Bound is where a Binding's disks are on this machine, each under the
// team's own folder.
type Bound struct {
	// Checkout is the checkout as the VM engine's record of checkout
	// disks (vm.Config.CheckoutDisks) knows it.
	Checkout string
	// State is the directory the session's state disk is kept in, outside
	// the VM's folder.
	State string
	// StateTarget is where the state appears in the VM.
	StateTarget string
	// settings is the file this machine keeps for
	// runtime.SessionSettingsTarget. It is the machine's to set, not a
	// Disks'.
	settings string
}

// stateSubpath is the one directory a bound state disk holds.
const stateSubpath = "0"

type statedKey struct{}

// Stated is ctx for a create Call made under the create statement of ID
// create, which its caller has checked.
func Stated(ctx context.Context, create string) context.Context {
	return context.WithValue(ctx, statedKey{}, create)
}

// BindDisks has the machine take a VM with one checkout and a state disk,
// which d holds. Without it every such VM is refused. It is called before
// the machine takes a call: a team whose calls began earlier binds none.
func (t *Teams) BindDisks(d Disks) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.disks = d
}

// Takes is Takes for this machine: where disks are bound it also takes a
// VM with one checkout and a state disk, of which it checks the shape and
// leaves the binding to the create.
func (t *Teams) Takes(run string, generation int64, h *hostpb.HostSpec) error {
	t.mu.Lock()
	bound := t.disks != nil
	t.mu.Unlock()
	if !bound || !onDisks(h) {
		return Takes(run, generation, h)
	}
	if err := diskShape(h); err != nil {
		return err
	}
	return Takes(run, generation, withoutDisks(h))
}

// bind is how team's Service finds the disks of a create, and nil where the
// machine binds none.
func (t *Teams) bind(team teamkey.Key) func(ctx context.Context, run string, generation int64, stage *hostpb.CheckoutStage) (Bound, error) {
	if t.disks == nil {
		return nil
	}
	disks, own, settings := t.disks, filepath.Join(t.dataDir, "teams", team.String()), filepath.Join(t.dataDir, "session-settings")
	return func(ctx context.Context, run string, generation int64, stage *hostpb.CheckoutStage) (Bound, error) {
		create, _ := ctx.Value(statedKey{}).(string)
		if create == "" {
			return Bound{}, errors.New("this machine makes a VM with a checkout and a state disk only under a create statement")
		}
		b, err := disks.Bound(ctx, Binding{Team: team, Run: run, Generation: generation, Create: create, Checkout: stage})
		if err == nil {
			err = b.within(own, stage.GetTarget())
		}
		if err == nil {
			b.settings, err = sessionSettings(settings)
		}
		if err != nil {
			// The reason may name this machine's paths: it is not answered.
			slog.Warn("hostvm: a create's disks are not bound", "team", team, "session", run, "generation", generation, "error", err)
			return Bound{}, fmt.Errorf("this machine holds no disks bound to the create of session %s generation %d", run, generation)
		}
		return b, nil
	}
}

// within refuses disks that are not two separate places inside own, or a
// state target that is not a path of the VM apart from the checkout's.
func (b Bound) within(own, checkout string) error {
	for _, p := range []string{b.Checkout, b.State} {
		if rel, err := filepath.Rel(own, p); err != nil || !filepath.IsAbs(p) || filepath.Clean(p) != p || rel == "." || !filepath.IsLocal(rel) {
			return fmt.Errorf("%q is not inside the team's folder %s", p, own)
		}
	}
	if under(b.Checkout, b.State) || under(b.State, b.Checkout) {
		return fmt.Errorf("the checkout %s and the state disk's directory %s are not apart", b.Checkout, b.State)
	}
	if !guestPath(b.StateTarget) || under(b.StateTarget, checkout) || under(checkout, b.StateTarget) {
		return fmt.Errorf("the state target %q is not a path of the VM apart from the checkout at %s", b.StateTarget, checkout)
	}
	return nil
}

// under reports whether p is dir or inside it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func guestPath(p string) bool { return path.IsAbs(p) && path.Clean(p) == p && p != "/" }

// onDisks reports whether h asks for a checkout or a state disk.
func onDisks(h *hostpb.HostSpec) bool {
	return len(h.GetCheckouts()) > 0 || h.GetStateDisk()
}

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// diskShape refuses any VM on disks but one with a state disk and a single
// checkout, staged by the digest of its pack and owned by the VM's user.
func diskShape(h *hostpb.HostSpec) error {
	if len(h.GetCheckouts()) != 1 || !h.GetStateDisk() {
		return errors.New("this host takes a checkout and a state disk only together, one of each")
	}
	c := h.GetCheckouts()[0]
	switch {
	case sharedhost.ByDigest(c.GetPackDigest(), nil) != nil:
		return errors.New("the checkout's pack is not named by its sha256 digest")
	case !commitID.MatchString(c.GetCommit()):
		return errors.New("the checkout's base is not a commit ID")
	case c.GetBranch() == "":
		return errors.New("the checkout names no branch")
	case !guestPath(c.GetTarget()):
		return errors.New("the checkout's target is not a path of the VM")
	case h.GetUser() != fmt.Sprintf("%d:%d", c.GetUid(), c.GetGid()):
		return errors.New("the checkout is not owned by the VM's user")
	}
	return nil
}

// withoutDisks is h with no checkout and no state disk, as the checks of
// every other VM read it.
func withoutDisks(h *hostpb.HostSpec) *hostpb.HostSpec {
	h = proto.CloneOf(h)
	h.Checkouts, h.StateDisk = nil, false
	return h
}

// asked is the VM req's create asks for. One on disks is taken only where
// disks are bound, with the disks bound to exactly this create.
func (s *Service) asked(ctx context.Context, req *hostpb.CallRequest) (runtime.Spec, error) {
	run, generation, h := req.GetRunId(), req.GetGeneration(), req.GetSpec()
	if s.disks == nil || !onDisks(h) {
		return asked(run, generation, h)
	}
	if err := diskShape(h); err != nil {
		return runtime.Spec{}, err
	}
	spec, err := asked(run, generation, withoutDisks(h))
	if err != nil {
		return runtime.Spec{}, err
	}
	stage := h.GetCheckouts()[0]
	b, err := s.disks(ctx, run, generation, stage)
	if err != nil {
		return runtime.Spec{}, err
	}
	spec.WorktreeHostPath, spec.WorktreeMountPath = b.Checkout, stage.GetTarget()
	spec.Mounts = append([]runtime.Mount{{HostPath: b.State, Subpath: stateSubpath, ContainerPath: b.StateTarget, Kind: runtime.MountState}}, sessionMounts(b)...)
	return spec, spec.Validate()
}

// sessionMounts is what this machine gives every session VM on disks
// itself, as a server gives it to each of its own sessions: scratch space
// on the VM's own data disk and the managed settings file. A controller
// sends neither, and makes such a VM only for a session that has both.
func sessionMounts(b Bound) []runtime.Mount {
	return []runtime.Mount{
		// The engine keeps scratch space on the VM's data disk and reads
		// no path of this machine for it.
		{HostPath: b.State, ContainerPath: runtime.SessionScratch, Kind: runtime.MountScratch},
		{HostPath: b.settings, ContainerPath: runtime.SessionSettingsTarget, ReadOnly: true, Kind: runtime.MountRootFile},
	}
}

// sessionSettings keeps runtime.SessionSettings in a file of dir, which
// the engine reads at each boot, and returns that file.
func sessionSettings(dir string) (string, error) {
	file, want := filepath.Join(dir, "managed-settings.json"), runtime.SessionSettings()
	if got, err := os.ReadFile(file); err == nil && bytes.Equal(got, want) {
		return file, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "managed-settings-*")
	if err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(want)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		return "", fmt.Errorf("keep the managed settings of session VMs: %w", err)
	}
	return file, nil
}
