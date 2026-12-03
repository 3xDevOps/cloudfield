package vm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// savedState writes into dir the state.json Cloud Hypervisor v55.0 saves
// for a guest with ramMiB of memory: below 3 GiB one range, above it a
// second one that starts at 4 GiB.
func savedState(t *testing.T, dir string, ramMiB uint64) []ramRange {
	t.Helper()
	low := min(ramMiB<<20, 3<<30)
	want := []ramRange{{0, low, 0}}
	table := fmt.Sprintf(`{"gpa":0,"length":%d}`, low)
	if high := ramMiB<<20 - low; high > 0 {
		want = append(want, ramRange{4 << 30, high, low})
		table += fmt.Sprintf(`,{"gpa":4294967296,"length":%d}`, high)
	}
	memory := `{"memory_ranges":{"data":[` + table + `]},"guest_ram_mappings":[],"boot_ram":0}`
	state := fmt.Sprintf(`{"snapshots":{"cpu-manager":{"snapshots":{},"snapshot_data":{"state":"{}"}},"memory-manager":{"snapshots":{},"snapshot_data":{"state":%q}}},"snapshot_data":{"state":"{}"}}`, memory)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	return want
}

// dataPages is the offsets of the pages of f, among at, that hold data.
func dataPages(t *testing.T, f *os.File, at []int64) []int64 {
	t.Helper()
	var data []int64
	for _, offset := range at {
		if next, err := unix.Seek(int(f.Fd()), offset, unix.SEEK_DATA); err == nil && next == offset {
			data = append(data, offset)
		}
	}
	return data
}

func TestFreeFramesArePunchedAtTheirOffsetInTheMemoryFile(t *testing.T) {
	for _, ramMiB := range []uint64{2544, 3072, 8880} {
		t.Run(fmt.Sprint(ramMiB), func(t *testing.T) {
			dir := t.TempDir()
			want := savedState(t, dir, ramMiB)
			ranges, err := savedRanges(dir)
			if err != nil || !slices.Equal(ranges, want) {
				t.Fatalf("saved ranges = %+v, %v; want %+v", ranges, err, want)
			}
			f, err := os.Create(filepath.Join(dir, memoryFile))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			size := int64(ramMiB << 20)
			if err = f.Truncate(size); err != nil {
				t.Fatal(err)
			}
			last := ranges[len(ranges)-1]
			frames := (last.gpa + last.length) / frameSize
			free := make([]byte, (frames+7)/8)
			var listed, kept []int64
			// The first and last frame of every range are listed free; the
			// frame after the first and the one before the last are in use.
			for _, r := range ranges {
				first, end := r.gpa/frameSize, (r.gpa+r.length)/frameSize
				for _, frame := range []uint64{first, end - 1} {
					free[frame/8] |= 1 << (frame % 8)
					listed = append(listed, int64(r.offset+frame*frameSize-r.gpa))
				}
				for _, frame := range []uint64{first + 1, end - 2} {
					kept = append(kept, int64(r.offset+frame*frameSize-r.gpa))
				}
			}
			// Frames between the ranges are no part of the file.
			for frame := uint64(3 << 30 / frameSize); frame < min(frames, 4<<30/frameSize); frame++ {
				free[frame/8] |= 1 << (frame % 8)
			}
			page := make([]byte, frameSize)
			page[0] = 1
			for _, offset := range slices.Concat(listed, kept) {
				if _, err = f.WriteAt(page, offset); err != nil {
					t.Fatal(err)
				}
			}
			punched, err := punchFrames(f, ranges, free)
			if err != nil || punched != uint64(len(listed))*frameSize {
				t.Fatalf("punched %d bytes, %v; want the %d listed frames", punched, err, len(listed))
			}
			if data := dataPages(t, f, slices.Concat(listed, kept)); !slices.Equal(data, kept) {
				t.Errorf("pages with data after the punch = %v, want only the frames in use %v", data, kept)
			}
			if info, _ := f.Stat(); info.Size() != size {
				t.Errorf("the punch left a file of %d bytes, want %d", info.Size(), size)
			}

			for name, bits := range map[string][]byte{"missing": nil, "short": free[:len(free)-1], "long": append(slices.Clone(free), 0xff)} {
				for i := range bits {
					bits[i] = 0xff
				}
				if punched, err = punchFrames(f, ranges, bits); err == nil || punched != 0 {
					t.Errorf("a %s list punched %d bytes, %v; want an error and nothing punched", name, punched, err)
				}
			}
			if data := dataPages(t, f, kept); !slices.Equal(data, kept) {
				t.Errorf("a list of the wrong length punched: pages with data = %v, want %v", data, kept)
			}
		})
	}
}

func TestSavedRangesRefusesAStateWithoutWholePageRanges(t *testing.T) {
	dir := t.TempDir()
	for _, memory := range []string{`{}`, `{"memory_ranges":{"data":[]}}`, `{"memory_ranges":{"data":[{"gpa":0,"length":4097}]}}`, `{"memory_ranges":{"data":[{"gpa":12,"length":4096}]}}`} {
		state := fmt.Sprintf(`{"snapshots":{"memory-manager":{"snapshot_data":{"state":%q}}}}`, memory)
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
		if ranges, err := savedRanges(dir); err == nil {
			t.Errorf("saved ranges of %s = %+v, want an error", memory, ranges)
		}
	}
}

// savedConfig is the config.json Cloud Hypervisor v55.0 saved for a session
// VM, with its paths shortened.
const savedConfig = `{"cpus":{"boot_vcpus":2,"max_vcpus":2,"kvm_hyperv":false,"max_phys_bits":46,"features":{"amx":false},"nested":false,"core_scheduling":"Vm","profile":"Host"},` +
	`"memory":{"size":5989466112,"mergeable":false,"hotplug_method":"Acpi","shared":true,"hugepages":false,"prefault":false,"thp":true},` +
	`"payload":{"kernel":"/k/vmlinux","cmdline":"root=/dev/vda ro quiet -- guest"},"disks":[{"id":"helper","pci_segment":0,"path":"/d/helper.img","readonly":true}],` +
	`"balloon":{"size":0,"deflate_on_oom":false,"free_page_reporting":true},"vsock":{"cid":3,"socket":"/d/vsock.sock","iommu":false},"pci_segments":null,"landlock_enable":false}`

func TestPrivateMemoryChangesOnlyTheSharedSetting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(savedConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := privateMemory(dir); err != nil {
		t.Fatal(err)
	}
	rewritten, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err = json.Unmarshal(rewritten, &got); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal([]byte(strings.Replace(savedConfig, `"shared":true`, `"shared":false`, 1)), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rewritten configuration = %s, want only memory.shared changed in %s", rewritten, savedConfig)
	}

	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = privateMemory(dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("a configuration that already says private memory was written again")
	}
}
