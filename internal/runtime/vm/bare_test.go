package vm

import (
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

const bareImage = "registry.example/tools/base@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestCreateBareMakesAVMOfItsImageAlone(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	ends := time.Now().Add(10 * time.Minute)
	if err := host.CreateBare(t.Context(), "bare-tlocal-a", BareSpec{Image: bareImage, CPUMillis: 1500, MemoryBytes: 1 << 30, EndsAt: ends}); err != nil {
		t.Fatal(err)
	}
	rec := mustLoad(t, h.engine, "bare-tlocal-a")
	if rec.Kind != vmkind.Bare || rec.session() || !rec.EndsAt.Equal(ends) || rec.Net != offline {
		t.Errorf("the record is kind %q, session %v, ends %s, network %d", rec.Kind, rec.session(), rec.EndsAt, rec.Net)
	}
	if len(rec.Mounts)+len(rec.Programs)+len(rec.Checkouts)+len(rec.CheckoutDisks)+len(rec.Serves)+len(rec.OwnedDirs)+len(rec.SecretEnv) != 0 ||
		rec.SetupScript != "" || rec.User != "" || rec.Sudo || rec.NestedDocker || rec.Egress || rec.BrowserImage != "" {
		t.Errorf("a bare VM's record has more than its image: %+v", rec)
	}
	if _, err := os.Stat(h.engine.path("bare-tlocal-a", dataDisk)); rec.Data.Path != "" || !rec.NoSwap || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bare VM has the data disk %q (its file: %v) and swap: %v", rec.Data.Path, err, !rec.NoSwap)
	}
	if rec.CPULimit != 1.5 || rec.CPUs != 2 || rec.MemoryMiB != 1024 {
		t.Errorf("the record's shape is %v CPUs (%d vCPUs), %d MiB", rec.CPULimit, rec.CPUs, rec.MemoryMiB)
	}
	if err := host.Start(t.Context(), "bare-tlocal-a"); err != nil {
		t.Fatal(err)
	}
	last := h.units.last()
	if slices.Contains(last.launch.Args, "--net") || strings.Contains(strings.Join(last.launch.Args, " "), "cloudfield.net=") {
		t.Errorf("a bare VM has a network: %v", last.launch.Args)
	}
	if disks := launchDisks(t, last.launch.Args); disks["data"] != nil || disks["root"] == nil || len(disks) != 2 {
		t.Errorf("a bare VM boots with the disks %v, want its helper and its root", disks)
	}
	if args := strings.Join(last.launch.Args, " "); !strings.Contains(args, "cloudfield.memory=1073741824,0 cloudfield.bare=1") {
		t.Errorf("a bare VM's guest is told of swap, or not that it is bare: %s", args)
	}
	if left := runtimeMax(t, last.properties); left <= 598*time.Second || left > 10*time.Minute {
		t.Errorf("the unit runs %s, want the time left until the end", left)
	}
	state, err := host.State(t.Context(), "bare-tlocal-a")
	if err != nil || state.Kind != vmkind.Bare || !state.EndsAt.Equal(ends) {
		t.Errorf("State = %+v, %v", state, err)
	}
}

// runtimeMax is how long systemd lets a unit with these properties run.
func runtimeMax(t *testing.T, properties []string) time.Duration {
	t.Helper()
	for _, p := range properties {
		if value, ok := strings.CutPrefix(p, "RuntimeMaxSec="); ok {
			d, err := time.ParseDuration(value)
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			return d
		}
	}
	t.Fatalf("properties = %v, want a RuntimeMaxSec", properties)
	return 0
}

