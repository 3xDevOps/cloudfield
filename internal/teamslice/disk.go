package teamslice

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// DiskCheckInterval is how often a machine compares each VM's disk with
// its limit. A VM can pass its limit by what it writes in one interval.
const DiskCheckInterval = 5 * time.Second

// Account measures what team key holds under dataDir, by the top-level
// entries of its folder. A file counts what it stores, so a VM's disk
// counts what the guest has written and not its capacity. What a removal
// quarantined is no entry: it is kept for its receipt, not held by the
// team. uncounted is true when a tree was too deep or too large to read
// whole, and the sizes are then partial. It reads names and sizes only,
// never a file's content.
func Account(dataDir string, key teamkey.Key) (sizes map[string]int64, uncounted bool, err error) {
	return AccountContext(context.Background(), dataDir, key)
}

// AccountContext is Account with a cancellation deadline for the walk.
func AccountContext(ctx context.Context, dataDir string, key teamkey.Key) (sizes map[string]int64, uncounted bool, err error) {
	if !key.Valid() {
		return nil, false, fmt.Errorf("team slice: team key %q is not valid", key)
	}
	return disk.MeasureStoredTreeContext(ctx, filepath.Join(dataDir, teamsDir), key.String(), quarantineDir)
}

// MaxWriteRate is the most each of writers VMs may write a second so that
// what they all write in one DiskCheckInterval fits reserveBytes.
func MaxWriteRate(reserveBytes, writers int64) int64 {
	return reserveBytes / (int64(DiskCheckInterval/time.Second) * max(writers, 1))
}

// WriteCapProperty is the systemd property that caps a VM unit's writes to
// device at bytesPerSecond.
func WriteCapProperty(device string, bytesPerSecond int64) (string, error) {
	if !strings.HasPrefix(device, "/dev/") || strings.ContainsAny(device, " \t\n\"\\") {
		return "", fmt.Errorf("team slice: write cap: %q is not a device path", device)
	}
	if bytesPerSecond <= 0 {
		return "", fmt.Errorf("team slice: write cap: a rate of %d bytes a second", bytesPerSecond)
	}
	return "IOWriteBandwidthMax=" + device + " " + strconv.FormatInt(bytesPerSecond, 10), nil
}

// DiskKind is what a reclaimable thing on a machine's disk is.
type DiskKind int

const (
	// OwnBytes are the machine's: spares, environment caches, unused
	// images, scratch. No team is charged for them.
	OwnBytes DiskKind = iota
	// CacheCopy is a team's cache copy that no sandbox uses.
	CacheCopy
	// SleepingCacheLayer is the cache layer of a sleeping sandbox.
	SleepingCacheLayer
	// MemoryImage is a saved memory image.
	MemoryImage
	// SleepingSandbox is a sandbox that is not awake.
	SleepingSandbox
)

// DiskItem is one thing a short machine could reclaim. An awake sandbox is
// never one.
type DiskItem struct {
	Team  teamkey.Key
	Kind  DiskKind
	ID    string
	Bytes int64
	// MemberHeldBytes is what the sandbox's member holds of the team's
	// disk: the heaviest member's sandboxes go first.
	MemberHeldBytes int64
	// Receipt says the team's server has confirmed that this sandbox's
	// work is durable elsewhere. Without it a sandbox is never released.
	Receipt bool
}

// TeamDisk is a team's use and protected bytes on the machine.
type TeamDisk struct {
	Key            teamkey.Key
	UsedBytes      int64
	ProtectedBytes int64
}

// DiskStepKind is what one step of the order of loss does.
type DiskStepKind int

const (
	// Reclaim deletes Item, or for a sleeping sandbox releases it.
	Reclaim DiskStepKind = iota
	// PauseWriters pauses the growing writers of Team, which also gets no
	// new sandbox here: it has nothing left to reclaim.
	PauseWriters
	// OverOwnReserve means no team is above its protected bytes, so the
	// machine is short by its own doing: alert, stop placing, drain.
	OverOwnReserve
)

// DiskStep is one step of the order of loss.
type DiskStep struct {
	Kind DiskStepKind
	Item DiskItem
	Team teamkey.Key
}

// DiskOrder is the order in which a machine short of disk gives bytes
// back, first to last, from one reading. The caller takes steps until the
// machine is no longer short.
//
// The machine's own bytes go first. Then only teams above their protected
// bytes give, the one furthest above first, and each only until what it
// would still hold, by the sizes of this reading, is at its protected
// bytes or under. Nothing of a team inside its protected bytes is ever a
// step, and no sandbox goes without a receipt. A team's writers are paused
// only when it is still above with nothing left to give.
//
// The order holds for the reading it was drawn from. Once a step is
// carried out, or a team's sandboxes or protected bytes change, the caller
// reads again: a released sandbox takes its protected bytes with it.
func DiskOrder(items []DiskItem, teams []TeamDisk) []DiskStep {
	var steps []DiskStep
	for _, it := range items {
		if it.Kind == OwnBytes {
			steps = append(steps, DiskStep{Kind: Reclaim, Item: it})
		}
	}
	var above []TeamDisk
	for _, t := range teams {
		if t.UsedBytes > max(t.ProtectedBytes, 0) {
			above = append(above, t)
		}
	}
	if len(above) == 0 {
		return append(steps, DiskStep{Kind: OverOwnReserve})
	}
	slices.SortStableFunc(above, func(a, b TeamDisk) int {
		pa, pb := max(a.ProtectedBytes, 0), max(b.ProtectedBytes, 0)
		return cmp.Or(compareRatio(b.UsedBytes, pb, a.UsedBytes, pa), cmp.Compare(a.Key, b.Key))
	})
	for _, t := range above {
		var own []DiskItem
		for _, it := range items {
			if it.Team == t.Key && it.Kind != OwnBytes && (it.Kind != SleepingSandbox || it.Receipt) {
				own = append(own, it)
			}
		}
		slices.SortStableFunc(own, func(a, b DiskItem) int {
			if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
				return c
			}
			if a.Kind != SleepingSandbox {
				return 0
			}
			return cmp.Or(cmp.Compare(b.MemberHeldBytes, a.MemberHeldBytes), cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.ID, b.ID))
		})
		// left is what the team still holds once the steps so far are
		// taken. At its protected bytes or under, it gives nothing more.
		left, protected := t.UsedBytes, max(t.ProtectedBytes, 0)
		for _, it := range own {
			if left <= protected {
				break
			}
			steps = append(steps, DiskStep{Kind: Reclaim, Item: it, Team: t.Key})
			left -= min(max(it.Bytes, 0), left)
		}
		if left > protected {
			steps = append(steps, DiskStep{Kind: PauseWriters, Team: t.Key})
		}
	}
	return steps
}

// compareRatio compares a/b with c/d for non-negative values, where a
// zero divisor is the largest ratio.
func compareRatio(a, b, c, d int64) int {
	switch {
	case b == 0 && d == 0:
		return cmp.Compare(a, c)
	case b == 0:
		return 1
	case d == 0:
		return -1
	}
	return cmp.Compare(float64(a)/float64(b), float64(c)/float64(d))
}
