//go:build kvm

package vm

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMHelperInATeamsVMGetsNamedValues boots a team's session VM whose
// spec names a variable in SecretEnv and runs a helper beside its session.
// The helper's process has the value, and no file of the team's folder but
// the VM's own disks holds it: not with the helper placed, not after a
// start refused for another value, and not once the helper is forgotten.
// The values are made up here and never printed: the guest answers with a
// digest.
func TestKVMHelperInATeamsVMGetsNamedValues(t *testing.T) {
	h := newCheckoutHost(t)
	dataDir := filepath.Dir(h.e.root)
	slice := func(team teamkey.Key) string { return "cloudfield-t-" + team.String() + ".slice" }
	h.e.cfg.Helpers = true
	h.e.cfg.Teams = &TeamLayout{
		Root:  filepath.Join(dataDir, "teams"),
		Slice: slice,
		Cgroup: func(cgroupRoot string, team teamkey.Key) string {
			return filepath.Join(cgroupRoot, runtime.SessionSlice, "cloudfield-t.slice", slice(team))
		},
		SameFilesystem: disk.SameFilesystem,
	}
	if err := h.e.cfg.Teams.check(dataDir); err != nil {
		t.Fatal(err)
	}
	const team = teamkey.Key("tkvmteamcccc2")
	if !team.Valid() {
		t.Fatalf("%s is no team key", team)
	}
	run := fmt.Sprintf("run-vmhtv-%x", time.Now().Unix())
	key := string(team) + "-" + run
	made := func() string {
		t.Helper()
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		return "vmtest-" + hex.EncodeToString(raw)
	}
	value, other := made(), made()
	sum := sha256.Sum256([]byte(value))
	digest := hex.EncodeToString(sum[:])

	ws := domain.WorkspaceID("wshelperteam")
	base := h.workspace(t, ws, 20)
	ctx := t.Context()
	t.Cleanup(func() { _ = h.e.destroy(context.Background(), key) })
	t.Cleanup(func() { _ = h.git.RemoveRunHistory(context.Background(), domain.RunID(key)) })
	checkout, _, err := h.git.CreateRunCheckoutAt(ctx, ws, domain.RunID(key), base, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	spec := runtime.Spec{
		Image: cmp.Or(os.Getenv("CLOUDFIELD_TEST_IMAGE"), checkoutImage), CreationKey: key, TTY: true, User: "1000:1000",
		Command:   []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env:       map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/home/cloudfield", "NAMED": value},
		SecretEnv: []string{"NAMED"},
		CPULimit:  2, MemoryLimitBytes: 1 << 30,
		WorktreeHostPath: checkout, WorktreeMountPath: "/workspace", WorkingDir: "/workspace",
	}
	if _, err = h.e.create(ctx, key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = h.e.start(ctx, key); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{vms: h.e}
	client, err := rt.HelperClient(ctx, domain.RunID(key))
	if err != nil {
		t.Fatal(err)
	}
	git, err := rt.Git(ctx, domain.RunID(key))
	if err != nil {
		t.Fatal(err)
	}
	ref := guest.HelperRef{Run: "ha", Generation: 1, Incarnation: "one"}
	err = client.StartHelper(ctx, guest.HelperSpec{
		Ref:   ref,
		Trees: []guest.HelperTree{{Key: "ta", ParentKey: key, Commit: base, Branch: "task/a"}},
		UID:   1000, GID: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = git.Cut(ctx, ref, "ta"); err != nil {
		t.Fatal(err)
	}
	id := HelperID(domain.RunID(key), ref)

	// rests fails where a file of the team's folder that is not one of
	// the VM's own disks holds either value.
	folder := filepath.Join(h.e.cfg.Teams.Root, string(team))
	own := []string{filepath.Join("vm", run, rootDisk), filepath.Join("vm", run, dataDisk)}
	rests := func(when string) {
		t.Helper()
		found, searchErr := disk.FilesHolding(folder, [][]byte{[]byte(value), []byte(other)}, func(string) bool { return false })
		if searchErr != nil {
			t.Fatalf("%s: search the team's folder: %v", when, searchErr)
		}
		found = slices.DeleteFunc(found, func(rel string) bool { return slices.Contains(own, rel) })
		if len(found) > 0 {
			t.Fatalf("%s: a value of the named variable is in files that are not the VM's disks: %s", when, strings.Join(found, ", "))
		}
	}
	start := func(named string) error {
		return rt.StartHelperMain(ctx, id, runtime.ExecSpec{Argv: []string{"/bin/sh", "-c", "exec sleep infinity"}, Env: []string{"HELPER_RUN=ha", "NAMED=" + named}, Cols: 80, Rows: 24}, []string{"NAMED"})
	}
	rests("before a helper starts")
	if err = start(other); err == nil || !strings.Contains(err.Error(), "NAMED") || strings.Contains(err.Error(), other) || strings.Contains(err.Error(), value) {
		t.Fatalf("a helper with another value was not refused by the variable's name alone (refused: %t)", err != nil)
	}
	rests("after a refused start")
	if kept, keptErr := rt.HelperEnvKept(id); keptErr != nil || kept {
		t.Fatalf("the refused helper's environment is kept = %v, %v; want none", kept, keptErr)
	}
	if err = start(value); err != nil {
		t.Fatalf("a helper with the VM's own value: %v", err)
	}
	rests("with the helper placed")

	p, att, err := h.e.spawn(ctx, key, guest.ProcessSpec{
		ID: "helper-team-values", Argv: []string{"/bin/sh", "-c", `printf %s "$NAMED" | sha256sum | cut -d' ' -f1; printf %s "$HELPER_RUN"`}, Dir: "/workspace", Helper: ref, Lossless: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = att.Close() }()
	if err = p.CloseStdin(ctx); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := readLimited(ctx, att)
	if err != nil {
		t.Fatalf("read the helper's process: %v", err)
	}
	if code, waitErr := p.Wait(ctx); waitErr != nil || code != 0 || strings.TrimSpace(out+errOut) != digest+"\nha" {
		t.Fatalf("the helper's process does not have the named value and its own variable (exit %d, %v)", code, waitErr)
	}

	if forgetErr := rt.ForgetHelper(id); forgetErr != nil {
		t.Fatal(forgetErr)
	}
	rests("once the helper is forgotten")
	if kept, keptErr := rt.HelperEnvKept(id); keptErr != nil || kept {
		t.Fatalf("the forgotten helper's environment is kept = %v, %v; want none", kept, keptErr)
	}
}
