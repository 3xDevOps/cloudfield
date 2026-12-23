package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	cerrdefs "github.com/containerd/errdefs"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// fakeRuntime is an in-memory runtime.Runtime faithful to the Docker
// implementation's observable behavior: sequential attachments, Wait
// blocking until exit, Stop escalating to a signal exit code, Attach
// failing on stopped containers, idempotent Destroy.
type fakeRuntime struct {
	mu          sync.Mutex
	seq         int
	containers  map[runtime.ID]*fakeContainer
	containerIP string
	createErr   error
	createHook  func()
	// pauseErr, when set, is what every Pause fails with.
	pauseErr error
	// pauseHook, when set, runs as each Pause starts.
	pauseHook func()
	// pauseBlock, when set, answers each Pause in the runtime's place.
	pauseBlock func(context.Context, runtime.ID) error
	// resumeHook, when set, runs as each Resume starts.
	resumeHook func()
	// resumeBlock, when set, answers each Resume before the runtime does.
	resumeBlock func(context.Context, runtime.ID) error
	idByName    bool // one id per container name, as the VM runtime gives a session
	stopErr     error
	destroyErr  error
	findErr     error
	findFails   func(key string) bool
	waitCalls   int
	startErr    error
	waitErr     error
	// waitHook runs at the start of every Wait.
	waitHook func()
	// waiting counts the Waits under way by container, waited every one
	// begun.
	waiting     map[runtime.ID]int
	waited      map[runtime.ID]int
	inspectWait time.Duration
	// inspectHook runs at the start of every Inspect.
	inspectHook func(id runtime.ID)
	startHook   func(c *fakeContainer)
	startDelay  time.Duration
	stopHook    func()
	// destroyHook runs at the start of every Destroy.
	destroyHook func(id runtime.ID)
	// removedVolumes are the base directories whose subpath volume
	// RemoveSubpathVolume removed; volumeErr fails it, as an unreachable
	// daemon does.
	removedVolumes []string
	volumeErr      error
	// removeVolumeHook runs at the start of every RemoveSubpathVolume.
	removeVolumeHook func(context.Context)
	commitErr        error
	commits          []fakeCommitCall
	// heldImages are tags the fake daemon refuses to remove, as Docker does
	// while a container still uses them. removeImageErr fails every removal,
	// as an unreachable daemon does.
	heldImages     map[string]bool
	removeImageErr error
	// attachHook can inject one-shot adoption failures without changing the
	// fake container's liveness.
	attachHook func(context.Context, runtime.ID) (runtime.Attachment, error)
	// execTTYHook overrides ExecTTY for tests that need to model an
	// immediate shell-executable failure.
	execTTYHook func(context.Context, runtime.ID, []string, string, uint, uint) (runtime.Attachment, error)
	execCalls   []fakeExecTTYCall
	// execHandler answers Exec with an exit code and stdout; the default
	// is exit 0 with no output, and nothing ever writes stderr.
	execBudget  atomic.Int64
	execHandler func(id runtime.ID, argv []string) (int, string, error)
	// execStderr is what every exec writes to stderr, so a test can see
	// what an answer built from both streams looks like.
	execStderr   string
	execRunCalls []fakeExecCall
	signals      []syscall.Signal
	attaches     int
	images       map[string]string
	// untagged are the images no tag names, by ID, each with the creation
	// key of the container it was committed from.
	untagged map[string]string
	// imageLabels are the labels Commit set, by image tag.
	imageLabels map[string]map[string]string
	// exports are the tar streams ExportImage returns for an image committed
	// from a container, by that container; any other image exports empty.
	exports   map[runtime.ID][]byte
	exportErr error
	// exportHook runs at the start of every ExportImage.
	exportHook func()
	// imageStartErr fails Start of a container created from the image.
	imageStartErr map[string]error
	// imageIDs re-point an image reference to another ID; any other is
	// id-of-<ref>.
	imageIDs map[string]string
}

type fakeCommitCall struct {
	id  runtime.ID
	tag string
}

type fakeExecTTYCall struct {
	id      runtime.ID
	argv    []string
	workDir string
	cols    uint
	rows    uint
}

type fakeExecCall struct {
	id      runtime.ID
	argv    []string
	workDir string
}

func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{containers: make(map[runtime.ID]*fakeContainer), containerIP: "127.0.0.1"}
}

func (r *fakeRuntime) setInspectDelay(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inspectWait = d
}

func (r *fakeRuntime) setWaitError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.waitErr = err
}

type fakeContainer struct {
	id   runtime.ID
	spec runtime.Spec
	// imageID is the ID spec.Image named at Create.
	imageID string

	mu    sync.Mutex
	state string // created | running | paused | stopped
	atts  []*fakeAttachment
	stdin bytes.Buffer
	exit  *runtime.ExitStatus
	// prevExit is the exit of the process a restart replaced.
	prevExit runtime.ExitStatus
	done     chan struct{}
}

func (c *fakeContainer) output(s string) {
	c.mu.Lock()
	atts := slices.Clone(c.atts)
	c.mu.Unlock()
	for _, a := range atts {
		_, _ = a.pw.Write([]byte(s))
	}
}

// exitNow rejects state "created": Docker never reports a container exited
// before Start, and a forged exit there would make Attach refuse it as not
// running instead of reporting the exit code the test set.
func (c *fakeContainer) exitNow(code int) {
	c.mu.Lock()
	created := c.state == "created"
	c.mu.Unlock()
	if created {
		panic(fmt.Sprintf("fake runtime: container %s exited before it started; wait for it to be running first", c.id))
	}
	c.endProcess(code)
}

// endProcess records the exit code and EOFs every attachment. Idempotent,
// and reachable from any state: Stop and Destroy tear down containers
// that never started.
func (c *fakeContainer) endProcess(code int) {
	c.mu.Lock()
	if c.exit != nil {
		c.mu.Unlock()
		return
	}
	c.exit = &runtime.ExitStatus{Code: code}
	c.state = "stopped"
	atts := slices.Clone(c.atts)
	close(c.done)
	c.mu.Unlock()
	for _, a := range atts {
		_ = a.pw.Close()
	}
}

func (c *fakeContainer) stdinString() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stdin.String()
}

func (c *fakeContainer) currentState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (r *fakeRuntime) Create(_ context.Context, spec runtime.Spec) (runtime.ID, error) {
	r.mu.Lock()
	hook := r.createHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err := spec.Validate(); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return "", r.createErr
	}
	r.seq++
	id := runtime.ID(fmt.Sprintf("fc-%d", r.seq))
	if r.idByName {
		id = runtime.ID("fc-" + spec.Name)
	}
	r.containers[id] = &fakeContainer{id: id, spec: spec, imageID: r.imageIDLocked(spec.Image), state: "created", done: make(chan struct{})}
	return id, nil
}

