package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type profileWorker struct {
	fakeWorkerSessions
	launch NativeLaunch
}

func (p *profileWorker) NativeLaunch(domain.RunID, string, int64) (NativeLaunch, error) {
	return p.launch, nil
}

const workerNativeID = "00000000-0000-4000-8000-000000000001"
const workerNativeTurns = `{"parentUuid":null,"isSidechain":false,"sessionId":"` + workerNativeID + `","cwd":"/workspace","uuid":"11111111-1111-4111-8111-111111111111","type":"user","message":{"role":"user","content":"hello"}}
{"parentUuid":"11111111-1111-4111-8111-111111111111","isSidechain":false,"sessionId":"` + workerNativeID + `","cwd":"/workspace","uuid":"22222222-2222-4222-8222-222222222222","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}
`
const workerNativeLog = `{"seq":1,"kind":"message","message":{"role":"user","text":"hello"}}` + "\n"

func (f *workerCaptureFixture) nativeSession(t *testing.T, mode domain.LaunchMode, worker *profileWorker) string {
	t.Helper()
	ctx, i := t.Context(), f.intent
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.db.SetRunMode(ctx, i.Run, domain.LaunchACP, true))
	must(f.db.SetRunHarness(ctx, i.Run, f.run.MemberID, "claude", workerNativeID, false))
	must(f.db.SetRunMode(ctx, i.Run, mode, mode == domain.LaunchACP))
	homes, err := memberhome.New(t.TempDir(), t.TempDir(), nil)
	must(err)
	dir, err := homes.Path(f.run.MemberID)
	must(err)
	file := filepath.Join(dir, ".claude/projects/-workspace", workerNativeID+".jsonl")
	must(os.MkdirAll(filepath.Dir(file), 0700))
	must(os.WriteFile(file, []byte(workerNativeTurns), 0600))
	pty := &fakePTY{logDir: t.TempDir()}
	items := pty.ItemLogPath(i.Run)
	if mode == domain.LaunchACP {
		must(os.WriteFile(items, []byte(workerNativeLog), 0600))
	}
	worker.launch = NativeLaunch{Harness: "claude", Guest: "/home/test", Source: dir, CWD: "/workspace", CreateID: i.CreateID, Image: artifact.Digest{1}, UID: os.Getuid(), GID: os.Getgid()}
	f.s.cfg.Homes, f.s.cfg.NativeDir, f.s.cfg.PTY = homes, t.TempDir(), pty
	f.pauseNative(t)
	return file
}

