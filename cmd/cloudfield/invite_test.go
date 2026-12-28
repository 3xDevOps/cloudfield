package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestParseInviteArgs(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		want    *protocol.MemberInvitationCreateParams
		ws      []string
		wantErr string
	}{
		{
			args: []string{"--github", "octocat", "--role", "viewer"},
			want: &protocol.MemberInvitationCreateParams{Login: "octocat", Role: "viewer"},
		},
		{
			args: []string{"--email", "dana@example.com"},
			want: &protocol.MemberInvitationCreateParams{Email: "dana@example.com", Role: "collaborator"},
		},
		{
			args: []string{"--email", "dana@example.com", "--role", "admin"},
			want: &protocol.MemberInvitationCreateParams{Email: "dana@example.com", Role: "admin"},
		},
		{
			args: []string{"--github", "octocat", "--workspace", "web", "--workspace", "api"},
			want: &protocol.MemberInvitationCreateParams{Login: "octocat", Role: "collaborator"},
			ws:   []string{"web", "api"},
		},
		{args: nil, wantErr: named("usage: cloudfield invite --github")},
		{args: []string{"--workspace", "web"}, wantErr: named("usage: cloudfield invite --github")},
		{args: []string{"--ttl", "3600"}, wantErr: "flag provided but not defined: -ttl"},
		{args: []string{"--github", "octocat", "extra"}, wantErr: named("usage: cloudfield invite")},
	} {
		got, ws, err := parseInviteArgs(tc.args)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%q: err = %v, want %q", tc.args, err, tc.wantErr)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(ws, tc.ws) {
			t.Errorf("%q = %+v, %v, %v; want %+v, %v", tc.args, got, ws, err, tc.want, tc.ws)
		}
	}
}