// A lifetime runs from the first boot, not from the create: a VM of one
// second that took longer than that to make still runs its second. The
// boot turns the lifetime into an end no later start moves, and never
// into one past the end the VM was made with.
func TestABareVMsLifetimeRunsFromItsFirstBoot(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	spec := BareSpec{Image: bareImage, CPUMillis: 1000, MemoryBytes: 1 << 30, EndsAt: time.Now().Add(time.Hour), Lifetime: time.Second}
	if err := host.CreateBare(t.Context(), "bare-tlocal-a", spec); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	before := time.Now()
	if err := host.Start(t.Context(), "bare-tlocal-a"); err != nil {
		t.Fatal(err)
	}
	if left := runtimeMax(t, h.units.last().properties); left <= 900*time.Millisecond || left > time.Second {
		t.Errorf("the unit of a VM of one second runs %s from its boot", left)
	}
	rec := mustLoad(t, h.engine, "bare-tlocal-a")
	if rec.Lifetime != 0 || rec.EndsAt.Before(before.Add(time.Second)) || rec.EndsAt.After(time.Now().Add(time.Second)) {
		t.Errorf("after the boot at %s the record has lifetime %s and ends at %s", before, rec.Lifetime, rec.EndsAt)
	}

	spec.EndsAt, spec.Lifetime = time.Now().Add(time.Minute), time.Hour
	if err := host.CreateBare(t.Context(), "bare-tlocal-b", spec); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(t.Context(), "bare-tlocal-b"); err != nil {
		t.Fatal(err)
	}
	if rec = mustLoad(t, h.engine, "bare-tlocal-b"); rec.Lifetime != 0 || !rec.EndsAt.Equal(spec.EndsAt) {
		t.Errorf("a lifetime past the end left lifetime %s and the end at %s, want %s", rec.Lifetime, rec.EndsAt, spec.EndsAt)
	}
}

// What a start does before the unit can take long. A VM whose end passes
// meanwhile is not started, and one that is started runs only what is
// left then.
func TestAStartCountsWhatIsLeftAsTheUnitStarts(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.units.versionTakes = 600 * time.Millisecond
	spec := BareSpec{Image: bareImage, CPUMillis: 1000, MemoryBytes: 1 << 30, EndsAt: time.Now().Add(2 * time.Second)}
	if err := host.CreateBare(t.Context(), "bare-tlocal-a", spec); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(t.Context(), "bare-tlocal-a"); err != nil {
		t.Fatal(err)
	}
	// What is left is read before the unit is asked for, in whole
	// milliseconds, and well within the time the version took.
	call := h.units.last()
	if left, atStart := runtimeMax(t, call.properties), spec.EndsAt.Sub(call.at); left < atStart-time.Millisecond || left > atStart+h.units.versionTakes/2 {
		t.Errorf("the unit runs %s, and the VM ended %s after the unit was asked for", left, atStart)
	}
	starts := len(h.units.started)

	spec.EndsAt = time.Now().Add(300 * time.Millisecond)
	if err := host.CreateBare(t.Context(), "bare-tlocal-b", spec); err != nil {
		t.Fatal(err)
	}
	if err := host.Start(t.Context(), "bare-tlocal-b"); err == nil || !strings.Contains(err.Error(), "ended at") {
		t.Errorf("a start that reached the unit past the VM's end = %v", err)
	}
	if len(h.units.started) != starts {
		t.Errorf("the unit was started with %v", h.units.last().properties)
	}
}

