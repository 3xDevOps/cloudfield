package scheduler

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// A burst of launches on a host at the memory floor, whose memory is held by
// sessions asleep in memory, is admitted whole: each launch counts the room
// the saves before it freed and what the launches admitted before it have
// yet to take. It saves only the sessions asleep longest, and only as many
// as the burst needs: never an idle session that is awake, nor a working
// one.
func TestABurstOfLaunchesAtTheMemoryFloorIsAdmittedOnTheSavesItNeeds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		launches int
		// Two saves reach twice the floor plus a start, where 8 starts
		// fit, and two more that plus what those 8 have yet to take.
		saved []int
	}{{8, []int{0, 1}}, {12, []int{0, 1, 2, 3}}} {
		t.Run(fmt.Sprint(tc.launches), func(t *testing.T) {
			t.Parallel()
			e, hr := newHaltEnv(t, time.Hour)
			var halted []runtime.ID
			for range 6 {
				cid := e.launchVM(t, hr.memoryRuntime, "say pong", 2<<30)
				e.sleepRun(t, e.runOf(t, cid))
				halted = append(halted, cid)
			}
			idle := e.launchVM(t, hr.memoryRuntime, "say pong", 2<<30)
			working := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 2<<30)

			// 100 MiB above the floor: no launch fits.
			hr.setAvailable(testFloor + 100<<20)
			var wg sync.WaitGroup
			errs := make([]error, tc.launches)
			releases := make([]func(), tc.launches)
			for i := range tc.launches {
				wg.Go(func() { releases[i], errs[i] = e.sched.reserveLaunch(t.Context(), "", false, nil) })
			}
			wg.Wait()
			refused := 0
			for i, err := range errs {
				if err != nil {
					refused++
					t.Logf("launch %d was refused: %v", i, err)
					continue
				}
				releases[i]()
			}
			var saved []int
			for i, cid := range halted {
				if hr.isSaved(cid) {
					saved = append(saved, i)
				}
			}
			if refused > 0 || !slices.Equal(saved, tc.saved) || hr.isSaved(idle) || hr.isSaved(working) {
				t.Fatalf("of %d launches at once %d were admitted and %d refused; the burst saved the sessions asleep %v, the idle one %v and the working one %v; want all admitted on the saves of %v only",
					tc.launches, tc.launches-refused, refused, saved, hr.isSaved(idle), hr.isSaved(working), tc.saved)
			}
		})
	}
}
