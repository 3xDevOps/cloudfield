package main

import (
	"flag"
	"io"
	"path/filepath"
	"testing"
)

func TestTeamServeOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	if err := configSet(io.Discard, path, "assistant-team", "true"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		team bool
	}{
		{nil, true},
		{[]string{"-assistant-team=false"}, false},
	} {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		if *o.assistantTeam {
			t.Fatal("Team must default to off")
		}
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if _, _, err := applyConfigFile(fs, path, false); err != nil {
			t.Fatal(err)
		}
		if *o.assistantTeam != tc.team || *o.assistantMemory {
			t.Errorf("serve %v: team=%t memory=%t", tc.args, *o.assistantTeam, *o.assistantMemory)
		}
	}
}