func (r *fakeRuntime) imageIDLocked(ref string) string {
	if id, ok := r.imageIDs[ref]; ok {
		return id
	}
	return "id-of-" + ref
}

func (r *fakeRuntime) ImageID(_ context.Context, ref string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.imageIDLocked(ref), nil
}

func (r *fakeRuntime) get(id runtime.ID) (*fakeContainer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.containers[id]
	if !ok {
		return nil, fmt.Errorf("fake runtime: no such container %q: %w", id, runtime.ErrNotFound)
	}
	return c, nil
}

func (r *fakeRuntime) Start(_ context.Context, id runtime.ID) error {
	r.mu.Lock()
	startErr, delay := r.startErr, r.startDelay
	r.mu.Unlock()
	if startErr != nil {
		return startErr
	}
	time.Sleep(delay)
	c, err := r.get(id)
	if err != nil {
		return err
	}
	r.mu.Lock()
	imageErr, hook := r.imageStartErr[c.spec.Image], r.startHook
	r.mu.Unlock()
	if imageErr != nil {
		return imageErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.state {
	case "created":
	case "stopped":
		c.prevExit = *c.exit
		c.exit, c.done = nil, make(chan struct{})
	default:
		return fmt.Errorf("fake runtime: start from state %q", c.state)
	}
	c.state = "running"
	if hook != nil {
		go hook(c)
	}
	return nil
}

func (r *fakeRuntime) Pause(ctx context.Context, id runtime.ID) error {
	r.mu.Lock()
	pauseErr, hook, block := r.pauseErr, r.pauseHook, r.pauseBlock
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if block != nil {
		if err := block(ctx, id); err != nil {
			return err
		}
	}
	if pauseErr != nil {
		return pauseErr
	}
	c, err := r.get(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "running" {
		return fmt.Errorf("fake runtime: pause from state %q", c.state)
	}
	c.state = "paused"
	return nil
}

func (r *fakeRuntime) Resume(ctx context.Context, id runtime.ID) error {
	r.mu.Lock()
	hook, block := r.resumeHook, r.resumeBlock
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if block != nil {
		if err := block(ctx, id); err != nil {
			return err
		}
	}
	c, err := r.get(id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != "paused" {
		return fmt.Errorf("fake runtime: resume from state %q", c.state)
	}
	c.state = "running"
	return nil
}

func (r *fakeRuntime) Stop(_ context.Context, id runtime.ID, _ time.Duration) error {
	r.mu.Lock()
	hook := r.stopHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	stopErr := r.stopErr
	r.mu.Unlock()
	if stopErr != nil {
		return stopErr
	}
	c, err := r.get(id)
	if err != nil {
		return err
	}
	c.endProcess(137)
	return nil
}

func (r *fakeRuntime) RemoveSubpathVolume(ctx context.Context, hostPath string) error {
	r.mu.Lock()
	hook := r.removeVolumeHook
	r.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.volumeErr != nil {
		return r.volumeErr
	}
	for _, c := range r.containers {
		for _, m := range c.spec.Mounts {
			if m.Subpath != "" && m.HostPath == hostPath {
				return errors.New("volume is in use")
			}
		}
	}
	r.removedVolumes = append(r.removedVolumes, hostPath)
	return nil
}

func (r *fakeRuntime) Destroy(_ context.Context, id runtime.ID) error {
	r.mu.Lock()
	hook := r.destroyHook
	r.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	r.mu.Lock()
	if r.destroyErr != nil {
		r.mu.Unlock()
		return r.destroyErr
	}
	c, ok := r.containers[id]
	delete(r.containers, id)
	r.mu.Unlock()
	if ok {
		c.endProcess(137)
	}
	return nil
}

// Signal ends a container as the run supervisor does: 0 on SIGUSR1, 1 on
// SIGUSR2.
func (r *fakeRuntime) Signal(_ context.Context, id runtime.ID, sig syscall.Signal) error {
	c, err := r.get(id)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.signals = append(r.signals, sig)
	r.mu.Unlock()
	switch sig {
	case syscall.SIGUSR1:
		c.exitNow(0)
	case syscall.SIGUSR2:
		c.exitNow(1)
	}
	return nil
}

func (r *fakeRuntime) sent() []syscall.Signal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.signals)
}

func (r *fakeRuntime) Attach(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
	r.mu.Lock()
	r.attaches++
	hook := r.attachHook
	r.mu.Unlock()
	if hook != nil {
		return hook(ctx, id)
	}
	c, err := r.get(id)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exit != nil {
		return nil, errors.New("fake runtime: container is not running")
	}
	pr, pw := io.Pipe()
	a := &fakeAttachment{c: c, pr: pr, pw: pw}
	c.atts = append(c.atts, a)
	return a, nil
}
func (r *fakeRuntime) ContainerIP(_ context.Context, id runtime.ID) (string, error) {
	if _, err := r.get(id); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.containerIP == "" {
		return "", fmt.Errorf("fake runtime: container %q has no IP", id)
	}
	return r.containerIP, nil
}

func (r *fakeRuntime) ExecTTY(ctx context.Context, id runtime.ID, argv []string, workDir string, cols, rows uint) (runtime.Attachment, error) {
	r.mu.Lock()
	r.execCalls = append(r.execCalls, fakeExecTTYCall{
		id: id, argv: slices.Clone(argv), workDir: workDir, cols: cols, rows: rows,
	})
	hook := r.execTTYHook
	r.mu.Unlock()
	if hook != nil {
		return hook(ctx, id, argv, workDir, cols, rows)
	}
	return r.attachForExec(ctx, id, argv, workDir, cols, rows)
}

func (r *fakeRuntime) attachForExec(ctx context.Context, id runtime.ID, _ []string, _ string, cols, rows uint) (runtime.Attachment, error) {
	att, err := r.Attach(ctx, id)
	if err != nil {
		return nil, err
	}
	if cols != 0 && rows != 0 {
		if err := att.Resize(ctx, cols, rows); err != nil {
			_ = att.Close()
			return nil, err
		}
	}
	return att, nil
}

func (r *fakeRuntime) Exec(ctx context.Context, id runtime.ID, argv []string, workDir string) (int, string, string, error) {
	// As a container's exec, which a cancelled context stops.
	if err := ctx.Err(); err != nil {
		return 0, "", "", err
	}
	r.mu.Lock()
	r.execRunCalls = append(r.execRunCalls, fakeExecCall{id: id, argv: slices.Clone(argv), workDir: workDir})
	handler := r.execHandler
	stderr := r.execStderr
	r.mu.Unlock()
	if d, ok := ctx.Deadline(); ok {
		r.execBudget.Store(int64(time.Until(d)))
	}
	if handler == nil {
		// A supervisor booted with no agent command says it runs a shell.
		if c, err := r.get(id); err == nil && len(argv) == 5 && argv[3] == "aether-state" && len(c.spec.Command) == 4 && c.spec.Command[3] == "aether-run-supervisor" {
			return 0, "shell\n", stderr, nil
		}
		return 0, "", stderr, nil
	}
	// Docker's Exec answers ctx.Err() when the deadline passes under a
	// running command, so a handler that never returns must not outlive
	// its context here either.
	type answer struct {
		code   int
		stdout string
		err    error
	}
	done := make(chan answer, 1)
	go func() {
		code, stdout, err := handler(id, argv)
		done <- answer{code, stdout, err}
	}()
	select {
	case <-ctx.Done():
		return 0, "", "", ctx.Err()
	case got := <-done:
		// A handler may have set what its exec wrote to stderr.
		r.mu.Lock()
		stderr = r.execStderr
		r.mu.Unlock()
		return got.code, got.stdout, stderr, got.err
	}
}

func (r *fakeRuntime) execRuns() []fakeExecCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.execRunCalls)
}

