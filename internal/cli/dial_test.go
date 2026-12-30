package cli

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// A link by address offers no key: the server signs the connection in by
// its tailnet login, in the "none" method, or refuses it, and the refusal
// names the way in alongside what the server said.
func TestDialByAddressSignsInWithoutAKey(t *testing.T) {
	for name, refuse := range map[string]bool{"tailnet login": false, "refused": true} {
		t.Run(name, func(t *testing.T) {
			_, privateKey, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(privateKey)
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			go func() {
				conn, acceptErr := listener.Accept()
				if acceptErr != nil {
					return
				}
				serverConfig := &ssh.ServerConfig{NoClientAuth: true}
				if refuse {
					serverConfig.NoClientAuthCallback = func(ssh.ConnMetadata) (*ssh.Permissions, error) {
						return nil, &ssh.BannerError{Err: errors.New("no tailnet login"), Message: "tailnet identity unavailable\n"}
					}
					serverConfig.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
						return nil, errors.New("no device")
					}
				}
				serverConfig.AddHostKey(signer)
				if serverConn, _, _, hsErr := ssh.NewServerConn(conn, serverConfig); hsErr == nil {
					_ = serverConn.Close()
				}
			}()
			conn, err := Dial(Config{Addr: listener.Addr().String(), KnownHosts: filepath.Join(t.TempDir(), "known_hosts")})
			if !refuse {
				if err != nil {
					t.Fatalf("Dial: %v", err)
				}
				_ = conn.Close()
				return
			}
			for _, want := range []string{"attempted methods [none]", "server said:\n    tailnet identity unavailable",
				"to sign in with GitHub instead, run " + SelfCommand() + " login, then " + SelfCommand() + " servers"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("Dial = %v, want it to contain %q", err, want)
				}
			}
		})
	}
}

// First contact is trust-on-first-use, so the key it silently pins is the
// one an attacker in the path would supply: the user must at least be told
// which fingerprint was trusted.
func TestDialAnnouncesNewlyPinnedHostKey(t *testing.T) {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		serverConfig := &ssh.ServerConfig{NoClientAuth: true}
		serverConfig.AddHostKey(signer)
		if serverConn, _, _, hsErr := ssh.NewServerConn(conn, serverConfig); hsErr == nil {
			_ = serverConn.Close()
		}
	}()

	dir := t.TempDir()
	knownHosts := filepath.Join(dir, "known_hosts")
	stderr := captureStderr(t)
	conn, err := Dial(Config{Addr: listener.Addr().String(), KnownHosts: knownHosts})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	_ = conn.Close()

	got := stderr()
	fingerprint := ssh.FingerprintSHA256(signer.PublicKey())
	for _, want := range []string{SelfCommand() + ": trusting new host", listener.Addr().String(), fingerprint, knownHosts} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr = %q, want it to mention %q", got, want)
		}
	}
}

func TestDialHostKeyMismatchNamesTheFix(t *testing.T) {
	newSigner := func() ssh.Signer {
		_, privateKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(privateKey)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	served, pinned := newSigner(), newSigner()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		serverConfig := &ssh.ServerConfig{NoClientAuth: true}
		serverConfig.AddHostKey(served)
		if serverConn, _, _, hsErr := ssh.NewServerConn(conn, serverConfig); hsErr == nil {
			_ = serverConn.Close()
		}
	}()
	addr := listener.Addr().String()
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err = os.WriteFile(knownHosts, []byte(knownhosts.Line([]string{addr}, pinned.PublicKey())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err = Dial(Config{Addr: addr, KnownHosts: knownHosts})
	want := "knownhosts: key mismatch: the server's host key is not the one " + knownHosts + " holds for it. " +
		"If the server was reinstalled, remove the old key with ssh-keygen -R " + shellquote.Quote(knownhosts.Normalize(addr)) + " -f " + shellquote.Quote(knownHosts)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Dial = %v, want it to contain %q", err, want)
	}
}

// captureStderr redirects os.Stderr until the returned function reads back
// everything written to it.
func captureStderr(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	type readResult struct {
		out []byte
		err error
	}
	done := make(chan readResult, 1)
	go func() {
		out, readErr := io.ReadAll(r)
		done <- readResult{out, readErr}
	}()
	saved := os.Stderr
	os.Stderr = w
	return func() string {
		os.Stderr = saved
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		res := <-done
		if res.err != nil {
			t.Fatal(res.err)
		}
		out := res.out
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
}
