//go:build integration

package gitengine

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

func TestSnapshotHistorySurvivesCheckoutCleanupAndExplicitDeletion(t *testing.T) {
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "durable snapshots", "")
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	var trees []string
	for i := range 5 {
		if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte(fmt.Sprintf("version %d\n", i)), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		// Snapshot trees may borrow committed blobs from checkout alternates.
		if _, commitAllErr := e.CommitAll(ctx, "run1", fmt.Sprintf("version %d", i), domain.GitIdentity{}, nil); commitAllErr != nil {
			t.Fatal(commitAllErr)
		}
		tree, writeSnapshotTreeLockedErr := e.writeSnapshotTreeLocked(ctx, "run1", checkout)
		if writeSnapshotTreeLockedErr != nil {
			t.Fatal(writeSnapshotTreeLockedErr)
		}
		trees = append(trees, tree)
	}
	evidence, err := e.CaptureEvidence(ctx, "run1", "packet1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, gitErr := e.gitBareBounded(ctx, store, 0, "update-ref", "refs/valuable/keep", trees[0]); gitErr != nil {
		t.Fatal(gitErr)
	}
	sourceTip := bareRevParse(t, e, "ws1", "refs/heads/main")
	if _, publishRunBranchErr := e.PublishRunBranch(ctx, "run1"); publishRunBranchErr != nil {
		t.Fatal(publishRunBranchErr)
	}
	branchTip := bareRevParse(t, e, "ws1", "refs/heads/"+branch)
	if removeRunCheckoutErr := e.RemoveRunCheckout(ctx, "run1"); removeRunCheckoutErr != nil {
		t.Fatal(removeRunCheckoutErr)
	}
	if removeRunCheckoutErr := e.RemoveRunCheckout(ctx, "run1"); removeRunCheckoutErr != nil {
		t.Fatalf("idempotent checkout removal: %v", removeRunCheckoutErr)
	}
	if _, statErr := os.Stat(checkout); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("checkout survived cleanup: %v", statErr)
	}
	restarted, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	e = restarted
	for i := range len(trees) - 1 {
		patch, patchErr := e.RunPatch(ctx, "run1", PatchRequest{From: trees[i], To: trees[i+1]})
		if patchErr != nil || !strings.Contains(patch.Text, fmt.Sprintf("+version %d", i+1)) {
			t.Fatalf("recorded interval %d after restart/cleanup = %+v, %v", i, patch, patchErr)
		}
	}
	patch, err := e.RunPatch(ctx, "run1", PatchRequest{})
	if err != nil || !patch.Recorded || !strings.Contains(patch.Text, "+version 4") {
		t.Fatalf("current diff = %+v, %v", patch, err)
	}
	patch, err = e.RenderEvidence(ctx, "ws1", evidence.Commit, 0)
	if err != nil || !strings.Contains(patch.Text, "+version 4") {
		t.Fatalf("retained evidence = %+v, %v", patch, err)
	}
	for range 2 {
		if removeRunHistoryErr := e.RemoveRunHistory(ctx, "run1"); removeRunHistoryErr != nil {
			t.Fatalf("explicit history deletion: %v", removeRunHistoryErr)
		}
	}
	if _, statErr := os.Stat(store); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("snapshot store survived explicit deletion: %v", statErr)
	}
	if _, patchErr := e.RunPatch(ctx, "run1", PatchRequest{From: trees[0], To: trees[4]}); !errors.Is(patchErr, ErrSnapshotTreeMissing) {
		t.Fatalf("deleted history = %v", patchErr)
	}
	patch, err = e.RenderEvidence(ctx, "ws1", evidence.Commit, 0)
	if err != nil || !strings.Contains(patch.Text, "+version 4") {
		t.Fatalf("explicit history deletion removed evidence: %+v, %v", patch, err)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/main"); got != sourceTip {
		t.Fatalf("source branch changed: %s != %s", got, sourceTip)
	}
	if got := bareRevParse(t, e, "ws1", "refs/heads/"+branch); got != branchTip {
		t.Fatalf("session branch changed: %s != %s", got, branchTip)
	}
}

