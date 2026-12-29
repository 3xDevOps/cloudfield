package sshd

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

type clientMeta struct {
	fakeConnMeta
	client string
}

func (m clientMeta) ClientVersion() []byte { return []byte(m.client) }

func TestSignInRefusalNamesCloudfield(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	key := newSigner(t).PublicKey()
	for _, client := range []string{
		cloudfieldBannerPrefix + "v0.11.0",
		cloudfieldBannerPrefix + "v0.8.7-beta.14",
		cloudfieldBannerPrefix,
		"SSH-2.0-OpenSSH_9.6",
	} {
		_, err := e.srv.authenticate(clientMeta{fakeConnMeta: fakeConnMeta{user: "cloudfield"}, client: client}, key)
		var banner *ssh.BannerError
		if !errors.As(err, &banner) {
			t.Fatalf("refusal for %q is no banner: %v", client, err)
		}
		want := "run `cloudfield login`, then `cloudfield link '<invite link>'` with the link an admin sends you"
		if !strings.Contains(banner.Message, want) {
			t.Errorf("banner for %q = %q, want %q", client, banner.Message, want)
		}
	}
}