func (f *workerCaptureFixture) pauseNative(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	c, err := f.db.NextWorkerCall(ctx, f.intent.Run, f.intent.Generation, 0, "pause", f.at)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.AnswerWorkerCall(ctx, c.ID, store.HostOpDone, "", f.at); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerNativeSession(t *testing.T) {
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchACP} {
		t.Run(string(mode), func(t *testing.T) {
			ctx, f := t.Context(), newWorkerCapture(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			i := f.intent
			worker := &profileWorker{}
			f.s.cfg.WorkerSessions = worker
			file := f.nativeSession(t, mode, worker)
			items := f.s.cfg.PTY.ItemLogPath(i.Run)
			const id, log = workerNativeID, workerNativeLog
			var err error
			must(f.Stage(ctx, f.frozen))
			op, point, park := f.stop(t)
			worker.launch.CWD = "/other"
			if _, err = f.Approve(ctx, op, point, park); err == nil {
				t.Fatal("approved another working directory")
			}
			worker.launch.CWD = "/workspace"
			digest, err := f.Approve(ctx, op, point, park)
			must(err)
			f.reopen(t)
			f.s.cfg.StatePoints = f.db
			ref, err := f.db.WorkerNative(ctx, i, digest)
			must(err)
			if ref.Scope.NativeID != id || ref.Scope.Attempt != 4 || ref.Pin == (artifact.Digest{}) {
				t.Fatal("native decision")
			}
			must(f.db.SetRunAgentSession(ctx, i.Run, "other"))
			if _, err = f.Approve(ctx, op, point, park); err == nil {
				t.Fatal("approved a new conversation")
			}
			must(f.db.SetRunAgentSession(ctx, i.Run, id))
			if mode == domain.LaunchACP {
				must(os.WriteFile(items, []byte(strings.ReplaceAll(log, "hello", "other")), 0600))
				if err = f.s.CheckWorkerNative(ctx, i, point, digest); err == nil {
					t.Fatal("changed log")
				}
				must(os.WriteFile(items, []byte(log), 0600))
			}
			must(f.s.CheckWorkerNative(ctx, i, point, digest))
			src := store.WorkerReturn{Generation: i.Generation, Worker: i.Worker, Operation: i.ID, Wake: i.Wake, Digest: digest}
			must(f.db.UnplaceReleasedRun(ctx, i.Run, src, f.at))
			must(confirmTimedWorker(ctx, f.db, i, src))
			if mode == domain.LaunchTUI {
				_, err = f.db.SetRunAccount(ctx, i.Run, domain.Account{Member: f.run.MemberID, Login: "other"}, false, store.RunAccountManualReason, f.at)
				must(err)
			}
			gen, err := f.db.ReserveWorkerGeneration(ctx, i.Run, i.Generation, f.at)
			must(err)
			must(f.db.PlaceRunOnWorker(ctx, i.Run, gen, "next", f.at))
			must(os.Remove(file))
			worker.launch.Image[0]++
			if err = f.s.ResumeWorkerNative(ctx, i.Run, "next", gen); err == nil {
				t.Fatal("booted another image")
			}
			worker.launch.Image[0]--
			must(f.s.ResumeWorkerNative(ctx, i.Run, "next", gen))
			if got, readErr := os.ReadFile(file); readErr != nil || string(got) != workerNativeTurns {
				t.Fatal("restored conversation", readErr)
			}
			f.intent.ID, f.intent.Worker, f.intent.Generation = "next", "next", gen
			f.frozen.Generation = gen
			f.at = f.at.Add(time.Second)
			f.frozen.At = f.at
			f.vm.saved = false
			f.pauseNative(t)
			must(f.Stage(ctx, f.frozen))
			next, err := f.db.WorkerNative(ctx, f.intent, artifact.Digest{})
			must(err)
			if next.Previous != ref.Pin {
				t.Fatal("lost previous selection")
			}

			profiles := native.Profiles{Dir: filepath.Join(f.s.cfg.NativeDir, string(i.Run))}
			interrupted, err := os.MkdirTemp(profiles.Dir, ".profile-")
			must(err)
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if err = f.pruneNative(canceled, f.db); !errors.Is(err, context.Canceled) {
				t.Fatalf("cleanup without a selection: %v", err)
			}
			_, err = os.Stat(interrupted)
			must(err)
			checkPair := func(current native.Ref) {
				t.Helper()
				must(profiles.Verify(ctx, ref))
				must(profiles.Verify(ctx, current))
				entries, readErr := os.ReadDir(profiles.Dir)
				must(readErr)
				if len(entries) != 2 {
					t.Fatalf("kept %d profiles, want only the candidate and previous decision", len(entries))
				}
			}
			worker.launch.Image[0]++
			if err = f.Stage(ctx, f.frozen); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("replaced the staged profile on replay: %v", err)
			}
			checkPair(next)
			f.at = f.at.Add(time.Second)
			f.frozen.At = f.at
			must(f.Stage(ctx, f.frozen))
			replacement, err := f.db.WorkerNative(ctx, f.intent, artifact.Digest{})
			must(err)
			if replacement.Pin == next.Pin || replacement.Previous != ref.Pin {
				t.Fatal("wrong profile after refreshing the frozen capture")
			}
			checkPair(replacement)
		})
	}
}

func TestDeleteRunRemovesNativeProfiles(t *testing.T) {
	data := t.TempDir()
	e := newTestEnv(t, func(cfg *Config) { cfg.DataDir = data })
	run := createStatusRun(t, e, domain.RunFailed)
	root := filepath.Join(data, "native")
	owned := filepath.Join(root, string(run.ID))
	other := filepath.Join(root, "run-other")
	for _, dir := range []string{owned, other} {
		pin := filepath.Join(dir, strings.Repeat("1", 64))
		if err := os.MkdirAll(pin, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pin, "items.jsonl"), []byte("history"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(other, filepath.Join(owned, ".resume-1")); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.DeleteRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(owned); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted session's profiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, strings.Repeat("1", 64), "items.jsonl")); err != nil {
		t.Fatal(err)
	}
}
