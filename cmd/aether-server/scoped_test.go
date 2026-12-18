package main

import (
	"flag"
	"strings"
	"testing"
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
