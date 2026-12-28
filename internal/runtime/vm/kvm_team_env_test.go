//go:build kvm

package vm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// A team's session keeps the value of a variable its spec names in
// SecretEnv on its own disks and nowhere else on the machine, and still
// has it after a stop and a cold start. The value is made up here and is
// never printed: the guest answers with its digest.
func TestKVMTeamSessionKeepsNamedValuesOnItsDisks(t *testing.T) {
	// The engine gets a data directory of its own, image store and all, in
	// the one the tests share: the searches below read every file of it,
	// and nothing another engine left. Its name is short, for the sockets'
	// paths.
	shared := os.Getenv("CLOUDFIELD_VM_TEST_DIR")
	if shared != "" && os.Geteuid() == 0 {
		if err := os.MkdirAll(shared, 0o700); err != nil {
			t.Fatal(err)
		}
		private, ownErr := os.MkdirTemp(shared, "e")
		if ownErr != nil {
			t.Fatal(ownErr)
		}
		t.Cleanup(func() { _ = os.RemoveAll(private) })
		t.Setenv("CLOUDFIELD_VM_TEST_DIR", private)
	}
	e := kvmEngine(t)
	dataDir := filepath.Dir(e.root)
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
	e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "cloudfield-t.slice", slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err := e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	const (
		team = teamkey.Key("tkvmteamcccc2")
		run  = "run-vmtest-v"
		key  = string(team) + "-" + run
	)
	if !team.Valid() {
		t.Fatalf("%s is no team key", team)
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	value := "vmtest-" + hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(value))
	digest := hex.EncodeToString(sum[:])

	// A file another engine left in the directory the tests share is none
	// of those the searches read.
	earlier, leftErr := os.MkdirTemp(shared, "earlier-")
	if leftErr != nil {
		t.Fatal(leftErr)
	}
	t.Cleanup(func() { _ = os.RemoveAll(earlier) })
	if _, leftErr = rand.Read(raw); leftErr != nil {
		t.Fatal(leftErr)
	}
	unrelated := []byte("vmtest-" + hex.EncodeToString(raw))
	if leftErr = os.WriteFile(filepath.Join(earlier, "left"), unrelated, 0o600); leftErr != nil {
		t.Fatal(leftErr)
	}
	read, leftErr := disk.FilesHolding(dataDir, [][]byte{unrelated}, func(string) bool { return false })
	if leftErr != nil {
		t.Fatalf("search the data directory: %v", leftErr)
	}
	if len(read) != 0 {
		t.Fatalf("the search of this VM's data directory reads what another engine left beside it: %s", strings.Join(read, ", "))
	}

	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key,
		// The main process writes the digest of what it was started with,
		// and the value itself to the root disk, where the search must
		// find it.
		Command:   []string{"/bin/sh", "-c", `printf %s "$NAMED" | sha256sum | cut -d' ' -f1 > /var/main-digest; printf %s "$NAMED" > /var/main-value; sync; exec sleep infinity`},
		Env:       map[string]string{"CLOUDFIELD_RUN_ID": run, "HOME": "/root", "NAMED": value, "PLAIN": "plain"},
		SecretEnv: []string{"NAMED"},
		CPULimit:  1, MemoryLimitBytes: 1 << 30, PidsLimit: 512,
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session, Offline: true}); err != nil {
		t.Fatalf("create: %v", err)
	}

	// answers checks the value a new process gets and the one the main
	// process of this boot got.
	answers := func(when string) {
		t.Helper()
		const script = `printf %s "$NAMED" | sha256sum | cut -d' ' -f1; for i in $(seq 100); do [ -s /var/main-digest ] && break; sleep 0.1; done; cat /var/main-digest; printf %s "$PLAIN"`
		out, code := vmRun(t, e, key, script)
		if want := digest + "\n" + digest + "\nplain"; code != 0 || out != want {
			t.Fatalf("%s: a new process and the main process do not both have the named value and the plain one (exit %d)", when, code)
		}
	}
	// rests fails unless the value is on the VM's own disks and in no
	// other file of the data directory.
	own := []string{filepath.Join("teams", string(team), "vm", run, rootDisk), filepath.Join("teams", string(team), "vm", run, dataDisk)}
	rests := func(when string) {
		t.Helper()
		found, err := disk.FilesHolding(dataDir, [][]byte{[]byte(value)}, func(string) bool { return false })
		if err != nil {
			t.Fatalf("%s: search the data directory: %v", when, err)
		}
		var elsewhere []string
		onDisk := false
		for _, rel := range found {
			if slices.Contains(own, rel) {
				onDisk = true
			} else {
				elsewhere = append(elsewhere, rel)
			}
		}
		if !onDisk {
			t.Errorf("%s: the search found the named value on none of the VM's disks, so it proves nothing", when)
		}
		if len(elsewhere) > 0 {
			t.Errorf("%s: the named value is in files that are not the VM's disks: %s", when, strings.Join(elsewhere, ", "))
		}
	}
	stop := func() {
		t.Helper()
		if out, code := vmRun(t, e, key, "rm /var/main-digest && sync"); code != 0 {
			t.Fatalf("clear the main process's digest: exit %d: %s", code, out)
		}
		if err := e.stop(t.Context(), key, -1); err != nil {
			t.Fatalf("stop: %v", err)
		}
	}

	if err := e.start(t.Context(), key); err != nil {
		t.Fatalf("first start: %v", err)
	}
	answers("after the first start")
	stop()
	rests("after the first stop")

	if err := e.start(t.Context(), key); err != nil {
		t.Fatalf("cold start: %v", err)
	}
	answers("after a cold start")
	stop()
	rests("after the second stop")

	// The guest writes its whole data disk. A start is refused while one
	// byte of what the record points at differs, and runs again on the
	// bytes as they were written.
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Named == nil {
		t.Fatal("the record does not say where the data disk keeps the named value")
	}
	flip := func() {
		t.Helper()
		f, openErr := os.OpenFile(rec.Data.Path, os.O_RDWR, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		one := make([]byte, 1)
		_, readErr := f.ReadAt(one, rec.Named.Offset+rec.Named.Length/2)
		one[0] ^= 1
		_, writeErr := f.WriteAt(one, rec.Named.Offset+rec.Named.Length/2)
		if flipErr := errors.Join(readErr, writeErr, f.Close()); flipErr != nil {
			t.Fatal(flipErr)
		}
	}
	flip()
	if err = e.start(t.Context(), key); err == nil || strings.Contains(err.Error(), value) {
		t.Fatalf("a start on a changed data disk was not refused without the value (refused: %t)", err != nil)
	}
	if state, stateErr := e.units.State(t.Context(), unitName(key)); stateErr != nil || state.Active {
		t.Errorf("the refused start left the unit active: %v", stateErr)
	}
	flip()
	if err = e.start(t.Context(), key); err != nil {
		t.Fatalf("start on the data disk as it was written: %v", err)
	}
	answers("after the refused start")
	stop()
	rests("after the third stop")
}
