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
	if err := configSet(io.Discard, path, "assistant-team-responder", "true"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args            []string
		team, responder bool
	}{
		{nil, true, true},
		{[]string{"-assistant-team=false"}, false, true},
		{[]string{"-assistant-team-responder=false"}, true, false},
		{[]string{"-assistant-team=false", "-assistant-team-responder=false"}, false, false},
	} {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		if *o.assistantTeam || *o.assistantTeamResponder {
			t.Fatal("Team and the responder must default to off")
		}
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if _, _, err := applyConfigFile(fs, path, false); err != nil {
			t.Fatal(err)
		}
		if *o.assistantTeam != tc.team || *o.assistantTeamResponder != tc.responder || *o.assistantMemory {
			t.Errorf("serve %v: team=%t responder=%t memory=%t", tc.args, *o.assistantTeam, *o.assistantTeamResponder, *o.assistantMemory)
		}
	}
}
