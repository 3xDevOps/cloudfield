package hostlink

import (
	"os"
	"strings"
	"sync"
	"testing"
)

// A join and a link of one machine can show their epochs at the same
// moment. The higher one is what stays written, whichever wrote last.
func TestTheHigherOfTwoEpochsShownAtOnceIsKept(t *testing.T) {
	for i := range 50 {
		dir := t.TempDir()
		if err := sawEpoch(dir, 1); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var both sync.WaitGroup
		for _, epoch := range []int64{2, 3} {
			both.Go(func() {
				<-start
				// The lower one is refused when it comes second.
				if err := sawEpoch(dir, epoch); err != nil && !strings.Contains(err.Error(), "showed epoch 2 and this machine has seen 3") {
					t.Errorf("epoch %d: %v", epoch, err)
				}
			})
		}
		close(start)
		both.Wait()
		if b, err := os.ReadFile(epochPath(dir)); err != nil || string(b) != "3\n" {
			t.Fatalf("round %d: after epochs 2 and 3 at once the machine has %q written, %v", i, b, err)
		}
	}
}
