package memberrule

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestSentenceFromPredicateOnly(t *testing.T) {
	names := Names{
		Workspaces: map[string]string{"ws-shop": "shop", "ws-billing": "billing"},
		Sessions:   map[string]string{"run-root": "Fix checkout"},
	}
	friday := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		p     protocol.MemberRulePredicate
		scope Scope
		want  string
	}{
		{
			protocol.MemberRulePredicate{PathGlob: []string{"**/migrations/**"}},
			Scope{Workspace: "ws-shop", UntilAt: &friday},
			"I ask you first before I act on sessions in shop whose changes touch `**/migrations/**`, until Fri 18 Dec.",
		},
		{
			protocol.MemberRulePredicate{Capability: "merge.when", Branch: "release/*"},
			Scope{},
			"I ask you first before I merge pull requests in every workspace on branch release/* (the session's branch or the one it merges into).",
		},
		{
			protocol.MemberRulePredicate{Capability: "act.launch", Repo: "ws-billing"},
			Scope{WorkID: "run-root", UntilEvent: "session_ended:run-root"},
			"I ask you first before I launch or relaunch sessions on Fix checkout and its subsessions that touch billing, until Fix checkout ends.",
		},
		{
			protocol.MemberRulePredicate{Capability: "answer.questions", PathGlob: []string{"a/**", "b/*.sql"}},
			Scope{Workspace: "ws-shop", UntilEvent: "session_merged:run-root"},
			"I ask you first before I answer your sessions' questions in shop whose changes touch `a/**` or `b/*.sql`, until Fix checkout's work is merged.",
		},
		{
			protocol.MemberRulePredicate{Capability: "act.message"},
			Scope{Workspace: "ws-gone"},
			"I ask you first before I message sessions or post in rooms in ws-gone.",
		},
	}
	for _, tc := range cases {
		if got := Sentence(&tc.p, tc.scope, names); got != tc.want {
			t.Fatalf("Sentence(%+v, %+v)\n got %q\nwant %q", tc.p, tc.scope, got, tc.want)
		}
	}
	for _, c := range Capabilities {
		s := Sentence(&protocol.MemberRulePredicate{Capability: c}, Scope{}, names)
		if strings.Contains(s, "pause") || strings.Contains(s, "resume") {
			t.Fatalf("sentence for %s lists a pause or resume: %q", c, s)
		}
	}
}
