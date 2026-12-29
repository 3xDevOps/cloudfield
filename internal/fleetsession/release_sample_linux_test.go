package fleetsession

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck/checktest"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func TestTeamReserveThroughRelease(t *testing.T) {
	for _, mode := range []string{"denial", "withdrawal"} {
		t.Run(mode, func(t *testing.T) {
			r := newReleasing(t)
			root, err := filepath.Abs(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			groups := map[string]string{}
			for team, current := range map[string]string{teamA: "1024", teamB: "4096"} {
				if err := r.limit(r.s, team, 1); err != nil {
					t.Fatal(err)
				}
				dir, err := teamslice.Path(root, teamkey.Key(team))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for name, value := range map[string]string{
					"cpu.stat":       "usage_usec 10\nuser_usec 1\n",
					"memory.current": current + "\n",
					"memory.stat":    "active_file 0\ninactive_file 0\n",
				} {
					if err = os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				groups[team+"-"+releaseRun] = dir
			}
			r.machine.removed = func(key string) {
				dir, ok := groups[key]
				if !ok {
					t.Errorf("unexpected removal %q", key)
					return
				}
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			}

			// An absent store stops the disk reader before it walks the backing filesystem.
			store := filepath.Join(root, "absent")
			read := workersample.ReserveOf(root, r.dir, store)
			sample := func(want uint64, teams ...teamkey.Key) {
				t.Helper()
				got := r.s.SampleTeams()
				if !slices.Equal(got, teams) {
					t.Fatalf("sample teams = %v, want %v", got, teams)
				}
				use, err := read(t.Context(), got, nil)
				var pathErr *os.PathError
				if !errors.As(err, &pathErr) || pathErr.Path != store || !errors.Is(err, os.ErrNotExist) || use.DiskBytes != nil || use.CPUUsec == nil {
					t.Fatalf("reserve = %+v, %v, want only store unavailable", use, err)
				}
				if use.MemoryBytes == nil {
					t.Fatal("missing reserve memory")
				}
				if *use.MemoryBytes != want {
					t.Fatalf("reserve memory for %v = %v, want %d", got, *use.MemoryBytes, want)
				}
				if !r.holds(teamB) || !r.records(teamB, 2) {
					t.Fatal("missing second team's VM or record")
				}
			}
			sample(0, teamA, teamB)
			deny := func(seq uint64) {
				t.Helper()
				list := checktest.Sign(r.identity, signed.DenyList, workercheck.DenyList{
					Version: 1, Operator: testOperator, CellID: testCell, Seq: seq, IssuedAt: signed.At(r.now),
					Controllers: []string{}, Workers: []string{}, Teams: []string{teamA},
				})
				if err := r.handDenyList(r.s, testCell, list, r.identity); err != nil {
					t.Fatal(err)
				}
			}
			ctx := r.ctx
			if mode == "denial" {
				deny(1)
				if _, _, err := r.connect(r.s, teamA, 3, firstOfA); err == nil {
					t.Fatal("connected to denied team")
				}
				sample(1024, teamB)
				if err := r.deny(r.s, 2); err != nil {
					t.Fatal(err)
				}
				sample(0, teamA, teamB)
				ctx, _ = r.on(teamA, firstOfA)
			} else {
				if err := r.order(r.s, teamA, workercheck.ActionWithdraw, 3, 2); err != nil {
					t.Fatal(err)
				}
				sample(1024, teamB)
			}
			if !r.holds(teamA) || !r.records(teamA, 2) {
				t.Fatal("missing retained VM or record")
			}
			if got, err := r.service.Release(ctx, r.op); err != nil || got != confirmationOf(t, r.op) {
				t.Fatalf("Release = %+v, %v", got, err)
			}
			if r.holds(teamA) || r.records(teamA, 2) {
				t.Fatal("released VM or record remains")
			}
			if mode == "denial" {
				deny(3)
			}
			sample(0, teamB)
			if _, err := os.Stat(groups[teamB+"-"+releaseRun]); err != nil {
				t.Fatal(err)
			}
		})
	}
}
