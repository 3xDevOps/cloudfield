package hostprobe

import (
	"strings"
	"testing"
)

// The device-mapper device under the data directory is the only layer
// over the array's two partitions: the check passes only when that layer
// encrypts.
func TestOnlyAnEncryptingLayerEndsTheWalk(t *testing.T) {
	for _, tc := range []struct {
		name, uuid string
		pass       bool
	}{
		{"LUKS2", "CRYPT-LUKS2-0123456789abcdef-data", true},
		{"LUKS1", "CRYPT-LUKS1-0123456789abcdef-data", true},
		{"plain dm-crypt", "CRYPT-PLAIN-data", true},
		{"integrity", "CRYPT-INTEGRITY-data", false},
		{"verity", "CRYPT-VERITY-0123456789abcdef-data", false},
		{"a type the check does not know", "CRYPT-OTHER-0123456789abcdef-data", false},
		{"no type", "CRYPT-", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, p := goodHost(t)
			write(t, h, "sys/dev/block/253:0/dm/uuid", tc.uuid+"\n")
			pass, detail := h.diskEncryption(p.DataDir)
			if pass != tc.pass {
				t.Fatalf("pass = %v, want %v: %s", pass, tc.pass, detail)
			}
			if !pass && !strings.Contains(detail, "block device 259:1") {
				t.Errorf("detail = %q, want the partition the walk reached", detail)
			}
		})
	}
}

// A layer that does not encrypt is walked through to what it sits on.
func TestALayerOverAnEncryptingDeviceIsWalkedThrough(t *testing.T) {
	for _, uuid := range []string{"CRYPT-INTEGRITY-data", "CRYPT-VERITY-0123456789abcdef-data", "CRYPT-OTHER-0123456789abcdef-data", "LVM-abcdef"} {
		t.Run(uuid, func(t *testing.T) {
			h, p := goodHost(t)
			write(t, h, "sys/dev/block/253:1/dm/uuid", uuid+"\n")
			write(t, h, "sys/dev/block/253:1/slaves/dm-0", "")
			write(t, h, "sys/class/block/dm-0/dev", "253:0\n")
			h.Device = func(string) (string, error) { return "253:1", nil }
			if pass, detail := h.diskEncryption(p.DataDir); !pass {
				t.Fatalf("a layer over a LUKS2 device: %s", detail)
			}
			// The same stack with nothing that encrypts in it.
			write(t, h, "sys/dev/block/253:0/dm/uuid", "CRYPT-INTEGRITY-below\n")
			if pass, detail := h.diskEncryption(p.DataDir); pass || !strings.Contains(detail, "block device 259:1") {
				t.Fatalf("a layer over a device that does not encrypt: pass = %v, %s", pass, detail)
			}
		})
	}
}
