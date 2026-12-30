package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/testhome"
)

func TestAllowForNowRejectsInvalidDurations(t *testing.T) {
	testhome.Isolate(t)
	for _, args := range [][]string{{"on", "--for="}, {"on", "--for", "9h"}, {"off", "--for", "1h"}} {
		if err := runAllowForNow(args); err == nil || !strings.Contains(err.Error(), "--for") {
			t.Fatalf("allow-for-now %v: %v", args, err)
		}
	}
}

func TestAllowForNowReadsBeforeConfirming(t *testing.T) {
	for _, tc := range []struct {
		action, answer            string
		yes, interactive, changed bool
	}{
		{},
		{action: "on", answer: "yes\n", interactive: true, changed: true},
		{action: "on", answer: "no\n", interactive: true},
		{action: "on", answer: "yes\n"},
		{action: "off", changed: true},
		{action: "deny", yes: true, changed: true},
		{action: "permit", yes: true, changed: true},
	} {
		t.Run(tc.action, func(t *testing.T) {
			const deadline = "2026-12-29T09:00:00Z"
			member := &fakeReply{byParams: func(raw json.RawMessage) any {
				if string(raw) == "{}" {
					return protocol.AllowForNowResult{Revision: "read", Sessions: 10, Pending: 2}
				}
				var p protocol.MemberAllowForNowParams
				if err := json.Unmarshal(raw, &p); err != nil || p.State != tc.action || p.Was != "read" || p.Confirm != (tc.action == "on") {
					t.Errorf("change %s", raw)
				}
				if p.State == "on" {
					if p.Hours == nil || *p.Hours != 1 {
						t.Errorf("duration missing or not 1h: %s", raw)
					}
					return protocol.AllowForNowResult{Active: true, Hours: 1, AllowForNow: &protocol.AllowForNow{ExpiresAt: deadline, Client: "cli", SetBy: "ada", SetAt: "2026-12-29T08:00:00Z"}}
				}
				return protocol.AllowForNowResult{}
			}}
			server := &fakeReply{result: protocol.AllowForNowResult{Denied: tc.action == "deny"}}
			c := fakeControlMethods(t, map[string]*fakeReply{protocol.MethodMemberAllowForNow: member, protocol.MethodServerAllowForNow: server})
			var out bytes.Buffer
			hours := 0
			if tc.action == "on" {
				hours = 1
			}
			err := allowForNow(c, tc.action, hours, tc.yes, tc.interactive, strings.NewReader(tc.answer), &out)
			changed := string(member.params()) != "{}" || server.params() != nil
			if changed != tc.changed || (err == nil) != (tc.changed || tc.action == "") {
				t.Fatalf("changed %v, err %v, output %q", changed, err, out.String())
			}
			if tc.action == "on" && tc.changed && (!strings.Contains(out.String(), "10 sessions") || !strings.Contains(out.String(), "2 pending") || !strings.Contains(out.String(), deadline)) {
				t.Fatalf("missing summary or expiry: %q", out.String())
			}
			if tc.action == "permit" || tc.action == "deny" {
				var p protocol.ServerAllowForNowParams
				if json.Unmarshal(server.params(), &p) != nil || !p.Confirm || p.Was != "read" || p.Denied == nil || *p.Denied != (tc.action == "deny") {
					t.Fatalf("policy %s", server.params())
				}
			}
		})
	}
}
