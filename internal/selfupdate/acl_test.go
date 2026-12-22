package selfupdate

import "testing"

// The first three are one sample, from one Mac: `ls -lde ~ ~/.local
// ~/.local/bin` with the user's name replaced. The rest are made from it;
// the "@" mark is from the source deniesOnly cites.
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
		"attribute":           {home, attr, true},
		"attribute, denial":   {home, attr + deny, true},
		"attribute, allow":    {home, attr + " 0: user:other allow add_file\n", false},
		"attribute, garbled":  {home, attr + "?\n", false},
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
