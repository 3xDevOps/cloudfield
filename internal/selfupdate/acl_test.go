package selfupdate

import (
	"cmp"
	"encoding/binary"
	"slices"
	"testing"
)

// The first three are one sample, from one Mac: `ls -lde ~ ~/.local
// ~/.local/bin` with the user's name replaced. The rest are made from it.
func TestDeniesOnlyReadsMacLists(t *testing.T) {
	const (
		home = "/Users/USER"
		plus = "drwxr-x---+ 30 USER  staff  960 Dec 22 12:32 /Users/USER\n"
		none = "drwxr-x---  30 USER  staff  960 Dec 22 12:32 /Users/USER\n"
		attr = "drwxr-x---@ 30 USER  staff  960 Dec 22 12:32 /Users/USER\n"
		deny = " 0: group:everyone deny delete\n"
	)
	for name, tc := range map[string]struct {
		dir, out string
		want     bool
	}{
		"home":                {home, plus + deny, true},
		"local":               {home + "/.local", "drwxr-xr-x   4 USER  staff  128 Sep 13 01:44 /Users/USER/.local\n", true},
		"bin":                 {home + "/.local/bin", "drwxr-xr-x   5 USER  staff  160 Dec 21 18:50 /Users/USER/.local/bin\n", true},
		"two denials":         {home, plus + deny + " 1: user:other deny add_file,write\n", true},
		"attribute":           {home, attr, false},
		"attribute, denial":   {home, attr + deny, false},
		"allow":               {home, plus + " 0: user:other allow add_file\n", false},
		"deny then allow":     {home, plus + deny + " 1: user:other allow add_file\n", false},
		"extra word":          {home, plus + " 0: group:everyone inherited deny delete\n", false},
		"trailing word":       {home, plus + " 0: group:everyone deny delete allow\n", false},
		"mark without list":   {home, plus, false},
		"list without mark":   {home, none + deny, false},
		"skipped entry":       {home, plus + " 1: group:everyone deny delete\n", false},
		"garbled entry":       {home, plus + deny + "?\n", false},
		"garbled mode line":   {home, "drwx 30 USER  staff  960 Dec 22 12:32 /Users/USER\n", false},
		"another directory":   {home + "/.local", plus + deny, false},
		"two mode lines":      {home, plus + deny + none, false},
		"empty":               {home, "", false},
		"blank line in lists": {home, plus + deny + "\n", false},
	} {
		if got := deniesOnly(tc.out, tc.dir); got != tc.want {
			t.Errorf("%s: deniesOnly = %v, want %v", name, got, tc.want)
		}
	}
}

func TestMacListReasonSaysWhatLsShowed(t *testing.T) {
	const dir, mode = "/Users/A USER", "  30 USER  staff  960 Dec 22 12:32 /Users/A USER\n"
	for name, tc := range map[string]struct{ out, want string }{
		"no list":   {"drwxr-x--- " + mode, ""},
		"attribute": {"drwx------@" + mode, "/Users/A USER has extended attributes (the @ in `ls -lde '/Users/A USER'`), which automatic updates do not accept"},
		"allow":     {"drwxr-x---+" + mode + " 0: user:other allow add_file\n", "`ls -lde '/Users/A USER'` shows an access list with more than plain deny entries, or output this client does not fully understand"},
	} {
		if got := macListReason(tc.out, dir); got != tc.want {
			t.Errorf("%s: macListReason = %q, want %q", name, got, tc.want)
		}
	}
}

const noID = 0xffffffff

// aclBytes is a list of version 2 with each entry's tag, permissions and id,
// in the order of tags the kernel writes and requires.
func aclBytes(entries ...[3]uint32) []byte {
	slices.SortStableFunc(entries, func(a, b [3]uint32) int { return cmp.Compare(a[0], b[0]) })
	list := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range entries {
		list = binary.LittleEndian.AppendUint16(list, uint16(e[0]))
		list = binary.LittleEndian.AppendUint16(list, uint16(e[1]))
		list = binary.LittleEndian.AppendUint32(list, e[2])
	}
	return list
}

func TestACLWriterNamesWhoElseMayWrite(t *testing.T) {
	const me = 1000
	// list has the owning group's, the mask's and others' permissions, and
	// one named entry.
	list := func(groupObj, mask, other uint32, named [3]uint32) []byte {
		return aclBytes([3]uint32{0x01, 7, noID}, [3]uint32{0x04, groupObj, noID}, named,
			[3]uint32{0x10, mask, noID}, [3]uint32{0x20, other, noID})
	}
	readers := [3]uint32{0x08, 5, 970}
	good := list(0, 5, 0, readers)
	version3 := append([]byte{3}, good[1:]...)
	for name, tc := range map[string]struct {
		list []byte
		who  string
		ok   bool
	}{
		"group reads":              {good, "", true},
		"group writes":             {list(0, 7, 0, [3]uint32{0x08, 7, 970}), "group 970", true},
		"mask removes write":       {list(7, 5, 0, [3]uint32{0x08, 7, 970}), "", true},
		"this user writes":         {list(0, 7, 0, [3]uint32{0x02, 7, me}), "", true},
		"root writes":              {list(0, 7, 0, [3]uint32{0x02, 7, 0}), "", true},
		"another user writes":      {list(0, 7, 0, [3]uint32{0x02, 7, 1001}), "user 1001", true},
		"root's group writes":      {list(0, 7, 0, [3]uint32{0x08, 7, 0}), "group 0", true},
		"owning group writes":      {list(7, 7, 0, readers), "its owning group", true},
		"others write, no mask":    {aclBytes([3]uint32{0x01, 7, noID}, [3]uint32{0x04, 5, noID}, [3]uint32{0x20, 7, noID}), "others", true},
		"others write past a mask": {list(0, 5, 7, readers), "others", true},
		"owning group, no mask":    {aclBytes([3]uint32{0x01, 7, noID}, [3]uint32{0x04, 7, noID}, [3]uint32{0x20, 5, noID}), "its owning group", true},
		"another version":          {version3, "", false},
		"cut entry":                {good[:len(good)-1], "", false},
		"extra byte":               {append(good[:len(good):len(good)], 0), "", false},
		"header only":              {aclBytes(), "", false},
		"empty":                    {nil, "", false},
		"unknown tag":              {list(0, 5, 0, [3]uint32{0x40, 5, 970}), "", false},
		"unknown permission":       {list(0, 5, 0, [3]uint32{0x08, 8, 970}), "", false},
		"two masks":                {list(0, 5, 0, [3]uint32{0x10, 5, noID}), "", false},
	} {
		if who, _, ok := aclWriter(tc.list, me); who != tc.who || ok != tc.ok {
			t.Errorf("%s: aclWriter = %q, %v, want %q, %v", name, who, ok, tc.who, tc.ok)
		}
	}
}