func TestEngineRefusesABareVMWithMoreThanItsImage(t *testing.T) {
	h := newHarness(t)
	ends := time.Now().Add(time.Minute)
	good := options{Kind: vmkind.Bare, Offline: true, NoSwap: true, EndsAt: ends}
	for name, tc := range map[string]struct {
		spec func(*runtime.Spec)
		opts func(*options)
		want string
	}{
		"an environment":     {spec: func(s *runtime.Spec) { s.Env = map[string]string{"CLOUDFIELD_RUN_ID": "bare-a"} }, want: "no mounts"},
		"a mount":            {spec: func(s *runtime.Spec) { s.Mounts = []runtime.Mount{{HostPath: "/home/m1", ContainerPath: "/root"}} }, want: "no mounts"},
		"a checkout":         {spec: func(s *runtime.Spec) { s.WorktreeHostPath, s.WorktreeMountPath = "/srv/w", "/workspace" }, want: "no mounts"},
		"a program":          {spec: func(s *runtime.Spec) { s.Programs = []runtime.Program{{}} }, want: "no mounts"},
		"a setup script":     {spec: func(s *runtime.Spec) { s.SetupScript = "true" }, want: "no mounts"},
		"a user":             {spec: func(s *runtime.Spec) { s.User = "1000:1000" }, want: "no mounts"},
		"sudo":               {spec: func(s *runtime.Spec) { s.Sudo = true }, want: "no mounts"},
		"egress":             {spec: func(s *runtime.Spec) { s.Egress = true }, want: "no mounts"},
		"another command":    {spec: func(s *runtime.Spec) { s.Command = []string{"/bin/agent"} }, want: "no mounts"},
		"another name's key": {spec: func(s *runtime.Spec) { s.CreationKey = "run-a" }, want: "no mounts"},
		"an image by tag":    {spec: func(s *runtime.Spec) { s.Image = "registry.example/tools/base:latest" }, want: "by digest"},
		"no CPU limit":       {spec: func(s *runtime.Spec) { s.CPULimit = 0 }, want: "CPU limit"},
		"a network":          {opts: func(o *options) { o.Offline = false }, want: "no network"},
		"swap":               {opts: func(o *options) { o.NoSwap = false }, want: "no network"},
		"a browser":          {opts: func(o *options) { o.Browser = true }, want: "no network"},
		"a served socket":    {opts: func(o *options) { o.Serves = []guest.Socket{{Port: 9, Path: "/run/s"}} }, want: "no network"},
		"a made directory":   {opts: func(o *options) { o.OwnedDirs = []string{"/run/d"} }, want: "no network"},
		"no end":             {opts: func(o *options) { o.EndsAt = time.Time{} }, want: "an end"},
		"an end that passed": {opts: func(o *options) { o.EndsAt = time.Now().Add(-time.Second) }, want: "an end"},
	} {
		spec := bareSpec("bare-a", BareSpec{Image: bareImage, CPUMillis: 1000, MemoryBytes: 1 << 30})
		opts := good
		if tc.spec != nil {
			tc.spec(&spec)
		}
		if tc.opts != nil {
			tc.opts(&opts)
		}
		if _, err := h.engine.create(t.Context(), "bare-a", spec, opts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: create = %v, want an error with %q", name, err, tc.want)
		}
		if _, err := h.engine.load("bare-a"); err == nil {
			t.Fatalf("%s: the refused create left a VM", name)
		}
	}
}

// The end is a time, not a duration from each start: a start close to it
// gets what is left, and none after it.
func TestABareVMDoesNotStartPastItsEnd(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	if err := host.CreateBare(t.Context(), "bare-tlocal-a", BareSpec{Image: bareImage, CPUMillis: 1000, MemoryBytes: 1 << 30, EndsAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	rec := mustLoad(t, h.engine, "bare-tlocal-a")
	if left, err := lifetimeLeft(rec, rec.EndsAt.Add(-90*time.Second)); err != nil || left != 90*time.Second {
		t.Errorf("90 s before the end: %s, %v", left, err)
	}
	if left, err := lifetimeLeft(rec, rec.EndsAt.Add(-500*time.Millisecond)); err != nil || left != 500*time.Millisecond {
		t.Errorf("500 ms before the end: %s, %v", left, err)
	}
	for _, at := range []time.Duration{-500 * time.Microsecond, 0, time.Hour} {
		if left, err := lifetimeLeft(rec, rec.EndsAt.Add(at)); err == nil {
			t.Errorf("%s from the end, the VM may run %s", at, left)
		}
	}
	rec.EndsAt = time.Now().Add(-time.Minute)
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	starts := len(h.units.started)
	if err := host.Start(t.Context(), "bare-tlocal-a"); err == nil || !strings.Contains(err.Error(), "ended at") {
		t.Fatalf("start past the end = %v", err)
	}
	if len(h.units.started) != starts {
		t.Error("a VM past its end got a unit")
	}
}
