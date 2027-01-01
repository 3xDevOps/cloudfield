package scheduler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrecovery"
)

func retainEarlierPark(t *testing.T, f *workerCaptureFixture) {
	t.Helper()
	ctx, i := t.Context(), f.intent
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const data = "prior checkout"
	park := artifact.Park{Checkout: i.Run, Reason: "prior", Readable: true, Point: artifact.Point{Capture: f.frozen, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))}}
	receipt, err := f.db.ParkCheckout(ctx, f.objects, park, strings.NewReader(data))
	must(err)
	must(f.db.SelectParks(ctx, i.Run, i.Generation, i.Wake, []domain.RunID{i.Run}, []artifact.Receipt{receipt}))
	must(f.db.UnplaceRun(ctx, i.Run, i.Generation, "released", f.at))
	gen, err := f.db.ReserveWorkerGeneration(ctx, i.Run, i.Generation, f.at)
	must(err)
	must(f.db.PlaceRunOnWorker(ctx, i.Run, gen, i.Worker, f.at))
	f.intent.Generation, f.frozen.Generation = gen, gen
	f.intent.ID = fmt.Sprintf("stopped-%s-%d-%d", i.Run, gen, i.Wake)
}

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
		b, marshalErr := json.Marshal(sc)
		must(marshalErr)
		if p, d, inspectErr := InspectFrozenWorker(ctx, f.db, b, i.Run); inspectErr == nil || p != (store.FrozenWorker{}) || d != (artifact.Digest{}) {
			t.Fatal("inspected a changed capture")
		}
	}
	source := workerrecovery.Session{Team: i.Team, Worker: i.Worker, Run: i.Run, Generation: i.Generation}
	dst := workerrecovery.Target{Source: source, Worker: "second", Generation: i.Generation + 1}
	controller, err := workerrecovery.New(i.Team, f.db, f.objects, t.TempDir())
	must(err)
	bad := proof
	bad.Tree.Manifest[0]++
	if _, frozenErr := controller.Frozen(ctx, dst, bad); frozenErr == nil {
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
		data, readErr := io.ReadAll(disks.State)
		must(readErr)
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
	path := f.s.cfg.PTY.ItemLogPath(i.Run)
	f.s.acp.notice(i.Run, "error", "Enhanced agent failed", "disconnected")
	extended, err := os.ReadFile(path)
	must(err)
	if len(extended) <= len(history) {
		t.Fatal("no later notice")
	}
	must(resume(extended))
	if resume(bytes.Replace(extended, []byte("Enhanced agent failed"), []byte("other"), 1)) == nil ||
		resume(bytes.Replace(extended, []byte(`"description":"disconnected"`), []byte(`"description":"disconnected","action":{}`), 1)) == nil {
		t.Fatal("accepted a different notice")
	}
	must(resume(history))
	log, err := acphost.OpenLog(path)
	must(err)
	must(log.Append(&acphost.Item{Kind: acphost.KindMessage, Message: &acphost.Message{Role: "user", Text: "later"}}))
	must(log.Close())
	changedLog, err := os.ReadFile(path)
	must(err)
	if resume(changedLog) == nil || resume(extended[:len(extended)-1]) == nil {
		t.Fatal("accepted changed work after the freeze")
	}
	parks, err := f.db.SelectedParks(ctx, i.Run)
	must(err)
	if len(parks) != 1 || parks[i.Run].Generation != i.Generation-1 {
		t.Fatal("earlier park changed")
	}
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
