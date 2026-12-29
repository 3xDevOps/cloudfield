package helper

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// watched waits until the server's watch of the checkout is open.
func (p *gitPair) watched(t *testing.T) {
	t.Helper()
	waitUntil(t, "the server's watch of the checkout", func() bool {
		p.git.mu.Lock()
		defer p.git.mu.Unlock()
		return p.git.watches[string(testRun)] != nil
	})
}

// A message's SnapshotNow has the guest snapshot a change its watch saw, and
// the server record it, before the message's event goes out.
func TestSnapshotNowInAVMRecordsChangesBeforeAMessage(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	p.stop()
	p.quiet = time.Minute
	p.serve(t, nil, []guest.CheckoutMount{{Key: string(testRun), Target: p.checkout}})
	if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
		t.Fatal(err)
	}
	p.watched(t)
	written := time.Now()
	if err := os.WriteFile(filepath.Join(p.checkout, "before.txt"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the guest's watch to see before.txt", func() bool {
		changed, _ := p.git.engine.LastFileChange(testRun)
		return !changed.Before(written)
	})
	p.host.SnapshotNow(ctx, testRun)
	steer, err := p.bus.Publish(ctx, events.Event{WorkspaceID: testWorkspace, RunID: testRun,
		Payload: events.TimelinePayload{Kind: events.TimelineSteer, Message: "go on"}})
	if err != nil {
		t.Fatal(err)
	}
	for timeout := time.After(5 * time.Second); ; {
		select {
		case ev := <-p.diffs:
			if hasFile("before.txt")(ev.Payload.(events.RunDiffPayload)) {
				if ev.Seq > steer.Seq {
					t.Errorf("before.txt was recorded at seq %d, after the message at seq %d", ev.Seq, steer.Seq)
				}
				return
			}
		case <-timeout:
			t.Fatal("no run.diff holding before.txt came within 5 seconds of the message")
		}
	}
}

// oldGit answers SnapshotNow as a helper from before the call does.
type failingGit struct {
	*gitService
	err error
}

func (g failingGit) SnapshotNow(context.Context, *guestpb.SnapshotNowRequest) (*guestpb.SnapshotNowReply, error) {
	return nil, g.err
}

// warnings keeps the messages logged at Warn and above.
type warnings struct {
	mu   sync.Mutex
	msgs []string
}

func (w *warnings) Enabled(_ context.Context, level slog.Level) bool { return level >= slog.LevelWarn }

func (w *warnings) Handle(_ context.Context, r slog.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, r.Message)
	return nil
}

func (w *warnings) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnings) WithGroup(string) slog.Handler      { return w }

// A message to a VM that runs a helper from before SnapshotNow, answers
// with an error, or does not run, goes on at once and logs nothing: the VM
// writes an error's text.
func TestSnapshotNowInAVMThatTakesNoneGoesOnQuietly(t *testing.T) {
	for name, failure := range map[string]error{
		"an older helper":        status.Error(codes.Unimplemented, "method SnapshotNow not implemented"),
		"a VM that fails":        status.Error(codes.Internal, strings.Repeat("x", 1<<20)),
		"a VM that does not run": nil,
	} {
		t.Run(name, func(t *testing.T) {
			var server func(*gitService) guestpb.GitServer
			if failure != nil {
				server = func(real *gitService) guestpb.GitServer { return failingGit{real, failure} }
			}
			p := newGitPair(t, server)
			ctx := testContext(t)
			if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
				t.Fatal(err)
			}
			p.watched(t)
			p.down.Store(failure == nil)
			logged := &warnings{}
			previous := slog.Default()
			slog.SetDefault(slog.New(logged))
			start := time.Now()
			p.host.SnapshotNow(ctx, testRun)
			took := time.Since(start)
			slog.SetDefault(previous)
			logged.mu.Lock()
			defer logged.mu.Unlock()
			if took > time.Second || len(logged.msgs) > 0 {
				t.Fatalf("SnapshotNow took %s and logged %d messages", took, len(logged.msgs))
			}
		})
	}
}
