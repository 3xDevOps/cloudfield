//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A Docker session's sandbox is measured on real Docker the way its disk
// limit reads it: the daemon's size of its writable layer, which holds the
// user the server added to the image, and the blocks of its /tmp and its
// checkout, by session. The server's own gauge reads every five minutes; one
// built the same way reads at once.
func TestIntegrationDockerSessionDisk(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	env := startEnhancedServer(ctx, t)
	defer env.stop(t)
	var launched protocol.RunResult
	env.call(t, protocol.MethodRunLaunch, protocol.RunLaunchParams{
		WorkspaceID: string(env.ws.ID), Harness: "fake", Mode: string(domain.LaunchACP),
		Task: acpmock.PromptRun + "head -c 33554432 /dev/urandom > /tmp/scratch.bin && head -c 8388608 /dev/urandom > /workspace/work.bin && sync",
	}, &launched)
	id := domain.RunID(launched.Run.ID)
	waitTurns(ctx, t, env.srv, id, 1)

	gauge := newStorageGauge(Deps{DataDir: env.data, Spares: env.srv.db.WithSpares(), Runs: env.srv.sched, Runtime: env.srv.rt})
	disks, _, err := gauge.sessionDisks(ctx)
	for ; err == nil && disks == nil; disks, _, err = gauge.sessionDisks(ctx) {
		select {
		case <-ctx.Done():
			t.Fatal("the gauge never finished its first reading")
		case <-time.After(200 * time.Millisecond):
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	parts := disks[id]
	t.Logf("the session's sandbox takes %+v", parts)
	if parts.Root <= 0 {
		t.Errorf("the writable layer is %d bytes, want the daemon's size of the session's container", parts.Root)
	}
	// Above what was written: the checkout's own files and git's, and what
	// the server keeps in /tmp.
	for _, c := range []struct {
		part              string
		got, wrote, above int64
	}{
		{"/tmp", parts.Data, 32 << 20, 256 << 20},
		{"checkout", parts.Checkouts, 8 << 20, 256 << 20},
	} {
		if c.got < c.wrote || c.got > c.wrote+c.above {
			t.Errorf("the %s part is %d bytes for %d written, want at most %d more", c.part, c.got, c.wrote, c.above)
		}
	}
	env.closeRun(ctx, t, string(id))
}
