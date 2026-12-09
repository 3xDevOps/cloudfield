package sshd

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

type clientMeta struct {
	ssh.ConnMetadata
	client string
}

func (m clientMeta) ClientVersion() []byte { return []byte(m.client) }

// The refusal of a key or an invite code comes before the client gate, so
// a client without the cloudfield command, or one that names no version,
// is told aether.
func TestSignInRefusalNamesTheCommandTheClientHas(t *testing.T) {
	for client, cli := range map[string]string{
		aetherBannerPrefix + "v0.11.0":        "cloudfield",
		aetherBannerPrefix + "v0.8.7-beta.14": "aether",
		aetherBannerPrefix:                    "aether",
		"SSH-2.0-OpenSSH_9.6":                 "aether",
	} {
		var banner *ssh.BannerError
		if !errors.As(signInRefusal(clientMeta{client: client}), &banner) {
			t.Fatalf("refusal for %q is no banner", client)
		}
		want := "run `" + cli + " login`, then `" + cli + " link '<invite link>'` with the link an admin sends you"
		if !strings.Contains(banner.Message, want) {
			t.Errorf("banner for %q = %q, want %q", client, banner.Message, want)
		}
	}
}