func (r *fakeRuntime) execTTYCalls() []fakeExecTTYCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.execCalls)
}

func (r *fakeRuntime) Wait(ctx context.Context, id runtime.ID) (runtime.ExitStatus, error) {
	r.mu.Lock()
	r.waitCalls++
	if r.waiting == nil {
		r.waiting, r.waited = map[runtime.ID]int{}, map[runtime.ID]int{}
	}
	r.waiting[id]++
	r.waited[id]++
	waitErr, hook := r.waitErr, r.waitHook
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.waiting[id]--
		r.mu.Unlock()
	}()
	if hook != nil {
		hook()
	}
	if waitErr != nil {
		return runtime.ExitStatus{}, waitErr
	}
	c, err := r.get(id)
	if err != nil {
		return runtime.ExitStatus{}, err
	}
	// A restart replaces done and clears exit, so the wait keeps the ones of
	// the process it waits for.
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	// Like Docker, an exited container answers at once even when ctx expired
	// meanwhile; a two-way select would pick ctx at random.
	select {
	case <-done:
	default:
		select {
		case <-ctx.Done():
			return runtime.ExitStatus{}, ctx.Err()
		case <-done:
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if done != c.done {
		return c.prevExit, nil
	}
	return *c.exit, nil
}

func (r *fakeRuntime) waits(id runtime.ID) (underWay, begun int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.waiting[id], r.waited[id]
}

func (r *fakeRuntime) Inspect(_ context.Context, id runtime.ID) (runtime.ContainerInfo, error) {
	r.mu.Lock()
	waitErr, delay, hook := r.waitErr, r.inspectWait, r.inspectHook
	r.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	if waitErr != nil {
		return runtime.ContainerInfo{}, waitErr
	}
	time.Sleep(delay)
	c, err := r.get(id)
	if err != nil {
		return runtime.ContainerInfo{}, err
	}
	env := make([]string, 0, len(c.spec.Env))
	for key, value := range c.spec.Env {
		env = append(env, key+"="+value)
	}
	info := runtime.ContainerInfo{
		Image:   c.spec.Image,
		ImageID: c.imageID,
		User:    c.spec.User,
		Env:     env,

		Fingerprint: c.spec.Fingerprint,
	}
	info.ReadOnlyBinds = map[string]string{}
	for _, m := range c.spec.Mounts {
		info.MountTargets = append(info.MountTargets, m.ContainerPath)
		if m.ReadOnly && (m.Kind == "" || m.Kind == runtime.MountServerBinary) {
			info.ReadOnlyBinds[m.ContainerPath] = m.HostPath
		}
	}
	c.mu.Lock()
	if c.exit != nil {
		info.Exited, info.ExitCode = true, c.exit.Code
	}
	info.Paused = c.state == "paused"
	c.mu.Unlock()
	return info, nil
}

func (r *fakeRuntime) FindByCreationKey(ctx context.Context, key string) (runtime.ID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.findErr != nil {
		return "", r.findErr
	}
	if r.findFails != nil && r.findFails(key) {
		return "", errors.New("runtime API unavailable")
	}
	for id, c := range r.containers {
		if c.spec.CreationKey != "" && c.spec.CreationKey == key {
			return id, nil
		}
	}
	return "", fmt.Errorf("fake runtime: creation key %q: %w", key, runtime.ErrNotFound)
}

func (r *fakeRuntime) Commit(_ context.Context, id runtime.ID, tag string, labels map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commitErr != nil {
		return r.commitErr
	}
	r.commits = append(r.commits, fakeCommitCall{id: id, tag: tag})
	if r.images == nil {
		r.images = make(map[string]string)
	}
	r.images[tag] = string(id)
	if r.imageLabels == nil {
		r.imageLabels = make(map[string]map[string]string)
	}
	// Like both runtimes, the image keeps the labels of the one the
	// container started from, labels replacing those of the same keys.
	inherited := map[string]string{}
	if c, ok := r.containers[id]; ok {
		maps.Copy(inherited, r.imageLabels[c.spec.Image])
	}
	maps.Copy(inherited, labels)
	r.imageLabels[tag] = inherited
	return nil
}

func (r *fakeRuntime) ImageLabels(_ context.Context, tag string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.images[tag]; !ok {
		return nil, fmt.Errorf("fake runtime: image %q: %w", tag, runtime.ErrNotFound)
	}
	return maps.Clone(r.imageLabels[tag]), nil
}

func (r *fakeRuntime) TagImage(_ context.Context, source, target string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.images[source]
	if !ok {
		return fmt.Errorf("fake runtime: no such image %q", source)
	}
	r.images[target] = id
	r.imageLabels[target] = maps.Clone(r.imageLabels[source])
	return nil
}

func (r *fakeRuntime) ExportImage(_ context.Context, tag string) (io.ReadCloser, error) {
	r.mu.Lock()
	hook := r.exportHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.exportErr != nil {
		return nil, r.exportErr
	}
	if _, ok := r.images[tag]; !ok {
		return nil, fmt.Errorf("fake runtime: no such image %q", tag)
	}
	return io.NopCloser(bytes.NewReader(r.exports[runtime.ID(r.images[tag])])), nil
}

func (r *fakeRuntime) commitCalls() []fakeCommitCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.commits)
}

