package dictation

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// RelayConfig is operator configuration, never supplied by a member. The
// relay identifies this controller by its own, unshared client certificate.
type RelayConfig struct {
	URL, CAFile, CertFile, KeyFile string
}

// Relay sends individual requests to one origin. The relay, not the
// controller, owns the live stream and deduplicates retries.
type Relay struct {
	base   string
	client http.Client
}

// NewRelay returns nil for the default, local-only configuration. An
// incomplete configuration is an error, never a reason to trust system CAs.
func NewRelay(cfg RelayConfig) (*Relay, error) {
	if cfg == (RelayConfig{}) {
		return nil, nil
	}
	if cfg.URL == "" || cfg.CAFile == "" || cfg.CertFile == "" || cfg.KeyFile == "" {
		return nil, errors.New("set dictation-relay, dictation-relay-ca, dictation-relay-cert and dictation-relay-key together")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(cfg.URL, "?#") || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("dictation-relay must be https://host[:port]")
	}
	ca, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("dictation-relay-ca: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("dictation-relay-ca holds no PEM certificate")
	}
	info, err := os.Stat(cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("dictation-relay-key: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("dictation-relay-key must be a regular file private to its owner")
	}
	pair, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("dictation relay client certificate: %w", err)
	}
	// Refuse to write audio even to a trusted server if it didn't ask for
	// the controller certificate. A fresh callback belongs to each dial.
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		presented := false
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{
			MinVersion: tls.VersionTLS13, RootCAs: roots,
			GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				presented = true
				return &pair, nil
			},
		}}
		conn, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if !presented {
			_ = conn.Close()
			return nil, errors.New("dictation relay did not request a client certificate")
		}
		return conn, nil
	}
	return &Relay{base: "https://" + u.Host + "/v1/dictation/", client: http.Client{
		// Retire idle connections ahead of the server's idle timeout.
		Transport:     &http.Transport{DialTLSContext: dial, IdleConnTimeout: 15 * time.Second},
		Timeout:       protocol.DictationTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// RelayAccount is the authenticated GitHub sign-in and its current
// membership revision, both read by the server on every call.
type RelayAccount struct {
	Subject  string `json:"subject"`
	Revision string `json:"revision"`
}

// Deliberately not a dashboard request: no spelling hints, WAV metadata,
// member-provided identity, or future dashboard fields cross this boundary.
type relayRequest struct {
	RelayAccount
	TermsVersion int    `json:"terms_version"`
	Session      string `json:"session"`
	Seq          int    `json:"seq,omitempty"`
	PCM          []byte `json:"audio_base64,omitempty"`
	Final        bool   `json:"final,omitempty"`
	More         bool   `json:"more,omitempty"`
	Cancel       bool   `json:"cancel,omitempty"`
}

const relayFailure = "Deepgram dictation is unavailable; try again later"

func (r *Relay) Transcribe(ctx context.Context, account RelayAccount, session string, termsVersion int, wav []byte) (string, error) {
	if termsVersion != protocol.DictationTermsVersion {
		return "", invalid("unsupported terms_version")
	}
	pcm, err := ParseWAV(wav)
	if err != nil {
		return "", invalid(err.Error())
	}
	// An empty transcript is silence. A missing transcript is a failure.
	var reply struct {
		Text *string `json:"text"`
	}
	if err = r.post(ctx, "clip", relayRequest{RelayAccount: account, TermsVersion: termsVersion, Session: session, PCM: pcm}, &reply); err != nil {
		return "", err
	}
	if reply.Text == nil {
		return "", unavailable(relayFailure)
	}
	return *reply.Text, nil
}

func (r *Relay) Stream(ctx context.Context, account RelayAccount, p protocol.DictationStreamParams, pcm []byte) (protocol.DictationStreamResult, error) {
	var none protocol.DictationStreamResult
	if p.TermsVersion != protocol.DictationTermsVersion {
		return none, invalid("unsupported terms_version")
	}
	if err := checkChunk(p.Seq, pcm); err != nil {
		return none, err
	}
	var reply struct {
		Committed *string `json:"committed"`
		Tentative *string `json:"tentative"`
	}
	if err := r.post(ctx, "stream", relayRequest{RelayAccount: account, TermsVersion: p.TermsVersion, Session: p.Session, Seq: p.Seq,
		PCM: pcm, Final: p.Final, More: p.More, Cancel: p.Cancel}, &reply); err != nil {
		return none, err
	}
	if reply.Committed == nil || reply.Tentative == nil {
		return none, unavailable(relayFailure)
	}
	return protocol.DictationStreamResult{Committed: *reply.Committed, Tentative: *reply.Tentative}, nil
}

// Only a quota refusal carries a user-facing message. Never include a
// transport error, relay URL, provider response or request in an RPC error.
func (r *Relay) post(ctx context.Context, path string, in relayRequest, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return unavailable(relayFailure)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+path, bytes.NewReader(body))
	if err != nil {
		return unavailable(relayFailure)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return unavailable(relayFailure)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusConflict {
		return unavailable("Dictation is busy or this recording has ended. Try again in a moment.")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusTooManyRequests {
		return unavailable(relayFailure)
	}
	const maxReply = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(data) > maxReply {
		return unavailable(relayFailure)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		var refusal struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &refusal) != nil || refusal.Error == "" || len(refusal.Error) > 512 || strings.ContainsFunc(refusal.Error, unicode.IsControl) {
			return unavailable(relayFailure)
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: refusal.Error}
	}
	if err = json.Unmarshal(data, out); err != nil {
		return unavailable(relayFailure)
	}
	return nil
}
