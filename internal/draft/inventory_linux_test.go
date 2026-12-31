package draft

import (
	"errors"
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInventoryAccounting(t *testing.T) {
	s := sealedFixture(Owner{"cluster", "team", "member"}, limit-1)
	const end int64 = 32_000_000_009
	ranges, err := fileRanges(end, func(off int64, kind int) (int64, error) {
		switch kind {
		case unix.SEEK_DATA:
			if off < 5 {
				return off, nil
			}
			if off < 10 {
				return 10, nil
			}
			if off < end-5 {
				return off, nil
			}
			return -1, unix.ENXIO
		case unix.SEEK_HOLE:
			if off < 5 {
				return 5, nil
			}
			if off >= 10 && off < end-5 {
				return end - 5, nil
			}
			return off, nil
		}
		return -1, unix.EINVAL
	})
	if err != nil {
		t.Fatal(err)
	}
	tool := s.Files[1]
	tool.Size, tool.Ranges, tool.Links = end, ranges, 2
	alias := tool
	alias.Path = "bin/tool"
	inv := Inventory{RootMount: s.RootMount, Files: []SealedFile{s.Files[0], tool, alias}}
	got, err := inv.finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Files = got.Files
	pin := Result{Version: 1, Owner: s.Owner, Status: "pinned", Draft: s.Draft, Generation: 1, Digest: s.Digest, Total: 32_000_000_000}
	if err := ValidateImport(pin, s); err != nil {
		t.Fatal(err)
	}
	inv.Files[0].Size = 2
	inv.Files[0].Ranges = []FileRange{{0, 2, "data"}}
	for _, name := range []string{"size", "walk", "mount", "links", "coverage", "overflow"} {
		t.Run(name, func(t *testing.T) {
			candidate := Inventory{RootMount: inv.RootMount, Files: append([]SealedFile(nil), inv.Files...)}
			var walkErr error
			switch name {
			case "walk":
				walkErr = unix.EIO
			case "mount":
				candidate.Files[2].Mount++
			case "links":
				candidate.Files = candidate.Files[:2]
			case "coverage":
				candidate.Files[0].Size++
			case "overflow":
				candidate.Files[0].Size = math.MaxInt64
				candidate.Files[0].Ranges = []FileRange{{0, math.MaxInt64, "data"}}
			}
			result, err := candidate.finish(walkErr)
			if err == nil || result.RootMount != 0 || result.Files != nil {
				t.Fatal(result, err)
			}
			var over *inventoryOversizeError
			if name == "size" {
				if !errors.As(err, &over) || over.Total != limit+1 ||
					!errors.Is(err, errOversize) || err.Error() != errOversize.Error() {
					t.Fatalf("oversize rejection: %v (%#v)", err, over)
				}
				seal := s.Seal
				seal.Files = nil
				_, boundErr := seal.Collected(result, err)
				var rejected *snapshotRejection
				if !errors.As(boundErr, &rejected) || rejected.total != limit+1 || rejected.owner != seal.Owner ||
					rejected.draft != seal.Draft || rejected.generation != seal.Generation {
					t.Fatal(boundErr)
				}
				seal.RootMount++
				if _, changed := seal.Collected(result, err); errors.As(changed, &rejected) || changed == nil {
					t.Fatal(changed)
				}
				return
			}
			if errors.As(err, &over) || errors.Is(err, errOversize) {
				t.Fatal(err)
			}
		})
	}
}

func TestInventorySeek(t *testing.T) {
	for _, seek := range []func(int64, int) (int64, error){
		func(int64, int) (int64, error) { return -1, unix.EINVAL },
		func(off int64, _ int) (int64, error) { return off, nil },
		func(off int64, kind int) (int64, error) {
			if kind == unix.SEEK_HOLE {
				return 3, nil
			}
			return off, nil
		},
		func(off int64, kind int) (int64, error) {
			if off > 0 {
				return -1, unix.EIO
			}
			if kind == unix.SEEK_HOLE {
				return 1, nil
			}
			return off, nil
		},
	} {
		if ranges, err := fileRanges(2, seek); err == nil || ranges != nil {
			t.Fatal(ranges, err)
		}
	}
}