func (r *fakeRuntime) ImageExists(_ context.Context, tag string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.images[tag]
	return ok, nil
}

func (r *fakeRuntime) ListImageTags(_ context.Context, repo string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var tags []string
	for tag := range r.images {
		if strings.HasPrefix(tag, repo+":") {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

func (r *fakeRuntime) ListUntaggedImages(_ context.Context, key string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []string
	for id, committedFrom := range r.untagged {
		if committedFrom == key {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (r *fakeRuntime) hasImage(tag string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, tagged := r.images[tag]
	_, untagged := r.untagged[tag]
	return tagged || untagged
}

// RemoveImage treats a missing tag as success, matching Docker.
func (r *fakeRuntime) RemoveImage(_ context.Context, tag string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.removeImageErr != nil {
		return r.removeImageErr
	}
	if r.heldImages[tag] {
		return fmt.Errorf("fake runtime: image %s is in use by a container: %w", tag, cerrdefs.ErrConflict)
	}
	delete(r.images, tag)
	delete(r.untagged, tag)
	return nil
}

func (r *fakeRuntime) holdImage(tag string, held bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.heldImages == nil {
		r.heldImages = make(map[string]bool)
	}
	r.heldImages[tag] = held
}

func (r *fakeRuntime) attachCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attaches
}

// byName finds the container created for a run (Spec.Name is the run ID).
func (r *fakeRuntime) byName(name string) *fakeContainer {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.containers {
		if c.spec.Name == name {
			return c
		}
	}
	return nil
}

type fakeAttachment struct {
	c  *fakeContainer
	pr *io.PipeReader
	pw *io.PipeWriter

	mu     sync.Mutex
	cols   uint
	rows   uint
	closed bool
}

type stdinWriter struct{ c *fakeContainer }

func (w stdinWriter) Write(p []byte) (int, error) {
	w.c.mu.Lock()
	defer w.c.mu.Unlock()
	return w.c.stdin.Write(p)
}

func (stdinWriter) Close() error { return nil }

func (a *fakeAttachment) Stdin() io.WriteCloser { return stdinWriter{a.c} }
func (a *fakeAttachment) Stdout() io.Reader     { return a.pr }
func (a *fakeAttachment) Stderr() io.Reader     { return bytes.NewReader(nil) }

func (a *fakeAttachment) Resize(_ context.Context, cols, rows uint) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cols, a.rows = cols, rows
	return nil
}

func (a *fakeAttachment) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	return a.pw.Close()
}

// fakeGit implements the GitEngine seam with real checkout directories
// and recorded git operations.
type fakeGit struct {
	// helperPublished are the subsession branches published from their
	// session's checkout, and helperPublishErr what that answers instead.
	helperPublished  []string
	helperPublishErr error
	// onHelperPublish runs as a subsession's branch is published.
	onHelperPublish func(run, host domain.RunID)
	// discarded are the runs whose checkout records DiscardRunCheckout
	// removed: none of them is published by.
	discarded map[domain.RunID]bool
	// onDiscard runs as DiscardRunCheckout has removed a run's record.
	onDiscard func(domain.RunID)
	// switched is the spare checkouts moved to another base, and
	// switchErr what that answers instead.
	switched  []string
	switchErr error
	// onSwitch runs as a spare checkout is moved.
	onSwitch func()
	root     string
	// reopened is what ReopenRunCheckout did for each checkout it was asked
	// for, and reopenHook, when set, runs first and its error is the answer.
	reopened   gitengine.Reopened
	reopenHook func(context.Context) error
	// reopenOrigins is the origins the last ReopenRunCheckout was given.
	reopenOrigins map[domain.WorkspaceID]string
	// reopenCarried is the carried flag the last reopen or re-origin was given.
	reopenCarried bool
	// resetAfter is the resetAfter the last reopen or re-origin was given,
	// and resetRemoved what TakeCheckoutReset returns, by checkout.
	resetAfter   string
	resetRemoved map[domain.RunID]guest.Reset
	// reorigins counts ReoriginRunCheckout calls.
	reorigins int
	// keptCheckouts is what KeptCheckoutOf reports per checkout; absent is not kept.
	keptCheckouts map[domain.RunID]gitengine.KeptRunCheckout

	mu sync.Mutex
	// historyErr fails RemoveRunHistory.
	historyErr error
	// released are the spares ReleaseSpareBranch released, after
	// releaseHook ran, and nameErr fails NameRunBranch. prefixes are the
	// prefixes CreateSpareCheckoutAt and NameRunBranch were given.
	released      []domain.RunID
	releaseHook   func(run domain.RunID)
	nameErr       error
	prefixes      []string
	commits       map[domain.RunID][]string
	published     map[domain.RunID]int
	kept          map[domain.RunID]int
	watching      map[domain.RunID]domain.WorkspaceID
	lastFile      map[domain.RunID]time.Time
	baseCommits   map[domain.RunID]string
	branches      map[domain.RunID]string
	bases         map[domain.RunID]string
	origins       map[domain.RunID]string
	copied        map[domain.RunID]bool
	createErr     error
	publishErr    error
	removeErr     error
	createHook    func(run domain.RunID)
	watchHook     func(run domain.RunID)                 // runs at the top of StartDiffWatch
	stopWatchHook func(run domain.RunID)                 // runs at the top of StopDiffWatch
	commitHook    func(run domain.RunID, message string) // runs at the top of CommitAll
	removeHook    func(run domain.RunID)                 // runs at the top of RemoveRunCheckout
	authors       map[domain.RunID][]domain.GitIdentity
	// collected are the messages CollectCopies was given, each with
	// whether CommitAll had committed the run by then; collectHook runs
	// first.
	collected   map[domain.RunID][]string
	collectHook func(ctx context.Context, run domain.RunID)
	signed      map[domain.RunID][]bool
	// commitBudget and publishBudget are the time the last CommitAll and
	// PublishRunBranch had left before their deadlines.
	commitBudget  time.Duration
	publishBudget time.Duration
	// commitFail fails CommitAll; publishHook runs at the top of
	// PublishRunBranch.
	commitFail  error
	publishHook func(run domain.RunID)
	// moved runs once RenameRunBranch has moved the repository's branch,
	// before the checkout's; renamed runs as it returns a name it moved.
	moved   func()
	renamed func()
	// vm makes every checkout a session VM's.
	vm bool
	// launchBranchErr fails CheckLaunchBranch.
	launchBranchErr error
	// prove answers ProveSaved, which proves everything while it is nil,
	// and savedErr CheckSaved.
	prove    func(run domain.RunID) error
	savedErr error
	// ignored are the ignored paths ProveSaved names, ignoredKept what
	// KeepIgnored holds, and keepIgnoredErr fails it.
	ignored        []string
	ignoredKept    []domain.SavedCheckout
	keepIgnoredErr error
	// ignoredSyncs counts the calls of SyncIgnored, which answers with
	// syncIgnoredErr.
	ignoredSyncs   int
	syncIgnoredErr error
	// ignoredMoves are the calls of SetIgnoredAside and ReturnIgnored, which
	// answers with ignoredMoved.
	ignoredMoves, ignoredMoved []string
}

func (g *fakeGit) proveSaved(prove func(run domain.RunID) error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prove = prove
}

func (g *fakeGit) ProveSaved(_ context.Context, run, _ *domain.Run) ([]domain.SavedCheckout, error) {
	g.mu.Lock()
	prove, ignored := g.prove, g.ignored
	g.mu.Unlock()
	if prove != nil {
		if err := prove(run.ID); err != nil {
			return nil, err
		}
	}
	return []domain.SavedCheckout{{Key: run.ID, Workspace: run.WorkspaceID, Commit: strings.Repeat("a", 40), Ignored: ignored}}, nil
}

func (g *fakeGit) SyncIgnored(context.Context, []domain.SavedCheckout) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ignoredSyncs++
	return g.syncIgnoredErr
}

func (g *fakeGit) CheckoutBytes(context.Context, domain.RunID) (int64, bool) { return 3 << 20, true }

func (g *fakeGit) KeepIgnored(saved []domain.SavedCheckout) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.keepIgnoredErr != nil {
		return g.keepIgnoredErr
	}
	g.ignoredKept = saved
	return nil
}

func (g *fakeGit) ForgetReturn([]domain.SavedCheckout) error {
	return g.KeepIgnored(nil)
}

func (g *fakeGit) SetIgnoredAside(context.Context, domain.RunID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ignoredMoves = append(g.ignoredMoves, "aside")
	return nil
}

func (g *fakeGit) ReturnIgnored(context.Context, domain.RunID) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ignoredMoves = append(g.ignoredMoves, "back")
	return g.ignoredMoved, nil
}

