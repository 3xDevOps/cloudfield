package vmimage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const packedRef = "cloudfield/saved:1"

// packedDisk saves a sparse disk with a little data in s, packs it, and
// returns what it holds, its description and its packed bytes.
func packedDisk(t *testing.T, s *Store) (raw []byte, packed PackedBase, body []byte) {
	t.Helper()
	raw = make([]byte, 5*packBlock+4096)
	copy(raw[packBlock+100:], bytes.Repeat([]byte("saved "), 2000))
	raw[len(raw)-1] = 1
	path := filepath.Join(s.tmpDir(), "root")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	base := Base{Config: ImageConfig{User: "1000:1000", Env: []string{"A=b"}}}
	if _, err := s.SaveBase(t.Context(), Disk{Path: path, Format: FormatRaw}, base, packedRef, map[string]string{"k": "v"}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "packed")
	packed, err := s.PackBase(t.Context(), packedRef, dst)
	if err != nil {
		t.Fatal(err)
	}
	if body, err = os.ReadFile(dst); err != nil {
		t.Fatal(err)
	}
	return raw, packed, body
}

func TestAPackedBaseUnpacksAsItWasOnAnotherStore(t *testing.T) {
	raw, packed, body := packedDisk(t, openStore(t, nil))
	if packed.Size != int64(len(raw)) || packed.DataSize != packBlock+4096 || packed.PackedSize != int64(len(body)) {
		t.Fatalf("packed = %+v, want %d bytes, %d of data, %d packed", packed, len(raw), packBlock+4096, len(body))
	}
	to := openStore(t, nil)
	if err := to.UnpackBase(t.Context(), packed, "cloudfield/saved:here", bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	base, err := to.LookupBase("cloudfield/saved:here")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(base.Path)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("the unpacked disk differs from the saved one (%v)", err)
	}
	if base.Config.User != "1000:1000" || !maps.Equal(base.Config.Labels, map[string]string{"k": "v"}) {
		t.Errorf("config = %+v", base.Config)
	}
	info, err := os.Stat(base.Path)
	if err != nil {
		t.Fatal(err)
	}
	if on := info.Sys().(*syscall.Stat_t).Blocks * 512; on > packed.DataSize+packBlock {
		t.Errorf("the unpacked disk takes %d bytes for %d of data", on, packed.DataSize)
	}
	// Held already, it is tagged and nothing is read.
	if err = to.UnpackBase(t.Context(), packed, "cloudfield/saved:again", unread{t}); err != nil {
		t.Fatal(err)
	}
	if again, lookErr := to.LookupBase("cloudfield/saved:again"); lookErr != nil || again.ID != base.ID {
		t.Errorf("the second tag = %v, %v, want %s", again.ID, lookErr, base.ID)
	}
}

type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("a disk that is held was read again")
	return 0, io.EOF
}

func TestAPackedBaseThatIsNotTheListedOneIsNotStored(t *testing.T) {
	_, packed, body := packedDisk(t, openStore(t, nil))
	for name, tc := range map[string]struct {
		change func(*PackedBase)
		body   []byte
		want   string
	}{
		"another digest": {func(p *PackedBase) { p.Digest = strings.Repeat("ab", 32) }, body, "its SHA-256 is"},
		"a longer disk":  {func(p *PackedBase) { p.Size -= 4096 }, body, "larger than"},
		"a shorter disk": {func(p *PackedBase) { p.Size += 4096 }, body, "it ends after"},
		"more data":      {func(p *PackedBase) { p.DataSize = packBlock }, body, "more than the 65536 bytes of data"},
		"a cut stream":   {func(*PackedBase) {}, body[:len(body)/2], ""},
		"no digest":      {func(p *PackedBase) { p.Digest = "../../etc" }, body, "is not a SHA-256"},
		"upper case":     {func(p *PackedBase) { p.Digest = strings.ToUpper(p.Digest) }, body, "is not a SHA-256"},
		"too large":      {func(p *PackedBase) { p.Size = rootSize + 1 }, body, "has a disk of"},
	} {
		t.Run(name, func(t *testing.T) {
			s, listed := openStore(t, nil), packed
			tc.change(&listed)
			err := s.UnpackBase(t.Context(), listed, packedRef, bytes.NewReader(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("UnpackBase = %v, want an error with %q", err, tc.want)
			}
			if _, err = s.LookupBase(packedRef); !errors.Is(err, runtime.ErrNotFound) {
				t.Errorf("its tag = %v, want none", err)
			}
			for _, dir := range []string{s.basesDir(), s.tmpDir()} {
				if left, readErr := os.ReadDir(dir); readErr != nil || len(left) > 0 {
					t.Errorf("%s holds %v (%v), want nothing", dir, left, readErr)
				}
			}
		})
	}
}

func TestPackingLeavesTheRoomSessionsNeed(t *testing.T) {
	s, free := bandStore(t)
	free.Store(100 << 30)
	_, packed, body := packedDisk(t, s)
	free.Store(19 << 30)
	var short *disk.Shortage
	dst := filepath.Join(t.TempDir(), "packed")
	if _, err := s.PackBase(t.Context(), packedRef, dst); !errors.As(err, &short) {
		t.Errorf("PackBase without room = %v, want the ledger's refusal", err)
	}
	if left, _ := filepath.Glob(dst + "*"); len(left) > 0 {
		t.Errorf("a refused pack left %v", left)
	}
	to, room := bandStore(t)
	room.Store(19 << 30)
	if err := to.UnpackBase(t.Context(), packed, packedRef, bytes.NewReader(body)); !errors.As(err, &short) {
		t.Errorf("UnpackBase without room = %v, want the ledger's refusal", err)
	}
}

func TestACancelledPackLeavesNothing(t *testing.T) {
	s := openStore(t, nil)
	packedDisk(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dst := filepath.Join(t.TempDir(), "packed")
	if _, err := s.PackBase(ctx, packedRef, dst); !errors.Is(err, context.Canceled) {
		t.Errorf("PackBase = %v, want it cancelled", err)
	}
	if left, _ := filepath.Glob(dst + "*"); len(left) > 0 {
		t.Errorf("a cancelled pack left %v", left)
	}
}

func TestAnUnpackedDiskThatGetsNoNameIsNotLeft(t *testing.T) {
	_, packed, body := packedDisk(t, openStore(t, nil))
	s := openStore(t, nil)
	if err := os.Mkdir(s.tagsPath()+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.UnpackBase(t.Context(), packed, packedRef, bytes.NewReader(body)); err == nil {
		t.Fatal("a disk that got no name was stored")
	}
	if n, err := SavedBases(s.dir); err != nil || n != 0 {
		t.Errorf("%d disks are left (%v), want none", n, err)
	}
}