func TestSnapshotHistoryMigratesLegacyAndDeduplicatesUnchangedTrees(t *testing.T) {
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e.cfg.EventLog = log
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "legacy snapshots", "")
	if err != nil {
		t.Fatal(err)
	}
	// Source ancestry is available through checkout alternates, but is not
	// owned snapshot history and must not all be copied during migration.
	if writeErr := os.WriteFile(filepath.Join(checkout, "unrelated.txt"), []byte("unrelated source history\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	unrelated, err := e.CommitAll(ctx, "run1", "unrelated source", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	unrelatedTree, err := e.git(ctx, checkout, "rev-parse", unrelated+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	if removeErr := os.Remove(filepath.Join(checkout, "unrelated.txt")); removeErr != nil {
		t.Fatal(removeErr)
	}
	if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("older\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, commitAllErr := e.CommitAll(ctx, "run1", "borrowed snapshot blob", domain.GitIdentity{}, nil); commitAllErr != nil {
		t.Fatal(commitAllErr)
	}
	borrowed, err := e.git(ctx, checkout, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	if _, publishRunBranchErr := e.PublishRunBranch(ctx, "run1"); publishRunBranchErr != nil {
		t.Fatal(publishRunBranchErr)
	}
	if writeErr := os.WriteFile(filepath.Join(checkout, "local.txt"), []byte("local snapshot root\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	// Build the actual old layout: an initialized bare Git directory with
	// HEAD and objects, but last is its only published-history catalog.
	if ensureScratchGitDirErr := e.ensureScratchGitDir(ctx, store, checkout); ensureScratchGitDirErr != nil {
		t.Fatal(ensureScratchGitDirErr)
	}
	index, err := e.scratchIndex(ctx, store, checkout, "run1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, gitStagedErr := e.gitStaged(ctx, checkout, index, 0, "add", "-A"); gitStagedErr != nil {
		t.Fatal(gitStagedErr)
	}
	older, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	older = strings.TrimSpace(older)
	// Exercise a legacy local packed tree as well as the loose latest tree.
	if _, _, gitErr := e.gitBareBounded(ctx, store, 0, "update-ref", "refs/legacy-temporary", older); gitErr != nil {
		t.Fatal(gitErr)
	}
	if _, _, gitErr := e.gitBareBounded(ctx, store, 0, "repack", "-a", "-d", "-l"); gitErr != nil {
		t.Fatal(gitErr)
	}
	if _, _, gitErr := e.gitBareBounded(ctx, store, 0, "update-ref", "-d", "refs/legacy-temporary"); gitErr != nil {
		t.Fatal(gitErr)
	}
	if removeErr := os.Remove(filepath.Join(checkout, "local.txt")); removeErr != nil {
		t.Fatal(removeErr)
	}
	if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("legacy\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, _, gitStagedErr := e.gitStaged(ctx, checkout, index, 0, "add", "-A"); gitStagedErr != nil {
		t.Fatal(gitStagedErr)
	}
	tree, _, err := e.gitStaged(ctx, checkout, index, 256, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	tree = strings.TrimSpace(tree)
	unrecordedLocal, localErr := e.gitInput(ctx, store, e.gitEnv(), []byte("040000 tree "+tree+"\tunrecorded\n"), "mktree")
	if localErr != nil {
		t.Fatal(localErr)
	}
	unrecordedLocal = strings.TrimSpace(unrecordedLocal)
	// Durable events, not arbitrary alternate objects, identify old history.
	// Cross a page boundary and include an already-pruned endpoint.
	for range 256 {
		if _, publishErr := bus.Publish(ctx, events.Event{WorkspaceID: "ws1", RunID: "run1", Payload: events.RunDiffPayload{Tree: borrowed}}); publishErr != nil {
			t.Fatal(publishErr)
		}
	}
	for _, payload := range []events.RunDiffPayload{
		{ParentTree: borrowed, Tree: older},
		{ParentTree: older, Tree: tree},
		{ParentTree: strings.Repeat("0", len(borrowed)), Tree: tree},
	} {
		if _, publishErr := bus.Publish(ctx, events.Event{WorkspaceID: "ws1", RunID: "run1", Payload: payload}); publishErr != nil {
			t.Fatal(publishErr)
		}
	}
	if _, publishErr := bus.Publish(ctx, events.Event{WorkspaceID: "ws1", RunID: "other-run", Payload: events.RunDiffPayload{Tree: unrelatedTree}}); publishErr != nil {
		t.Fatal(publishErr)
	}
	if _, publishErr := bus.Publish(ctx, events.Event{WorkspaceID: "other-workspace", RunID: "run1", Payload: events.RunDiffPayload{Tree: unrecordedLocal}}); publishErr != nil {
		t.Fatal(publishErr)
	}
	if writeErr := os.WriteFile(filepath.Join(store, lastTreeFile), []byte(tree+"\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, statErr := os.Stat(filepath.Join(store, "HEAD")); statErr != nil {
		t.Fatal(statErr)
	}
	refs, _, err := e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(refname)", "refs/cloudfield/")
	if err != nil || refs != "" {
		t.Fatalf("not a legacy store: %q, %v", refs, err)
	}
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	base, err := e.gitCheckout(ctx, "run1", checkout, "rev-parse", meta.Base+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	patch, err := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: tree})
	if err != nil || !strings.Contains(patch.Text, "+legacy") {
		t.Fatalf("quiet legacy interval: %+v, %v", patch, err)
	}
	if _, statErr := os.Stat(filepath.Join(store, lastTreeFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("read did not migrate last: %v", statErr)
	}
	// Object existence alone is never proof that this run recorded a tree.
	// Known refs remain usable without a log; uncatalogued endpoints fail
	// closed, even when they are present in local objects or alternates.
	e.cfg.EventLog = nil
	for _, unknown := range []string{borrowed, unrelatedTree, unrecordedLocal} {
		for _, interval := range [][2]string{{base, unknown}, {unknown, tree}} {
			if _, rangeErr := e.RunPatch(ctx, "run1", PatchRequest{From: interval[0], To: interval[1]}); !errors.Is(rangeErr, ErrSnapshotTreeMissing) {
				t.Fatalf("uncatalogued interval with no event log = %v", rangeErr)
			}
		}
	}
	if _, knownErr := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: tree}); knownErr != nil {
		t.Fatalf("known recorded refs require an event log: %v", knownErr)
	}
	unavailableLog, logErr := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "unavailable-events.db"))
	if logErr != nil {
		t.Fatal(logErr)
	}
	if closeErr := unavailableLog.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	e.cfg.EventLog = unavailableLog
	if _, rangeErr := e.RunPatch(ctx, "run1", PatchRequest{From: borrowed, To: tree}); rangeErr == nil || errors.Is(rangeErr, ErrSnapshotTreeMissing) {
		t.Fatalf("unavailable event log did not report its recovery error: %v", rangeErr)
	}
	if _, knownErr := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: tree}); knownErr != nil {
		t.Fatalf("known recorded refs failed with an unavailable log: %v", knownErr)
	}
	e.cfg.EventLog = log
	patch, err = e.RunPatch(ctx, "run1", PatchRequest{From: borrowed, To: older})
	if err != nil || !strings.Contains(patch.Text, "+local snapshot root") {
		t.Fatalf("legacy event endpoints were not recovered for a live checkout: %+v, %v", patch, err)
	}
	for _, unknown := range []string{unrelatedTree, unrecordedLocal} {
		if _, rangeErr := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: unknown}); !errors.Is(rangeErr, ErrSnapshotTreeMissing) {
			t.Fatalf("another session/workspace's source tree became recorded history: %v", rangeErr)
		}
	}
	for range 3 {
		if _, writeSnapshotTreeLockedErr := e.writeSnapshotTreeLocked(ctx, "run1", checkout); writeSnapshotTreeLockedErr != nil {
			t.Fatal(writeSnapshotTreeLockedErr)
		}
	}
	if got := e.lastSnapshotTree("run1"); got != tree {
		t.Fatalf("migrated tip = %s", got)
	}
	if _, statErr := os.Stat(filepath.Join(store, lastTreeFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("legacy marker still present: %v", statErr)
	}
	refs, _, err = e.gitBareBounded(ctx, store, -1, "for-each-ref", "--format=%(objectname)", snapshotHistoryRoot)
	if err != nil || strings.Count(refs, tree+"\n") != 1 {
		t.Fatalf("duplicate refs for captured tree: %q, %v", refs, err)
	}
	if strings.Contains(refs, unrelatedTree) {
		t.Fatal("migration cataloged unrelated alternate source history")
	}
	if removeRunCheckoutErr := e.RemoveRunCheckout(ctx, "run1"); removeRunCheckoutErr != nil {
		t.Fatal(removeRunCheckoutErr)
	}
	if got, _ := os.ReadFile(filepath.Join(store, "objects", "info", "alternates")); strings.Contains(string(got), checkout) {
		t.Fatalf("checkout alternate survived detachment: %s", got)
	}
	patch, err = e.RunPatch(ctx, "run1", PatchRequest{From: borrowed, To: tree})
	if err != nil || !strings.Contains(patch.Text, "-older") || !strings.Contains(patch.Text, "+legacy") {
		t.Fatalf("recorded alternate-only root after cleanup: %+v, %v", patch, err)
	}
	if _, patchErr := e.RunPatch(ctx, "run1", PatchRequest{From: strings.Repeat("0", len(borrowed)), To: tree}); !errors.Is(patchErr, ErrSnapshotTreeMissing) {
		t.Fatalf("already-pruned recorded endpoint was not reported unavailable: %v", patchErr)
	}
	patch, err = e.RunPatch(ctx, "run1", PatchRequest{From: older, To: tree})
	if err != nil || !strings.Contains(patch.Text, "-older") || !strings.Contains(patch.Text, "+legacy") {
		t.Fatalf("uncatalogued packed legacy interval after checkout cleanup: %+v, %v", patch, err)
	}
	if _, err := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: unrelatedTree}); !errors.Is(err, ErrSnapshotTreeMissing) {
		t.Fatalf("unrelated alternate history was copied or unavailability hidden: %v", err)
	}
	if _, rangeErr := e.RunPatch(ctx, "run1", PatchRequest{From: base, To: unrecordedLocal}); !errors.Is(rangeErr, ErrSnapshotTreeMissing) {
		t.Fatalf("unrecorded local tree became readable after checkout cleanup: %v", rangeErr)
	}
}

