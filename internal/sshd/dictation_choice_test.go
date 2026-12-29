package sshd

import "testing"

func TestMatchesDictationChoice(t *testing.T) {
	for _, tc := range []struct {
		server, member string
		want           bool
	}{
		{"server", "member", true},
		{"", "member", false},
		{"server", "", false},
		{"Server", "member", false},
		{"server", "member ", false},
	} {
		if matchesDictationChoice("server", "member", tc.server, tc.member) != tc.want {
			t.Errorf("unexpected match result for %q, %q", tc.server, tc.member)
		}
	}
	if matchesDictationChoice("", "member", "", "member") || matchesDictationChoice("server", "", "server", "") {
		t.Error("matched incomplete choice")
	}
}
