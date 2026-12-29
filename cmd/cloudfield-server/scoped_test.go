package main

import (
	"flag"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

func TestScopedSessionFlagsAreCheckedTogether(t *testing.T) {
	for args, want := range map[string]string{
		"":                                    "",
		"-scoped-sessions":                    "",
		"-scoped-sessions -vm-unload-after 0": "-vm-unload-after above 0",
		"-repository-token-ca ca.pem":         "need -repository-token-broker",
		"-repository-token-broker https://b.example":                                                                                                       "needs -scoped-sessions",
		"-scoped-sessions -repository-token-broker https://b.example":                                                                                      "needs -repository-token-ca",
		"-scoped-sessions -repository-token-broker https://b.example -repository-token-ca ca.pem":                                                          "needs -repository-token-ca",
		"-scoped-sessions -repository-token-broker https://b.example -repository-token-ca ca.pem -repository-token-cert c.pem -repository-token-key c.key": "-repository-token-team-certificate",
	} {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		if err := fs.Parse(strings.Fields(args)); err != nil {
			t.Fatal(err)
		}
		tokens, err := repositoryTokens(o)
		if tokens != nil || (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, %v; want an error holding %q", args, tokens, err, want)
		}
	}
}

// The guide's way back from scoped sessions with a token broker leaves a
// config file the server starts on.
func TestTheWayBackFromScopedSessionsLeavesAConfigThatStarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.conf")
	set := func(key, value string) {
		t.Helper()
		if err := configSet(io.Discard, path, key, value); err != nil {
			t.Fatal(err)
		}
	}
	starts := func() error {
		values, err := serversetup.Load(path)
		if err != nil {
			return err
		}
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		o := serveFlags(fs)
		if _, err = serversetup.Apply(fs, values); err != nil {
			return err
		}
		_, err = repositoryTokens(o)
		return err
	}
	broker := []string{"repository-token-broker", "repository-token-ca", "repository-token-cert", "repository-token-key",
		"repository-token-team-certificate", "repository-token-key-certificate"}
	set("scoped-sessions", "true")
	for _, key := range broker {
		set(key, "https://broker.example.com")
	}
	set("scoped-sessions", "false")
	if err := starts(); err == nil {
		t.Fatal("the server starts with a token broker and no scoped sessions")
	}
	for _, key := range broker {
		set(key, "")
	}
	if err := starts(); err != nil {
		t.Fatalf("after the guide's way back the server does not start: %v", err)
	}
}