func (g *fakeGit) IgnoredKept(key domain.RunID) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.ignoredKept {
		if c.Key == key {
			return c.Ignored, nil
		}
	}
	return nil, nil
}

func (g *fakeGit) PinSaved(context.Context, []domain.SavedCheckout) error { return nil }

func (g *fakeGit) CheckSaved(context.Context, *domain.Run, []domain.SavedCheckout) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.savedErr == nil, g.savedErr
}

func newFakeGit(root string) *fakeGit {
	return &fakeGit{
		root:        root,
		commits:     make(map[domain.RunID][]string),
		published:   make(map[domain.RunID]int),
		kept:        make(map[domain.RunID]int),
		watching:    make(map[domain.RunID]domain.WorkspaceID),
		lastFile:    make(map[domain.RunID]time.Time),
		baseCommits: make(map[domain.RunID]string),
		branches:    make(map[domain.RunID]string),
		bases:       make(map[domain.RunID]string),
		origins:     make(map[domain.RunID]string),
		copied:      make(map[domain.RunID]bool),
		authors:     make(map[domain.RunID][]domain.GitIdentity),
		signed:      make(map[domain.RunID][]bool),
	}
}
func (g *fakeGit) checkoutPath(run domain.RunID) string {
	return filepath.Join(g.root, string(run))
}

func (g *fakeGit) CreateRunCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseBranch, task, origin string) (string, string, error) {
	return g.CreateRunCheckoutAt(ctx, ws, run, baseBranch, baseBranch, "", task, origin, false)
}

func (g *fakeGit) CreateSpareCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, origin string, copyObjects bool) (string, string, error) {
	g.mu.Lock()
	g.prefixes = append(g.prefixes, "spare "+prefix)
	g.mu.Unlock()
	return g.CreateRunCheckoutAt(ctx, ws, run, baseCommit, baseBranch, prefix, "", origin, copyObjects)
}

