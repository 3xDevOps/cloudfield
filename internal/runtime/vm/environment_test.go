package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

type pinningImages struct{ *fakeImages }

func (p pinningImages) NewRootDisk(ctx context.Context, b vmimage.Base, path string) (vmimage.Disk, error) {
	d, err := p.fakeImages.NewRootDisk(ctx, b, path)
	if err != nil {
		return d, err
	}
	d.Backing = vmimage.RootPin(path, b.ID)
	return d, os.Link(b.Path, d.Backing)
}

func TestWorkerEnvironmentPinsBothDisks(t *testing.T) {
	h := newTeamHarness(t)
	e := h.engine
	e.cfg.Images, e.cfg.CheckoutDisks = pinningImages{h.images}, diskInCheckout{}
	host := &Host{e: e}
	const run, key = "run-b", teamA + "-run-b"
	state := t.TempDir()
	spec := sessionSpec(run)
	spec.CreationKey, spec.Image, spec.User = key, "missing:1", "1000:1000"
	spec.WorktreeHostPath, spec.WorktreeMountPath = t.TempDir(), "/workspace"
	spec.Mounts = []runtime.Mount{{HostPath: state, Subpath: "0", ContainerPath: "/var/lib/state", Kind: runtime.MountState}}
	env := WorkerEnvironment{Digest: strings.Repeat("ab", 32), Base: filepath.Join(state, "base.raw"), Program: filepath.Join(state, "program.raw"), Target: "/opt/agent"}
	for _, path := range []string{env.Base, env.Program} {
		if err := os.WriteFile(path, []byte(path), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	if err := host.Create(WithWorkerEnvironment(ctx, env), spec); err == nil {
		t.Fatal("selected environment without owned disks")
	}
	long := env
	long.Target += strings.Repeat("/component", 210)
	if err := host.Create(WithWorkerEnvironment(OnOwnDisks(ctx), long), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := e.bootLaunch(ctx, mustLoad(t, e, key)); !errors.Is(err, guest.ErrCmdlineTooLong) {
		t.Fatalf("oversized required mount was dropped, err %v", err)
	}
	if err := host.Destroy(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := host.Create(WithWorkerEnvironment(OnOwnDisks(ctx), env), spec); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(env.Base), os.Remove(env.Program)); err != nil {
		t.Fatal(err)
	}
	rec := mustLoad(t, e, key)
	program := e.path(key, "program-0.img")
	if !rec.RequireProgram || rec.Base.ID != "local:"+env.Digest || rec.Base.Path != rec.Root.Backing {
		t.Fatal("missing pinned environment")
	}
	if err := e.releasePrograms(rec); err != nil {
		t.Fatal(err)
	}
	if err := e.attachPrograms(rec); err != nil {
		t.Fatal(err)
	}
	for pin, source := range map[string]string{rec.Base.Path: env.Base, program: env.Program} {
		if got, err := os.ReadFile(pin); err != nil || string(got) != source {
			t.Fatalf("wrong disk at %q, err %v", pin, err)
		}
	}
	l, err := e.bootLaunch(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := guest.ParseCmdline(l.Args[slices.Index(l.Args, "--cmdline")+1])
	disk := launchDisks(t, l.Args)["program-0"]
	if err != nil || !cfg.RequireProgram || !slices.ContainsFunc(cfg.Mounts, func(m guest.Mount) bool {
		return m.Volume == guest.VolumeProgram && m.Target == env.Target && m.ReadOnly
	}) || disk["path"] != program || disk["readonly"] != "on" || disk["image_type"] != "raw" {
		t.Fatalf("selected program not mounted read-only, disk %v, err %v", disk, err)
	}
	// Launch the monitor without the guest checkout's Git service.
	rec.Booted = true
	if err = e.reserveWake(rec); err != nil {
		t.Fatal(err)
	}
	if err = e.launch(ctx, rec, l); err != nil {
		t.Fatal(err)
	}
	if err = host.Save(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err = host.Restore(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err = host.Save(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(program); err != nil {
		t.Fatal(err)
	}
	if err = host.Restore(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore without program disk = %v", err)
	}
}
