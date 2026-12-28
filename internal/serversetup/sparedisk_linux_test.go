package serversetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSpareCandidates(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	writeLSBLK := func(out string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, "lsblk"), []byte("#!/bin/sh\nprintf '%s' '"+out+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const attrs = `"size":17179869184,"maj:min":"8:16","disk-seq":7,"ro":false,"rm":false,"type":"disk","mountpoints":[null]`
	writeLSBLK(`{"blockdevices":[{"kname":"sdb",` + attrs + `},{"kname":"nvme1n1",` + attrs + `}]}`)
	got, err := spareCandidates(t.Context())
	want := []spareDisk{{"/dev/sdb", 16 << 30, "8:16", 7}, {"/dev/nvme1n1", 16 << 30, "8:16", 7}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("spare disks = %v, %v", got, err)
	}
	for _, extra := range []string{
		`"kname":"sdb1"`, `"kname":"loop0"`, `"kname":"../sdb"`, `"kname":"nbd0"`,
		`"model":"Microsoft NVMe Direct Disk v2"`, `"model":"Amazon EC2 NVMe Instance Storage"`,
		`"type":"part"`, `"ro":true`, `"rm":true`, `"size":1024`, `"disk-seq":null`,
		`"fstype":"ext4"`, `"fstype":"LVM2_member"`, `"pttype":"gpt"`,
		`"mountpoints":["/"]`, `"mountpoints":[null,"/boot"]`, `"mountpoints":["[SWAP]"]`,
		`"children":[{"type":"part"}]`, `"children":[{"type":"crypt"}]`,
	} {
		var disk map[string]any
		if err := json.Unmarshal([]byte(`{"kname":"sdb",`+attrs+`}`), &disk); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte("{"+extra+"}"), &disk); err != nil {
			t.Fatal(err)
		}
		record, marshalErr := json.Marshal(disk)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		writeLSBLK(`{"blockdevices":[` + string(record) + `]}`)
		disks, checkErr := spareCandidates(t.Context())
		if checkErr != nil || len(disks) != 0 {
			t.Errorf("unsafe disk %s: %v, %v", extra, disks, checkErr)
		}
	}
	writeLSBLK(`{"blockdevices":[]}`)
	if d, findErr := findSpare(t.Context(), io.Discard, "/dev/sdb", false); findErr == nil || d != nil {
		t.Errorf("accepted unavailable named disk: %v", d)
	}
	writeLSBLK(`{"blockdevices":[`)
	if _, findErr := findSpare(t.Context(), io.Discard, "", true); findErr == nil {
		t.Fatal("accepted truncated device inventory")
	}
}

func TestSpareDiskChecksEveryByte(t *testing.T) {
	data := make([]byte, 2<<20+512)
	size := int64(len(data))
	if err := checkAllZero(t.Context(), bytes.NewReader(data), size); err != nil {
		t.Fatal(err)
	}
	for _, offset := range []int{0, 1<<20 + 7, len(data) - 1} {
		data[offset] = 1
		if err := checkAllZero(t.Context(), bytes.NewReader(data), size); err == nil {
			t.Errorf("missed raw data at offset %d", offset)
		}
		data[offset] = 0
	}
	if err := checkAllZero(t.Context(), bytes.NewReader(data[:len(data)-1]), size); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("short read: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := checkAllZero(ctx, bytes.NewReader(data), size); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func TestSpareDiskRejectsChangedDeviceBeforeFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sdb")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	d := spareDisk{path, 16 << 30, "8:16", 7}
	if err := d.format(t.Context(), dataMount{}); err == nil {
		t.Fatal("accepted a replacement regular file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatalf("replacement changed: %q, %v", data, err)
	}
}
