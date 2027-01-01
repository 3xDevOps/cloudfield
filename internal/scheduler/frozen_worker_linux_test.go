package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func checkFrozenRestart(t *testing.T, f *workerCaptureFixture, point artifact.Point) {
	t.Helper()
	ctx, i := t.Context(), f.intent
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(f.s.sidecarPath(i.Run))
	must(err)
	f.reopen(t)
	proof, selection, err := InspectFrozenWorker(ctx, f.db, raw, i.Run)
	must(err)
	if proof.Intent != i || proof.Point != point || selection == (artifact.Digest{}) || proof.Native.Scope.NativeID != workerNativeID {
		t.Fatal("reopened a different capture")
	}
	for _, change := range []func(*endIntent){
		func(e *endIntent) { e.StartAfter = true },
		func(e *endIntent) { e.WorkerGit.Staged = false },
		func(e *endIntent) { e.WorkerGit.Intent.CreateID += "-later" },
		func(e *endIntent) { e.WorkerGit.Selection[0]++ },
		func(e *endIntent) { e.WorkerGit.State[0]++ },
	} {
		var sc sidecar
		must(json.Unmarshal(raw, &sc))
		change(sc.Ending)
		b, err := json.Marshal(sc)
		must(err)
		if p, d, err := InspectFrozenWorker(ctx, f.db, b, i.Run); err == nil || p != (store.FrozenWorker{}) || d != (artifact.Digest{}) {
			t.Fatal("inspected a changed capture")
		}
	}
	source := workerrecovery.Session{Team: i.Team, Worker: i.Worker, Run: i.Run, Generation: i.Generation}
	dst := workerrecovery.Target{Source: source, Worker: "second", Generation: i.Generation + 1}
	controller, err := workerrecovery.New(i.Team, f.db, f.objects, t.TempDir())
	must(err)
	bad := proof
	bad.Tree.Manifest[0]++
	if _, err := controller.Frozen(ctx, dst, bad); err == nil {
		t.Fatal("accepted another checkout")
	}
	cold, err := controller.Frozen(ctx, dst, proof)
	must(err)
	count := 0
	install := func(_ context.Context, got workerrecovery.Target, disks workerrecovery.Restore) error {
		count++
		if got != dst || disks.Point != point || disks.Park != nil || disks.Checkout != nil {
			t.Fatal("unexpected replacement")
		}
		data, err := io.ReadAll(disks.State)
		must(err)
		if string(data) != "state" {
			t.Fatal("wrong disk")
		}
		return nil
	}
	changed := dst
	changed.Generation++
	if _, err = cold.Restore(ctx, changed, nil, install); err == nil || count != 0 {
		t.Fatal("stage crossed generations")
	}
	got, err := cold.Restore(ctx, dst, nil, install)
	must(err)
	if got != point || count != 1 {
		t.Fatal("missing selected state")
	}
	profiles, err := f.s.nativeProfiles(i.Run)
	must(err)
	history, err := os.ReadFile(f.s.cfg.PTY.ItemLogPath(i.Run))
	must(err)
	home, err := os.OpenRoot(t.TempDir())
	must(err)
	defer func() { _ = home.Close() }()
	target := native.Profile{Home: home}
	resume := func(b []byte) error {
		return cold.ResumeNative(ctx, dst, profiles, target, bytes.NewReader(b), os.Getuid(), os.Getgid())
	}
	if err = resume([]byte(workerNativeLog)); err == nil {
		t.Fatal("accepted the history before the last notice")
	}
	must(resume(history))
	must(resume(history))
	turns, err := home.ReadFile(".claude/projects/-workspace/" + workerNativeID + ".jsonl")
	must(err)
	if string(turns) != workerNativeTurns {
		t.Fatal("changed native conversation")
	}
	_, err = f.db.NextWorkerCall(ctx, i.Run, i.Generation, proof.Native.Scope.Attempt, "resume", f.at)
	must(err)
	if _, err = cold.Restore(ctx, dst, nil, install); err == nil || count != 1 || resume(history) == nil {
		t.Fatal("reused an earlier pause")
	}
}
