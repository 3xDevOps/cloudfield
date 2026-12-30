package hostvm

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strconv"

	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/draftinstall"
	"github.com/cloudfield-ai/cloudfield/internal/egress"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

type workerSandboxes struct {
	image   string
	resolve func(context.Context, Binding) (string, error)
	team    teamkey.Key
	own     string
	streams Streams
}

// BindWorkerSandboxes enables offline terminals and Assistants on this
// worker's standard image. Only a terminal may resolve a draft disk.
func (t *Teams) BindWorkerSandboxes(image string, resolve func(context.Context, Binding) (string, error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if image == "" || resolve == nil || t.disks == nil || t.draft != nil || len(t.of) != 0 || t.environments.joined {
		return errors.New("hostvm: bind worker sandboxes once with the standard image and disks before serving teams")
	}
	t.draft = &workerSandboxes{image: image, resolve: resolve}
	return nil
}

var errSandbox = errors.New("hostvm: invalid worker sandbox")

func (w *workerSandboxes) spec(kind vmkind.Kind, run string, generation int64, h *hostpb.HostSpec, streams bool) (runtime.Spec, error) {
	if w == nil || generation < 1 || h.GetImage() != w.image || h.GetSetupScript() != "" ||
		h.GetSudo() || h.GetNestedDocker() || h.GetEgress() || h.GetEgressList() != nil || len(h.GetSecretEnv()) != 0 {
		return runtime.Spec{}, errSandbox
	}
	h = proto.CloneOf(h)
	switch kind {
	case vmkind.Terminal:
		if !h.GetStateDisk() || h.GetWorkingDir() != "/draft" || h.GetUser() != draftinstall.User ||
			h.GetTty() || len(h.GetEnv()) != 0 || !draftinstall.Valid(h.GetCommand()) {
			return runtime.Spec{}, errSandbox
		}
		h.StateDisk = false
	case vmkind.Assistant:
		if !streams || generation != 1 || !assistantShape(h) {
			return runtime.Spec{}, errSandbox
		}
		if _, _, err := streamMounts("/", h); err != nil {
			return runtime.Spec{}, errSandbox
		}
		h.Home, h.Sockets = nil, nil
	default:
		return runtime.Spec{}, errSandbox
	}
	spec, err := plainSpec(run, h)
	if err != nil {
		return runtime.Spec{}, errSandbox
	}
	if _, set := spec.Env[coordtransport.RunIDEnv]; set || kind == vmkind.Assistant && spec.Env["HOME"] != harness.HomeDir(spec.User) {
		return runtime.Spec{}, errSandbox
	}
	spec.Offline = true
	if spec.Validate() != nil {
		return runtime.Spec{}, errSandbox
	}
	return spec, nil
}

func assistantShape(h *hostpb.HostSpec) bool {
	forward := []string{coordtransport.BinaryPath, egress.ForwardCommand, "--listen", egress.AssistantProxyAddr,
		"--socket", path.Join(coordtransport.AssistantMountDir, egress.AssistantSocket)}
	if h.GetUser() != "1000:1000" || h.GetWorkingDir() != scheduler.AssistantCwd || h.GetTty() || !slices.Equal(h.GetCommand(), forward) {
		return false
	}
	paths := []string{harness.HomeDir(h.GetUser()), scheduler.AssistantCwd, scheduler.AssistantInstallPath, "/etc/claude-code", "/etc/codex"}
	if len(h.GetHome()) != len(paths) {
		return false
	}
	for i, share := range h.GetHome() {
		if share.GetTarget() != paths[i] || share.GetReadOnly() != (i != 0) || share.GetPinned() || share.GetOverlay() {
			return false
		}
	}
	sockets := map[string]bool{}
	for _, name := range []string{scheduler.AssistantToolSocket, scheduler.AssistantOneOffSocket, egress.AssistantSocket} {
		sockets[path.Join(coordtransport.AssistantMountDir, name)] = true
	}
	for _, socket := range h.GetSockets() {
		if !sockets[socket.GetPath()] || socket.GetLoopback() || socket.GetPort() < 1025 {
			return false
		}
		delete(sockets, socket.GetPath())
	}
	return len(sockets) == 0
}

func (w *workerSandboxes) asked(ctx context.Context, kind vmkind.Kind, run string, generation int64, h *hostpb.HostSpec) (runtime.Spec, error) {
	create, _ := ctx.Value(statedKey{}).(string)
	if w == nil || create == "" {
		return runtime.Spec{}, errSandbox
	}
	spec, err := w.spec(kind, run, generation, h, w.streams != nil)
	if err != nil {
		return runtime.Spec{}, err
	}
	b := Binding{Team: w.team, Run: run, Generation: generation, Create: create}
	if kind == vmkind.Terminal {
		dir, resolveErr := w.resolve(ctx, b)
		if resolveErr != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == w.own || !under(dir, w.own) {
			return runtime.Spec{}, errors.New("hostvm: no draft disk for this create")
		}
		spec.Mounts = []runtime.Mount{{Kind: runtime.MountState, HostPath: dir, Subpath: stateSubpath, ContainerPath: "/draft"}}
	} else {
		root := filepath.Join(w.own, "streams", StreamDir(run), strconv.FormatInt(generation, 10))
		mounts, sockets, mountErr := streamMounts(root, h)
		if mountErr != nil || w.streams.Listen(ctx, b, sockets) != nil {
			return runtime.Spec{}, errors.New("hostvm: assistant streams unavailable")
		}
		spec.Mounts = mounts
		for _, target := range []string{coordtransport.BinaryPath, coordtransport.CLIPath} {
			spec.Mounts = append(spec.Mounts, runtime.Mount{Kind: runtime.MountServerBinary, HostPath: root, ContainerPath: target, ReadOnly: true})
		}
	}
	return spec, spec.Validate()
}
