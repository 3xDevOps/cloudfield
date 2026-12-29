package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestEnvDraftOverwritesOnlyWhenAsked(t *testing.T) {
	const draft = "#!/bin/sh\nset -e\n"
	for _, tc := range []struct {
		name      string
		overwrite bool
		written   bool
		want      string
	}{
		{name: "none yet", written: true, want: "wrote ~/.cloudfield/environment.sh; read and edit it"},
		{name: "one exists", want: named("~/.cloudfield/environment.sh already exists and was not changed; compare it with this draft, or replace it with cloudfield env draft --overwrite")},
		{name: "overwrite", overwrite: true, written: true, want: "wrote ~/.cloudfield/environment.sh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := &fakeReply{result: protocol.EnvDraftResult{Draft: draft, Written: tc.written}}
			c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodEnvDraft: reply})
			var out, status strings.Builder
			if err := envDraft(c, tc.overwrite, &out, &status); err != nil {
				t.Fatalf("envDraft: %v", err)
			}
			var sent protocol.EnvDraftParams
			if err := json.Unmarshal(reply.params(), &sent); err != nil || sent.Overwrite != tc.overwrite {
				t.Fatalf("sent %s, want overwrite %v", reply.params(), tc.overwrite)
			}
			if out.String() != draft || !strings.HasPrefix(status.String(), tc.want) || strings.Count(status.String(), "\n") != 1 {
				t.Fatalf("printed %q then %q, want the draft then one line starting %q", out.String(), status.String(), tc.want)
			}
		})
	}
}

func TestEnvResetRefusesBeforeConnectingWithoutConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interactive bool
		answer      string
		want        string
	}{
		{name: "no terminal", want: "--yes is required"},
		{name: "answered no", interactive: true, answer: "n\n", want: "nothing was reset"},
		{name: "no answer", interactive: true, want: "nothing was reset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			err := envReset(false, tc.interactive, strings.NewReader(tc.answer), &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("envReset = %v, want %q", err, tc.want)
			}
			if tc.interactive != strings.Contains(out.String(), "[y/N]") {
				t.Fatalf("prompt shown = %q, want it only on a terminal", out.String())
			}
		})
	}
}