func TestSnapshotOversizedInputLeavesCurrentFilesAndRecovery(t *testing.T) {
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "oversized snapshots", "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(checkout, "large.bin")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if truncateErr := f.Truncate(MaxSnapshotInputBytes + 1); truncateErr != nil {
		_ = f.Close()
		t.Fatal(truncateErr)
	}
	if closeErr := f.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	// A snapshot leaves out an untracked file over the limit, not a tracked one.
	gitOutput(t, checkout, "add", "large.bin")
	if _, writeWatchSnapshotErr := e.writeWatchSnapshot(ctx, "run1", checkout, "", "", publishNothing); !errors.Is(writeWatchSnapshotErr, ErrSnapshotStorageLimit) {
		t.Fatalf("snapshot bound: %v", writeWatchSnapshotErr)
	}
	if _, patchErr := e.RunPatch(ctx, "run1", PatchRequest{}); !errors.Is(patchErr, ErrSnapshotStorageLimit) {
		t.Fatalf("current staging bound: %v", patchErr)
	}
	if _, fileDiffErr := e.FileDiff(ctx, "run1", "large.bin"); !errors.Is(fileDiffErr, ErrSnapshotStorageLimit) {
		t.Fatalf("file staging bound: %v", fileDiffErr)
	}
	if _, captureEvidenceErr := e.CaptureEvidence(ctx, "run1", "packet1"); !errors.Is(captureEvidenceErr, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence staging bound: %v", captureEvidenceErr)
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() != MaxSnapshotInputBytes+1 {
		t.Fatalf("source mutated: %v, %v", info, err)
	}
	if writeErr := os.WriteFile(path, []byte("latest useful content\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, writeWatchSnapshotErr := e.writeWatchSnapshot(ctx, "run1", checkout, "", "", publishNothing); writeWatchSnapshotErr != nil {
		t.Fatal(writeWatchSnapshotErr)
	}
	patch, err := e.RunPatch(ctx, "run1", PatchRequest{})
	if err != nil || !strings.Contains(patch.Text, "latest useful content") {
		t.Fatalf("recovery: %+v, %v", patch, err)
	}
}

func TestEvidenceCopyAndRangeReadersSurviveConcurrentSnapshots(t *testing.T) {
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "concurrent history", "")
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("valuable evidence\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	tree, err := e.writeWatchSnapshot(ctx, "run1", checkout, "", "", publishNothing)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for worker := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := range 8 {
				switch worker {
				case 0:
					revision, err := e.CaptureEvidence(ctx, "run1", fmt.Sprintf("packet%d", i))
					if err != nil {
						t.Error(err)
						return
					}
					patch, err := e.RenderEvidence(ctx, "ws1", revision.Commit, 0)
					if err != nil || !strings.Contains(patch.Text, "valuable evidence") {
						t.Errorf("evidence copy: %+v, %v", patch, err)
						return
					}
				case 1:
					_, err := e.writeWatchSnapshot(ctx, "run1", checkout, "", "", publishNothing)
					if err != nil {
						t.Error(err)
						return
					}
				case 2:
					if _, err := e.RunPatch(ctx, "run1", PatchRequest{From: tree, To: tree}); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestDiffSnapshotFailurePublishesCurrentStatsAndNextIntervalGap(t *testing.T) {
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "snapshot gap", "")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := e.readRunMeta("run1")
	if err != nil {
		t.Fatal(err)
	}
	head, err := e.checkoutHead(ctx, "run1", checkout)
	if err != nil {
		t.Fatal(err)
	}
	// Match StartDiffWatch's publication scope without starting its goroutine.
	e.mu.Lock()
	e.registry["run1"] = runInfo{workspace: "ws1", branch: meta.Branch}
	e.mu.Unlock()
	w := &diffWatch{e: e, ctx: t.Context(), run: "run1", checkout: checkout, base: meta.Base, lastHead: head}
	diffs := subscribeTypes(t, bus, events.TypeRunDiff)
	path := filepath.Join(checkout, "notes.txt")
	if writeErr := os.WriteFile(path, []byte("first\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	w.snapshot()
	first, ok := nextEvent(t, diffs, time.Second)
	if !ok {
		t.Fatal("missing initial diff")
	}
	store, err := e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(store, "index.lock")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "block"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.snapshot()
	failed, ok := nextEvent(t, diffs, time.Second)
	if !ok {
		t.Fatal("same-line-count change lost during snapshot failure")
	}
	gap := failed.Payload.(events.RunDiffPayload)
	if !gap.HistoryGap || gap.SnapshotError == "" || gap.Tree != "" || len(gap.Files) == 0 {
		t.Fatalf("missing current state/gap metadata: %+v", gap)
	}
	if strings.Contains(gap.SnapshotError, checkout) {
		t.Fatal("private path exposed")
	}
	if _, err := os.Stat(filepath.Join(store, "history-gap")); err != nil {
		t.Fatalf("gap not durable: %v", err)
	}
	if err := os.Remove(filepath.Join(blocker, "block")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	w.snapshot()
	recovered, ok := nextEvent(t, diffs, time.Second)
	if !ok {
		t.Fatal("missing recovered diff")
	}
	payload := recovered.Payload.(events.RunDiffPayload)
	if !payload.HistoryGap || payload.SnapshotError != "" || payload.Tree == "" || payload.ParentTree != first.Payload.(events.RunDiffPayload).Tree {
		t.Fatalf("recovered interval hides gap: %+v", payload)
	}
	if _, err := e.RunPatch(ctx, "run1", PatchRequest{From: payload.ParentTree, To: payload.Tree}); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotHistorySurvivesFormerCountAndAgeLimits(t *testing.T) {
	for _, age := range []time.Duration{0, 30 * 24 * time.Hour} {
		t.Run(age.String(), func(t *testing.T) {
			e := newTestEngine(t, nil)
			seedWorkspace(t, e, serveTransport(t, e), "ws1")
			ctx := t.Context()
			checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "long history", "")
			if err != nil {
				t.Fatal(err)
			}
			store, err := e.snapshotStorePath("run1")
			if err != nil {
				t.Fatal(err)
			}
			if initSnapshotStoreErr := e.initSnapshotStore(ctx, "run1", checkout, store); initSnapshotStoreErr != nil {
				t.Fatal(initSnapshotStoreErr)
			}
			blob, err := e.gitInput(ctx, store, e.gitEnv(), []byte("recorded\n"), "hash-object", "-w", "--stdin")
			if err != nil {
				t.Fatal(err)
			}
			// Batch real Git tree creation to cover the former 1,024-tree
			// boundary without thousands of staging subprocesses.
			var input strings.Builder
			for i := range 1025 {
				fmt.Fprintf(&input, "100644 blob %s\tversion-%d.txt\n\n", strings.TrimSpace(blob), i)
			}
			out, err := e.gitInput(ctx, store, e.gitEnv(), []byte(input.String()), "mktree", "--batch")
			if err != nil {
				t.Fatal(err)
			}
			trees := strings.Fields(out)
			if len(trees) != 1025 {
				t.Fatalf("created %d trees", len(trees))
			}
			var refs strings.Builder
			refs.WriteString("start\n")
			stamp := time.Now().Add(-age).UnixNano()
			for i, tree := range trees {
				fmt.Fprintf(&refs, "update %s%019d-%s %s\n", snapshotHistoryRoot, stamp+int64(i), tree, tree)
			}
			refs.WriteString("prepare\ncommit\n")
			if _, gitInputErr := e.gitInput(ctx, store, e.gitEnv(), []byte(refs.String()), "update-ref", "--stdin"); gitInputErr != nil {
				t.Fatal(gitInputErr)
			}
			if _, writeWatchSnapshotErr := e.writeWatchSnapshot(ctx, "run1", checkout, "", "", publishNothing); writeWatchSnapshotErr != nil {
				t.Fatal(writeWatchSnapshotErr)
			}
			if removeRunCheckoutErr := e.RemoveRunCheckout(ctx, "run1"); removeRunCheckoutErr != nil {
				t.Fatal(removeRunCheckoutErr)
			}
			e, err = New(e.cfg)
			if err != nil {
				t.Fatal(err)
			}
			patch, err := e.RunPatch(ctx, "run1", PatchRequest{From: trees[0], To: trees[len(trees)-1]})
			if err != nil || !strings.Contains(patch.Text, "version-0.txt") || !strings.Contains(patch.Text, "version-1024.txt") {
				t.Fatalf("oldest recorded range after new capture/restart/cleanup: %+v, %v", patch, err)
			}
		})
	}
}

func TestSnapshotHistorySurvivesFormerByteLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("writes more than the former 512 MiB history limit")
	}
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "large history", "")
	if err != nil {
		t.Fatal(err)
	}
	var trees []string
	for range 9 {
		f, createErr := os.Create(filepath.Join(checkout, "recorded.bin"))
		if createErr != nil {
			t.Fatal(createErr)
		}
		// Incompressible, unrelated captures exceed 512 MiB even after
		// repacking; each capture remains below the 128 MiB input limit.
		_, copyErr := io.CopyN(f, rand.Reader, 64<<20)
		closeErr := f.Close()
		if joinErr := errors.Join(copyErr, closeErr); joinErr != nil {
			t.Fatal(joinErr)
		}
		tree, createErr := e.writeSnapshotTreeLocked(ctx, "run1", checkout)
		if createErr != nil {
			t.Fatal(createErr)
		}
		trees = append(trees, tree)
	}
	patch, err := e.RunPatch(ctx, "run1", PatchRequest{From: trees[0], To: trees[len(trees)-1]})
	if err != nil || !strings.Contains(patch.Text, "Binary files") {
		t.Fatalf("oldest range after byte pressure: %+v, %v", patch, err)
	}
}

func TestSnapshotCheckoutCleanupWaitsForReadableHistoryLog(t *testing.T) {
	e := newTestEngine(t, nil)
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "history recovery", "")
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(filepath.Join(checkout, "notes.txt"), []byte("keep until history is durable\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	tree, err := e.writeSnapshotTreeLocked(ctx, "run1", checkout)
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "events.db")
	log, err := events.OpenSQLiteLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.EventLog = log
	if closeErr := log.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if removeRunCheckoutErr := e.RemoveRunCheckout(ctx, "run1"); removeRunCheckoutErr == nil {
		t.Fatal("cleanup ignored an unavailable durable history log")
	}
	if _, statErr := os.Stat(checkout); statErr != nil {
		t.Fatalf("failed history detachment removed the checkout: %v", statErr)
	}
	log, err = events.OpenSQLiteLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	e.cfg.EventLog = log
	if err := e.RemoveRunCheckout(ctx, "run1"); err != nil {
		t.Fatalf("cleanup retry: %v", err)
	}
	if _, err := e.RunPatch(ctx, "run1", PatchRequest{From: tree, To: tree}); err != nil {
		t.Fatalf("retry lost captured history: %v", err)
	}
}
