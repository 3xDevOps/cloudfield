package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// A server from before --member drops member_id and would bind the account
// to the caller, so the CLI asks for nothing there; a current server gets
// the link for the member named.
func TestMemberLinkForAnotherMemberNeedsAServerThatReadsIt(t *testing.T) {
	link := &fakeReply{result: protocol.MemberInvitationResult{
		Invitation: protocol.Invitation{MemberID: "mem-dana", Login: "dana"},
		Link:       "https://edge.example/join/inv-1#secret",
	}}
	info := &fakeReply{result: protocol.ServerInfoResult{ServerVersion: "v0.9.0"}}
	fakeLinkedServer(t, map[string]*fakeReply{protocol.MethodServerInfo: info, protocol.MethodMemberIdentityLink: link})
	args := []string{"--github", "dana", "--member", "mem-dana"}

	out, err := captureStdout(t, func() error { return memberLink(args) })
	if err == nil || err.Error() != "--member: server v0.9.0 links an account only to your own member; update the server with cloudfield server update" || out != "" || link.params() != nil {
		t.Fatalf("member link --member on an older server = %q, %v, sent %s; want a refusal before any link is made", out, err, link.params())
	}

	info.answer(protocol.ServerInfoResult{ServerVersion: "v0.10.0", Features: []string{protocol.FeatureLinkMember}})
	out, err = captureStdout(t, func() error { return memberLink(args) })
	var sent protocol.MemberIdentityLinkParams
	if err != nil || json.Unmarshal(link.params(), &sent) != nil || sent.MemberID != "mem-dana" || !strings.Contains(out, "https://edge.example/join/inv-1#secret") {
		t.Fatalf("member link --member = %q, %v, sent %s; want the link for mem-dana", out, err, link.params())
	}
}

func TestMemberSignInHelp(t *testing.T) {
	for _, run := range []func([]string) error{memberLink, memberUnlink} {
		if err := run(nil); err == nil || !strings.Contains(err.Error(), "super admin") {
			t.Errorf("usage = %v", err)
		}
	}
}