func (g *fakeGit) CreateNamedRunCheckoutAt(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, branch, origin string, copyObjects bool) (string, string, error) {
	checkout, _, err := g.CreateRunCheckoutAt(ctx, ws, run, baseCommit, baseBranch, "", "", origin, copyObjects)
	if err != nil {
		return "", "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.branches[run] = branch
	return checkout, branch, nil
}

func (g *fakeGit) CreateContinuingCheckout(ctx context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, prefix, working, origin string, copyObjects bool) (string, string, error) {
	return g.CreateRunCheckoutAt(ctx, ws, run, baseCommit, baseBranch, prefix, "", origin, copyObjects)
}

func (g *fakeGit) CheckLaunchBranch(_ context.Context, _ domain.WorkspaceID, _, name string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.TrimSpace(name), g.launchBranchErr
}

func (g *fakeGit) ReleaseSpareBranch(_ context.Context, _ domain.WorkspaceID, run domain.RunID) error {
	g.mu.Lock()
	hook := g.releaseHook
	g.mu.Unlock()
	if hook != nil {
		hook(run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.released = append(g.released, run)
	return nil
}

// NameRunBranch names the branch after the task, as no branch
// CreateRunCheckoutAt makes is.
func (g *fakeGit) SwitchSpareBase(_ context.Context, run domain.RunID, commit, baseBranch string) ([]guest.Step, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.switchErr != nil {
		return nil, g.switchErr
	}
	if g.onSwitch != nil {
		g.onSwitch()
	}
	g.switched = append(g.switched, string(run)+" to "+commit+" on "+baseBranch)
	return nil, nil
}

func (g *fakeGit) NameRunBranch(_ context.Context, run domain.RunID, prefix, task, named string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prefixes = append(g.prefixes, "claim "+prefix)
	if g.nameErr != nil {
		return "", g.nameErr
	}
	branch := "aether/run-" + string(run)
	switch {
	case named != "":
		branch = named
	case task != "":
		branch = "aether/run-" + strings.ReplaceAll(task, " ", "-") + "-" + string(run)
	}
	g.branches[run] = branch
	return branch, nil
}

// RenameRunBranch renames run's branch to prefix+name.
func (g *fakeGit) RenameRunBranch(_ context.Context, run domain.RunID, prefix, name string, _ bool, inCheckout func(old, renamed string) error) (string, error) {
	renamed := prefix + name
	g.mu.Lock()
	old := g.branches[run]
	g.branches[run] = renamed
	moved := g.moved
	g.mu.Unlock()
	if moved != nil {
		moved()
	}
	if inCheckout != nil {
		if err := inCheckout(old, renamed); err != nil {
			return renamed, err
		}
	}
	if g.renamed != nil {
		g.renamed()
	}
	return renamed, nil
}

// RunBranch is the branch CreateRunCheckoutAt, NameRunBranch or
// RenameRunBranch last gave run.
func (g *fakeGit) RunBranch(_ context.Context, run domain.RunID) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.branches[run], nil
}

func (g *fakeGit) releasedSpares() []domain.RunID {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.released)
}

func (g *fakeGit) CreateRunCheckoutAt(_ context.Context, ws domain.WorkspaceID, run domain.RunID, baseCommit, baseBranch, _, _, origin string, copyObjects bool) (string, string, error) {
	hook := g.createHook
	if hook != nil {
		hook(run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.createErr != nil {
		return "", "", g.createErr
	}
	path := g.checkoutPath(run)
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", "", err
	}
	branch := "aether/run-" + string(run)
	g.branches[run] = branch
	g.baseCommits[run] = baseCommit
	g.copied[run] = copyObjects
	g.bases[run] = baseBranch
	g.origins[run] = origin
	return path, branch, nil
}

func (g *fakeGit) ReoriginRunCheckout(_ context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, carried bool, resetAfter string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reopenOrigins, g.reopenCarried, g.resetAfter = maps.Clone(origins), carried, resetAfter
	g.reorigins++
	return nil
}

func (g *fakeGit) TakeCheckoutReset(key domain.RunID) (guest.Reset, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	reset := g.resetRemoved[key]
	delete(g.resetRemoved, key)
	return reset, nil
}

func (g *fakeGit) KeptCheckoutOf(key domain.RunID) (gitengine.KeptRunCheckout, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.keptCheckouts[key], nil
}

// ReopenRunCheckout reuses a checkout CreateRunCheckoutAt left, and makes
// any other new at the branch tip.
func (g *fakeGit) ReopenRunCheckout(ctx context.Context, run *domain.Run, origins map[domain.WorkspaceID]string, _, carried bool, resetAfter string) (gitengine.Reopened, error) {
	g.mu.Lock()
	g.reopenOrigins, g.reopenCarried, g.resetAfter = maps.Clone(origins), carried, resetAfter
	hook := g.reopenHook
	g.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return nil, err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	how := gitengine.ReopenReused
	if _, err := os.Stat(g.checkoutPath(run.ID)); err != nil {
		how = gitengine.ReopenAtTip
		if err = os.MkdirAll(g.checkoutPath(run.ID), 0o755); err != nil {
			return nil, err
		}
	}
	did := gitengine.ReopenedCheckout{Key: run.ID, How: how, Path: g.checkoutPath(run.ID), At: "tip-of-" + run.Branch}
	g.reopened = append(g.reopened, did)
	return gitengine.Reopened{did}, nil
}

func (g *fakeGit) DropReopenedCheckout(_ context.Context, reopened gitengine.Reopened) error {
	for _, c := range reopened {
		if c.How != gitengine.ReopenReused {
			if err := os.RemoveAll(g.checkoutPath(c.Key)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *fakeGit) IsVMCheckout(domain.RunID) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.vm
}

func (g *fakeGit) HostCheckout(run domain.RunID) bool { return !g.IsVMCheckout(run) }

func (g *fakeGit) baseCommitFor(run domain.RunID) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.baseCommits[run]
}

func (g *fakeGit) baseBranchFor(run domain.RunID) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bases[run]
}

func (g *fakeGit) originFor(run domain.RunID) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.origins[run]
}

func (g *fakeGit) CollectCopies(ctx context.Context, run domain.RunID, message string, _ domain.GitIdentity) error {
	g.mu.Lock()
	hook := g.collectHook
	g.mu.Unlock()
	if hook != nil {
		hook(ctx, run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.collected == nil {
		g.collected = map[domain.RunID][]string{}
	}
	g.collected[run] = append(g.collected[run], fmt.Sprintf("%s (after %d commits)", message, len(g.commits[run])))
	return nil
}

func (g *fakeGit) CommitAll(ctx context.Context, run domain.RunID, message string, author domain.GitIdentity, signingKey []byte) (string, error) {
	if g.commitHook != nil {
		g.commitHook(run, message)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if deadline, ok := ctx.Deadline(); ok {
		g.commitBudget = time.Until(deadline)
	}
	if g.commitFail != nil {
		return "", g.commitFail
	}
	g.commits[run] = append(g.commits[run], message)
	g.authors[run] = append(g.authors[run], author)
	g.signed[run] = append(g.signed[run], len(signingKey) > 0)
	return fmt.Sprintf("commit-%d", len(g.commits[run])), nil
}

func (g *fakeGit) commitSignings(run domain.RunID) []bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.signed[run])
}

func (g *fakeGit) PublishHelperBranch(_ context.Context, run, host domain.RunID, head string) (string, error) {
	g.mu.Lock()
	hook := g.onHelperPublish
	g.mu.Unlock()
	if hook != nil {
		hook(run, host)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.helperPublishErr != nil {
		return "", g.helperPublishErr
	}
	if g.discarded[run] {
		return "", fmt.Errorf("gitengine: session metadata not found for %s", run)
	}
	g.helperPublished = append(g.helperPublished, fmt.Sprintf("%s from %s at %s", run, host, head))
	return head, nil
}

func (g *fakeGit) PublishRunBranch(ctx context.Context, run domain.RunID) (string, error) {
	g.mu.Lock()
	hook := g.publishHook
	g.mu.Unlock()
	if hook != nil {
		hook(run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if deadline, ok := ctx.Deadline(); ok {
		g.publishBudget = time.Until(deadline)
	}
	if g.publishErr != nil {
		return "", g.publishErr
	}
	g.published[run]++
	return "tip", nil
}

func (g *fakeGit) PublishKept(_ context.Context, run domain.RunID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.publishErr != nil {
		return g.publishErr
	}
	g.kept[run]++
	return nil
}

func (g *fakeGit) RetryRefusedPublish(ctx context.Context, r domain.PublishRefusal, _ domain.WorkspaceID) error {
	_, err := g.PublishRunBranch(ctx, r.Key)
	return err
}

func (g *fakeGit) PublishRefusalNote(r domain.PublishRefusal) string {
	return "branch " + r.Branch + " not published: " + string(r.Outcome)
}

func (g *fakeGit) PublishRefusalCommand(r domain.PublishRefusal) string {
	return "raise the bound of " + string(r.Workspace)
}

// RemoveRunCheckout keeps the checkout, as the engine does, while commits
// or publishes fail.
func (g *fakeGit) RemoveRunCheckout(_ context.Context, run domain.RunID) error {
	g.mu.Lock()
	hook := g.removeHook
	g.mu.Unlock()
	if hook != nil {
		hook(run)
	}
	g.mu.Lock()
	removeErr := g.removeErr
	if removeErr == nil && (g.commitFail != nil || g.publishErr != nil) {
		kept := &gitengine.FinalFailure{Err: fmt.Errorf("fake git: keep the checkout of session %s, %w", run, gitengine.ErrCheckoutKept)}
		kept.Key, kept.Outcome = run, domain.PublishCheckoutKept
		removeErr = kept
	}
	g.mu.Unlock()
	if removeErr != nil {
		return removeErr
	}
	return os.RemoveAll(g.checkoutPath(run))
}

func (g *fakeGit) CheckUncarried(context.Context, domain.RunID) error { return nil }

func (g *fakeGit) DiscardRunCheckout(_ context.Context, run domain.RunID) error {
	g.mu.Lock()
	if g.discarded == nil {
		g.discarded = map[domain.RunID]bool{}
	}
	g.discarded[run] = true
	hook := g.onDiscard
	g.mu.Unlock()
	if hook != nil {
		hook(run)
	}
	return os.RemoveAll(g.checkoutPath(run))
}

func (g *fakeGit) RemoveRunHistory(_ context.Context, run domain.RunID) error {
	g.mu.Lock()
	historyErr := g.historyErr
	g.mu.Unlock()
	if historyErr != nil {
		return historyErr
	}
	return errors.Join(os.RemoveAll(g.checkoutPath(run)), os.RemoveAll(g.checkoutPath(run)+".diffsnap"))
}

func (g *fakeGit) StartDiffWatch(_ context.Context, workspace domain.WorkspaceID, run domain.RunID) error {
	if g.watchHook != nil {
		g.watchHook(run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.watching[run] = workspace
	return nil
}

func (g *fakeGit) ForgetFinalTrees(domain.RunID) error { return nil }

func (g *fakeGit) StopDiffWatch(run domain.RunID) {
	g.mu.Lock()
	hook := g.stopWatchHook
	g.mu.Unlock()
	if hook != nil {
		hook(run)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.watching, run)
}

func (g *fakeGit) LastFileChange(run domain.RunID) (time.Time, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.lastFile[run]
	return t, ok
}

func (g *fakeGit) SnapshotNow(context.Context, domain.RunID) {}

func (g *fakeGit) watchingFor(run domain.RunID) (domain.WorkspaceID, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ws, ok := g.watching[run]
	return ws, ok
}

func (g *fakeGit) touch(run domain.RunID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastFile[run] = time.Now().UTC()
}

func (g *fakeGit) commitsFor(run domain.RunID) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.commits[run])
}

func (g *fakeGit) commitAuthors(run domain.RunID) []domain.GitIdentity {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.authors[run])
}

func (g *fakeGit) publishedCount(run domain.RunID) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.published[run]
}

// fakePTY implements the PTYHost seam. Like the real ptyhost it takes
// ownership of the attachment and pumps its Stdout, recording the time of
// the last byte read.
type fakePTY struct {
	mu             sync.Mutex
	sessions       map[ptyhost.SessionKey]*fakePTYSession
	nextGeneration uint64
	injects        []fakeInject
	annotations    []fakeInject
	logDir         string
	// removedTranscripts are the session keys whose transcripts were removed.
	removedTranscripts []ptyhost.SessionKey
	// removeTranscriptErr fails every RemoveSessionTranscript.
	removeTranscriptErr error
	// leftSignIns is what LeftSignInTranscripts answers.
	leftSignIns []domain.LoginID
	// pasteOff makes every terminal refuse InjectPasted, as one whose agent
	// has not turned bracketed paste mode on.
	pasteOff bool
	// onAnnotate runs on every Annotate, before it records the annotation.
	onAnnotate func(run domain.RunID, message string)
	// onInject runs on every Inject, before it types the message.
	onInject func(run domain.RunID, message string)
}

type fakePTYSession struct {
	att        runtime.Attachment
	generation uint64
	fresh      bool

	mu    sync.Mutex
	out   bytes.Buffer
	last  time.Time
	typed time.Time
	draft time.Time
	// submitted is when a person last pressed Enter in the terminal.
	submitted time.Time
	ended     bool
	// input is held while a line is accepted, and by SealInput, which sets
	// sealed once its function succeeds.
	input  sync.Mutex
	sealed bool
	// printing makes every LastOutput report output just now, as a working
	// agent's spinner does.
	printing bool
}

type fakeInject struct {
	run     domain.RunID
	name    string
	color   string
	message string
	submit  string
}

var errFakeNoSession = errors.New("fake ptyhost: no session for run")

func newFakePTY() *fakePTY {
	return &fakePTY{sessions: make(map[ptyhost.SessionKey]*fakePTYSession)}
}

func (p *fakePTY) StartSession(_ context.Context, key ptyhost.SessionKey, att runtime.Attachment) error {
	p.mu.Lock()
	p.nextGeneration++
	sess := &fakePTYSession{att: att, generation: p.nextGeneration}
	p.sessions[key] = sess
	p.mu.Unlock()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := att.Stdout().Read(buf)
			if n > 0 {
				if observer, ok := att.(ptyhost.OutputObserver); ok {
					observer.AgentOutput(buf[:n], time.Now())
				}
				sess.mu.Lock()
				sess.out.Write(buf[:n])
				sess.last = time.Now().UTC()
				sess.mu.Unlock()
			}
			if err != nil {
				sess.mu.Lock()
				sess.ended = true
				sess.mu.Unlock()
				return
			}
		}
	}()
	return nil
}

func (p *fakePTY) StartFreshSession(ctx context.Context, key ptyhost.SessionKey, att runtime.Attachment) error {
	if err := p.StartSession(ctx, key, att); err != nil {
		return err
	}
	p.mu.Lock()
	p.sessions[key].fresh = true
	p.mu.Unlock()
	return nil
}

func (p *fakePTY) startedFresh(key ptyhost.SessionKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	sess := p.sessions[key]
	return sess != nil && sess.fresh
}

func (p *fakePTY) SessionGeneration(key ptyhost.SessionKey) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sess := p.sessions[key]; sess != nil {
		return sess.generation
	}
	return 0
}

