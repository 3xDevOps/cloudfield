package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// TestUnusableLoginsAreTyped: a native gh login that is there but cannot be
// used for github.com matches ErrLoginUnusable, or ErrNoLogin when it has no
// github.com account, and reaches no API.
func TestUnusableLoginsAreTyped(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         error
	}{
		{"another host only", "github.example.com:\n  user: octocat\n  oauth_token: " + testToken + "\n", ErrNoLogin},
		{"no active user", "github.com:\n  oauth_token: " + testToken + "\n", ErrNoLogin},
		{"no token", "github.com:\n  user: octocat\n", ErrLoginUnusable},
		{"malformed", "github.com: [\n", ErrLoginUnusable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestService(t, tc.config, func(*http.Request) (*http.Response, error) {
				t.Fatal("an unusable login reached the API")
				return nil, nil
			})
			_, _, err := s.Credentials(context.Background(), "member-1")
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want it to match %v", err, tc.want)
			}
		})
	}
	s, _ := newTestService(t, "", func(*http.Request) (*http.Response, error) {
		t.Fatal("a missing login reached the API")
		return nil, nil
	})
	if _, _, err := s.Credentials(context.Background(), "member-1"); !errors.Is(err, ErrLoginUnusable) && !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no credentials file: %v", err)
	}
}
