//go:build kvm

package scheduler

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMAnAgentUnpacksItsNativeModuleOnceForItsMember launches two omp
// sessions of one member, one after the other, in real VMs. The agent is a
// stand-in that starts as omp does: it unpacks a 150 MiB module into
// <PI_NATIVES_DIR>/<version>, or into its data directory without the
// variable, unless the file is there at its size, and then reads it. It
// also writes to the member's caches, as a session's tools do, so each
// session's caches become the member's newest when its VM stops. The second
// session finds what the first unpacked.
func TestKVMAnAgentUnpacksItsNativeModuleOnceForItsMember(t *testing.T) {
	const size = 150 << 20
	script := `dir=${PI_NATIVES_DIR:-$HOME/.local/share/omp/natives}/1.0.0
began=$(date +%s%N)
if [ "$(stat -c %s "$dir/module" 2>/dev/null)" != ` + strconv.Itoa(size) + ` ]; then
	mkdir -p "$dir" && gunzip -c "$HOME/module.gz" > "$dir/module.tmp" && mv "$dir/module.tmp" "$dir/module" || exit 1
	echo "$dir" >> "$HOME/unpacks"
fi
cat "$dir/module" > /dev/null || exit 1
date > "$CLOUDFIELD_CACHE_DIR/used"
echo "$(( ($(date +%s%N) - began) / 1000000 ))" >> "$HOME/starts"
exec sleep 600`
	e, vms := kvmScheduler(t, func(cfg *Config) {
		cfg.Harnesses = map[string]HarnessSpec{"omp": {TUIArgs: []string{"sh", "-c", script}}}
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Half of it compresses, as a native module's code and data do.
	packed, err := os.Create(filepath.Join(home, "module.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(packed)
	chunk := make([]byte, 1<<20)
	for range size >> 20 {
		_, _ = rand.Read(chunk[:len(chunk)/2])
		if _, err = zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = packed.Close(); err != nil {
		t.Fatal(err)
	}
	lines := func(name string) []string {
		data, _ := os.ReadFile(filepath.Join(home, name))
		return strings.Fields(string(data))
	}
	caches := func() string {
		links, _ := filepath.Glob(filepath.Join(os.Getenv("CLOUDFIELD_VM_TEST_DIR"), "vm", "images", "caches", "*", "current"))
		var newest strings.Builder
		for _, link := range links {
			name, _ := os.Readlink(link)
			newest.WriteString(link + "=" + name + "\n")
		}
		return newest.String()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	for n := 1; n <= 2; n++ {
		run, launchErr := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "omp", domain.LaunchTUI)
		if launchErr != nil {
			t.Fatalf("Launch: %v", launchErr)
		}
		sc, sidecarErr := e.sched.readSidecar(run.ID)
		if sidecarErr != nil {
			t.Fatal(sidecarErr)
		}
		cid := runtime.ID(sc.ContainerID)
		t.Cleanup(func() {
			cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
			defer ccancel()
			_ = vms.Destroy(cctx, cid)
		})
		waitFor(t, "the agent of session "+strconv.Itoa(n)+" to start", func() bool { return len(lines("starts")) == n })
		t.Logf("session %d: the agent took %s ms to start; unpacked so far into %v", n, lines("starts")[n-1], lines("unpacks"))
		before := caches()
		if err = vms.Stop(ctx, cid, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			waitFor(t, "the first session's caches to become the member's newest", func() bool { return caches() != before })
		}
	}
	if unpacks := lines("unpacks"); len(unpacks) != 1 {
		t.Fatalf("two sessions of one member unpacked the module %d times, into %v; want once", len(unpacks), unpacks)
	}
}