func (p *fakePTY) StopSession(_ context.Context, key ptyhost.SessionKey) error {
	p.mu.Lock()
	sess, ok := p.sessions[key]
	p.mu.Unlock()
	if !ok {
		return errFakeNoSession
	}
	return sess.att.Close()
}

func (p *fakePTY) RemoveSessionTranscript(_ context.Context, key ptyhost.SessionKey) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.removeTranscriptErr != nil {
		return p.removeTranscriptErr
	}
	p.removedTranscripts = append(p.removedTranscripts, key)
	return nil
}

func (p *fakePTY) LeftSignInTranscripts(domain.MemberID) ([]domain.LoginID, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.leftSignIns, nil
}

func (p *fakePTY) RemoveRunTranscripts(_ context.Context, run domain.RunID) error {
	if err := os.Remove(p.ItemLogPath(run)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (p *fakePTY) ItemLogPath(run domain.RunID) string {
	return filepath.Join(p.logDir, string(run)+".items.jsonl")
}
func (p *fakePTY) ActiveSessions(prefix string) []ptyhost.SessionKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	active := make([]ptyhost.SessionKey, 0)
	for key, sess := range p.sessions {
		if !strings.HasPrefix(string(key), prefix) {
			continue
		}
		sess.mu.Lock()
		ended := sess.ended
		sess.mu.Unlock()
		if !ended {
			active = append(active, key)
		}
	}
	slices.Sort(active)
	return active
}

func (p *fakePTY) StopSessionsWithPrefix(_ context.Context, prefix string) {
	p.mu.Lock()
	sessions := make([]*fakePTYSession, 0)
	for key, sess := range p.sessions {
		if strings.HasPrefix(string(key), prefix) {
			sessions = append(sessions, sess)
		}
	}
	p.mu.Unlock()
	for _, sess := range sessions {
		_ = sess.att.Close()
	}
}

func (p *fakePTY) LastOutput(key ptyhost.SessionKey) (time.Time, bool) {
	p.mu.Lock()
	sess, ok := p.sessions[key]
	p.mu.Unlock()
	if !ok {
		return time.Time{}, false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.printing {
		return time.Now(), true
	}
	return sess.last, true
}

func (p *fakePTY) Drafting(key ptyhost.SessionKey) time.Time {
	p.mu.Lock()
	sess, ok := p.sessions[key]
	p.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.draft
}

func (p *fakePTY) Submitted(key ptyhost.SessionKey) time.Time {
	p.mu.Lock()
	sess, ok := p.sessions[key]
	p.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.submitted
}

// submit has a person type a prompt into run's terminal, and reports
// whether the terminal took it.
func (p *fakePTY) submit(run domain.RunID) bool {
	sess := p.session(run)
	sess.input.Lock()
	defer sess.input.Unlock()
	if sess.sealed {
		return false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.submitted = time.Now()
	return true
}

func (p *fakePTY) SealInput(keys []ptyhost.SessionKey, fn func() error) (bool, error) {
	var held []*fakePTYSession
	for _, key := range keys {
		p.mu.Lock()
		sess := p.sessions[key]
		p.mu.Unlock()
		if sess != nil {
			sess.input.Lock()
			defer sess.input.Unlock()
			held = append(held, sess)
		}
	}
	err := fn()
	for _, sess := range held {
		sess.sealed = err == nil
	}
	return true, err
}

func (p *fakePTY) LastInput(key ptyhost.SessionKey) (time.Time, bool) {
	p.mu.Lock()
	sess, ok := p.sessions[key]
	p.mu.Unlock()
	if !ok {
		return time.Time{}, false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.typed, true
}

func (p *fakePTY) LastLine(ctx context.Context, run domain.RunID, wait time.Duration) (string, error) {
	sess := p.session(run)
	if sess == nil {
		return "", os.ErrNotExist
	}
	deadline := time.Now().Add(wait)
	for {
		sess.mu.Lock()
		ended := sess.ended
		sess.mu.Unlock()
		if ended || time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	lines := strings.Split(sess.output(), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			return line, nil
		}
	}
	return "", nil
}

func (p *fakePTY) Annotate(_ context.Context, key ptyhost.SessionKey, actorName, actorColor, message string) error {
	run, _ := key.Run()
	p.mu.Lock()
	hook := p.onAnnotate
	p.mu.Unlock()
	if hook != nil {
		hook(run, message)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.annotations = append(p.annotations, fakeInject{run: run, name: actorName, color: actorColor, message: message})
	return nil
}

func (p *fakePTY) Inject(_ context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error {
	run, _ := key.Run()
	p.mu.Lock()
	hook := p.onInject
	p.mu.Unlock()
	if hook != nil {
		hook(run, message)
	}
	p.mu.Lock()
	sess, ok := p.sessions[key]
	if ok {
		p.injects = append(p.injects, fakeInject{run: run, name: actorName, color: actorColor, message: message, submit: submit})
	}
	p.mu.Unlock()
	if !ok {
		return errFakeNoSession
	}
	// The banner never advances the last-output clock. Echo handling is not
	// modeled here; it is covered by the ptyhost tests.
	_, err := sess.att.Stdin().Write([]byte(message + submit))
	return err
}

func (p *fakePTY) setPasteOff(off bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pasteOff = off
}

func (p *fakePTY) InjectPasted(ctx context.Context, key ptyhost.SessionKey, actorName, actorColor, message, submit string) error {
	p.mu.Lock()
	off := p.pasteOff
	p.mu.Unlock()
	if off {
		return ptyhost.ErrPasteModeOff
	}
	return p.Inject(ctx, key, actorName, actorColor, message, submit)
}

func (p *fakePTY) session(run domain.RunID) *fakePTYSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[ptyhost.RunSession(run)]
}

func (p *fakePTY) injected() []fakeInject {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.injects)
}

func (s *fakePTYSession) output() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.String()
}

func (g *fakeGit) keptCount(run domain.RunID) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kept[run]
}

func (g *fakeGit) lastCommitBudget() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.commitBudget
}

func (g *fakeGit) lastPublishBudget() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.publishBudget
}
