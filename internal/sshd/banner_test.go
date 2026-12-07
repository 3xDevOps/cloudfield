package sshd

import (
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

type localAddrMeta struct {
	ssh.ConnMetadata
	client string
}

func (localAddrMeta) LocalAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 2222} }

func (m localAddrMeta) ClientVersion() []byte { return []byte(m.client) }

// A client that names no edge dials the hosted edge's new address, which
// reaches a server enrolled at either of its addresses, so the first-admin
// banner names --edge only for another edge.
func TestFirstAdminBannerNamesTheEdgeOnlyOffTheHostedOne(t *testing.T) {
	for origin, want := range map[string]string{
		"https://edge.cloudfield.ai": "run `cloudfield login`, then `cloudfield link --claim <code>`.",
		"https://edge.onaether.dev":  "run `cloudfield login`, then `cloudfield link --claim <code>`.",
		"https://edge.example":       "run `cloudfield login --edge https://edge.example`, then `cloudfield link --claim <code> --edge https://edge.example`.",
	} {
		if got := firstAdminBanner(origin, localAddrMeta{client: aetherBannerPrefix + firstCloudfieldClient}); !strings.Contains(got, want) {
			t.Errorf("banner for a server at %s lacks %q:\n%s", origin, want, got)
		}
	}
}

// The banner comes before the client gate, so a client without the
// cloudfield command, or one that names no version, is told aether.
func TestFirstAdminBannerNamesTheCommandTheClientHas(t *testing.T) {
	for client, cli := range map[string]string{
		aetherBannerPrefix + "v0.11.0":        "cloudfield",
		aetherBannerPrefix + "v0.8.7-beta.14": "aether",
		aetherBannerPrefix:                    "aether",
		"SSH-2.0-OpenSSH_9.6":                 "aether",
	} {
		got := firstAdminBanner("https://edge.cloudfield.ai", localAddrMeta{client: client})
		for _, want := range []string{"`sudo cloudfield-server edge claim-code`", "`" + cli + " login`", "`" + cli + " link --claim <code>`", "`" + cli + " link 127.0.0.1:2222`"} {
			if !strings.Contains(got, want) {
				t.Errorf("banner for %q lacks %s:\n%s", client, want, got)
			}
		}
	}
}
