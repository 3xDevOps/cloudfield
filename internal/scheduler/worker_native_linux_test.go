package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type profileWorker struct {
	WorkerSessions
	launch NativeLaunch
}

func (p *profileWorker) NativeLaunch(domain.RunID, string, int64) (NativeLaunch, error) {
	return p.launch, nil
}

func TestWorkerNativeSession(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	const turns = `{"parentUuid":null,"isSidechain":false,"sessionId":"` + id + `","cwd":"/workspace","uuid":"11111111-1111-4111-8111-111111111111","type":"user","message":{"role":"user","content":"hello"}}
{"parentUuid":"11111111-1111-4111-8111-111111111111","isSidechain":false,"sessionId":"` + id + `","cwd":"/workspace","uuid":"22222222-2222-4222-8222-222222222222","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}
`
	const log = `{"seq":1,"kind":"message","message":{"role":"user","text":"hello"}}` + "\n"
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
			must(f.db.SetRunMode(ctx, i.Run, domain.LaunchACP, true))
			must(f.db.SetRunHarness(ctx, i.Run, f.run.MemberID, "claude", id, false))
			must(f.db.SetRunMode(ctx, i.Run, mode, mode == domain.LaunchACP))
			homes, err := memberhome.New(t.TempDir(), t.TempDir(), nil)
			must(err)
			dir, err := homes.Path(f.run.MemberID)
			must(err)
			file := filepath.Join(dir, ".claude/projects/-workspace", id+".jsonl")
			must(os.MkdirAll(filepath.Dir(file), 0700))
			must(os.WriteFile(file, []byte(turns), 0600))
			pty := &fakePTY{logDir: t.TempDir()}
			items := pty.ItemLogPath(i.Run)
			if mode == domain.LaunchACP {
				must(os.WriteFile(items, []byte(log), 0600))
			}
			worker := &profileWorker{launch: NativeLaunch{Harness: "claude", Guest: "/home/test", Source: dir, CWD: "/workspace", CreateID: i.CreateID, Image: artifact.Digest{1}, UID: os.Getuid(), GID: os.Getgid()}}
			f.s.cfg.Homes, f.s.cfg.WorkerSessions, f.s.cfg.NativeDir, f.s.cfg.PTY = homes, worker, t.TempDir(), pty
			pause := func() {
				c, err := f.db.NextWorkerCall(ctx, f.intent.Run, f.intent.Generation, 0, "pause", f.at)
				must(err)
				must(f.db.AnswerWorkerCall(ctx, c.ID, store.HostOpDone, "", f.at))
			}
			pause()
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
			if got, err := os.ReadFile(file); err != nil || string(got) != turns {
				t.Fatal("restored conversation", err)
			}
			f.intent.ID, f.intent.Worker, f.intent.Generation = "next", "next", gen
			f.frozen.Generation = gen
			f.at = f.at.Add(time.Second)
			f.frozen.At = f.at
			f.vm.saved = false
			pause()
			must(f.Stage(ctx, f.frozen))
			next, err := f.db.WorkerNative(ctx, f.intent, artifact.Digest{})
			must(err)
			if next.Previous != ref.Pin {
				t.Fatal("lost previous selection")
			}
		})
	}
}
