package coordcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestPRCommandsParse(t *testing.T) {
	head := strings.Repeat("1", 40)
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("From a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   []string
		in     string
		method string
		params any
	}{
		{[]string{"pr", "create", "--head", "1111111111111111111111111111111111111111", "--title", "Fix it", "--body", "Text"}, "", protocol.MethodCarryPRCreate,
			protocol.CarryPRCreateParams{Head: head, Title: "Fix it", Body: "Text"}},
		{[]string{"pr", "create", "--head", "1111111111111111111111111111111111111111", "--title", "Fix it", "--body-file", bodyFile, "--base", "release", "--draft", "--repo", "ws-extra"}, "", protocol.MethodCarryPRCreate,
			protocol.CarryPRCreateParams{Repo: "ws-extra", Head: head, Title: "Fix it", Body: "From a file", Base: "release", Draft: true}},
		{[]string{"pr", "create", "--head", "1111111111111111111111111111111111111111", "--title", "Fix it", "--body-file", "-"}, "From stdin", protocol.MethodCarryPRCreate,
			protocol.CarryPRCreateParams{Head: head, Title: "Fix it", Body: "From stdin"}},
		{[]string{"pr", "view"}, "", protocol.MethodCarryPRView, protocol.CarryPRViewParams{}},
		{[]string{"pr", "view", "--checks", "--repo", "ws-extra"}, "", protocol.MethodCarryPRView, protocol.CarryPRViewParams{Repo: "ws-extra", Checks: true}},
		{[]string{"pr", "merge"}, "", protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{}},
		{[]string{"pr", "merge", "--method", "rebase"}, "", protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{Method: "rebase"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			s := newCLISocket(t, func(req protocol.Request) protocol.Response {
				data, _ := json.Marshal(protocol.CarryPRResult{Number: 12, URL: "https://github.com/acme/app/pull/12", Created: true})
				return protocol.Response{Result: data}
			})
			code, out := runCLI(t, s.path, tc.args, tc.in)
			if code != ExitOK {
				t.Fatalf("exit %d: %s", code, out)
			}
			seen := s.requests()
			if len(seen) != 1 || seen[0].Method != tc.method {
				t.Fatalf("requests = %+v", seen)
			}
			got := reflect.New(reflect.TypeOf(tc.params))
			if err := json.Unmarshal(seen[0].Params, got.Interface()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Elem().Interface(), tc.params) {
				t.Fatalf("params = %+v, want %+v", got.Elem().Interface(), tc.params)
			}
			if env := decodeEnvelope(t, out); !env.OK {
				t.Fatalf("envelope error = %+v", *env.Error)
			}
		})
	}

	for _, args := range [][]string{
		{"pr"},
		{"pr", "close"},
		{"pr", "create", "--body", "Text"},
		{"pr", "create", "--title", "Fix it"},
		{"pr", "create", "--title", "Fix it", "--body", "a", "--body-file", bodyFile},
		{"pr", "merge", "--method", "octopus"},
		{"pr", "view", "extra"},
	} {
		s := newCLISocket(t, func(protocol.Request) protocol.Response {
			t.Errorf("%v reached the socket", args)
			return protocol.Response{}
		})
		if code, out := runCLI(t, s.path, args, ""); code != ExitUsage {
			t.Fatalf("%v: exit %d, want usage: %s", args, code, out)
		}
	}

	s := newCLISocket(t, func(protocol.Request) protocol.Response { return protocol.Response{} })
	code, out := runCLI(t, s.path, []string{"pr", "create", "--help"}, "")
	if code != ExitOK || !strings.Contains(out, "pr create --title <title> (--body <text> | --body-file <file>) [--head <commit>] [--base <branch>] [--draft] [--repo <workspace>]") {
		t.Fatalf("help exit %d: %s", code, out)
	}
}

func TestPRCommandOutsideCarriedSession(t *testing.T) {
	const denial = "carry.pr.create: this session is not carried; use gh in this session"
	s := newCLISocket(t, func(protocol.Request) protocol.Response {
		return protocol.Response{Error: &protocol.Error{Code: protocol.CodeDenied, Message: denial}}
	})
	code, out := runCLI(t, s.path, []string{"pr", "create", "--head", strings.Repeat("1", 40), "--title", "Fix it", "--body", "Text"}, "")
	if code != ExitDenied {
		t.Fatalf("exit %d, want denied: %s", code, out)
	}
	env := decodeEnvelope(t, out)
	if env.OK || env.Error == nil || !strings.HasPrefix(env.Error.Message, denial) {
		t.Fatalf("envelope error = %+v", *env.Error)
	}
}
