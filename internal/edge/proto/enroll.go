package edgeproto

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// NonceSize is the length of the enrollment challenge nonce.
const NonceSize = 32

const enrollContext = "cloudfield-edge-enroll-v1\x00"

// Origin canonicalizes an edge URL to "scheme://host[:port]". The scheme is
// https; http is accepted only for a loopback host, for local testing.
func Origin(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("edgeproto: edge url %q: %w", rawURL, err)
	}
	if u.Host == "" || u.Opaque != "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("edgeproto: edge url %q must be https://host[:port]", rawURL)
	}
	if err := validHost(u); err != nil {
		return "", fmt.Errorf("edgeproto: edge url %q: %w", rawURL, err)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("edgeproto: edge url %q must use https", rawURL)
		}
	default:
		return "", fmt.Errorf("edgeproto: edge url %q must use https", rawURL)
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// validHost accepts a DNS name, an IPv4 address or an IPv6 address
// without a zone, and a port from 1 to 65535 when one is given. A
// placeholder such as "<edge-host>" left in a configuration is not a host.
func validHost(u *url.URL) error {
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return fmt.Errorf("host %q has an IPv6 zone", host)
		}
	} else if !validLowerDNSName(strings.ToLower(host)) {
		return fmt.Errorf("host %q is not a DNS name or an IP address", host)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("port %q is not a port number from 1 to 65535", p)
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return errors.New("port after the colon is empty")
	}
	return nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// CanonicalOrigin is a valid origin in the form every spelling of it
// shares: lowercase, an IP address in its standard form, and no port when
// it is the scheme's default.
func CanonicalOrigin(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return origin
	}
	return u.Scheme + "://" + canonicalHostPort(u)
}

// canonicalHostPort is u's host as CanonicalOrigin writes it, with its port
// as a number unless it is the default of u's scheme.
func canonicalHostPort(u *url.URL) string {
	host := CanonicalHost(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	p := u.Port()
	if n, err := strconv.Atoi(p); err == nil {
		p = strconv.Itoa(n)
	}
	if p != "" && (u.Scheme != "https" || p != "443") && (u.Scheme != "http" || p != "80") {
		host += ":" + p
	}
	return host
}

// CanonicalHost is a host name in lowercase, or an IP address in its
// standard form.
func CanonicalHost(host string) string {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.String()
	}
	return strings.ToLower(host)
}

// EnrollmentMessage is what a server's host key signs to enroll:
// "cloudfield-edge-enroll-v1\x00" || origin || "\x00" || server id || "\x00" || nonce.
// With a canonical origin, a valid server id and a NonceSize nonce it is
// always longer than 64 bytes, so it can never equal an SSH exchange hash.
func EnrollmentMessage(origin, serverID string, nonce []byte) ([]byte, error) {
	canonical, err := Origin(origin)
	if err != nil {
		return nil, err
	}
	if canonical != origin {
		return nil, fmt.Errorf("edgeproto: edge origin %q is not canonical (%q)", origin, canonical)
	}
	if !ValidServerID(serverID) {
		return nil, fmt.Errorf("edgeproto: invalid server id %q", serverID)
	}
	if len(nonce) != NonceSize {
		return nil, fmt.Errorf("edgeproto: enrollment nonce is %d bytes, want %d", len(nonce), NonceSize)
	}
	msg := make([]byte, 0, len(enrollContext)+len(origin)+len(serverID)+len(nonce)+2)
	msg = append(msg, enrollContext...)
	msg = append(msg, origin...)
	msg = append(msg, 0)
	msg = append(msg, serverID...)
	msg = append(msg, 0)
	msg = append(msg, nonce...)
	return msg, nil
}

// SignEnrollment signs the enrollment message for the server that owns
// signer and returns the SSH wire-format signature. origin must be the
// origin of the edge URL the server dialed, never the one the challenge
// names: a server signing a challenge relayed from another edge would
// enroll there.
func SignEnrollment(signer ssh.Signer, origin string, nonce []byte) ([]byte, error) {
	msg, err := EnrollmentMessage(origin, ServerID(signer.PublicKey()), nonce)
	if err != nil {
		return nil, err
	}
	return signWithHostKey(signer, "enrollment", msg)
}

// signWithHostKey signs msg, the message of what, with a host key of any
// type and returns the SSH wire-format signature: RSA as rsa-sha2-256,
// never ssh-rsa (SHA-1).
func signWithHostKey(signer ssh.Signer, what string, msg []byte) ([]byte, error) {
	var sig *ssh.Signature
	var err error
	if signer.PublicKey().Type() == ssh.KeyAlgoRSA {
		algSigner, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			return nil, errors.New("edgeproto: RSA host key signer cannot sign with rsa-sha2-256")
		}
		sig, err = algSigner.SignWithAlgorithm(rand.Reader, msg, ssh.KeyAlgoRSASHA256)
	} else {
		sig, err = signer.Sign(rand.Reader, msg)
	}
	if err != nil {
		return nil, fmt.Errorf("edgeproto: sign %s: %w", what, err)
	}
	return ssh.Marshal(sig), nil
}

// parseHostKeySignature parses signature, the SSH wire-format signature
// of what, and refuses ssh-rsa (SHA-1).
func parseHostKeySignature(what string, signature []byte) (*ssh.Signature, error) {
	var sig ssh.Signature
	if err := ssh.Unmarshal(signature, &sig); err != nil {
		return nil, fmt.Errorf("edgeproto: parse %s signature: %w", what, err)
	}
	if sig.Format == ssh.KeyAlgoRSA {
		return nil, fmt.Errorf("edgeproto: %s signature uses ssh-rsa (SHA-1), want rsa-sha2-256", what)
	}
	return &sig, nil
}

// ErrEnrollmentSignature is a hello whose signature does not verify for
// the origin the edge expects; a relay's refusal names it in its close
// reason.
var ErrEnrollmentSignature = errors.New("edgeproto: enrollment signature")

// VerifyEnrollment checks a hello's signature against the challenge the
// edge sent and returns the server id derived from hostKey.
func VerifyEnrollment(hostKey ssh.PublicKey, origin string, nonce, signature []byte) (string, error) {
	if _, ok := hostKey.(*ssh.Certificate); ok {
		return "", errors.New("edgeproto: host key is a certificate, want a plain public key")
	}
	serverID := ServerID(hostKey)
	msg, err := EnrollmentMessage(origin, serverID, nonce)
	if err != nil {
		return "", err
	}
	sig, err := parseHostKeySignature("enrollment", signature)
	if err != nil {
		return "", err
	}
	if err := hostKey.Verify(msg, sig); err != nil {
		return "", fmt.Errorf("%w: %w", ErrEnrollmentSignature, err)
	}
	return serverID, nil
}
