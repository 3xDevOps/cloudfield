package fleetlink

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClientWithCertificateRequiresEachHandshake(t *testing.T) {
	var requests atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS == nil || r.TLS.DidResume || len(r.TLS.PeerCertificates) == 0 {
			t.Error("request without a fresh client certificate")
			return
		}
		_, _ = w.Write(r.TLS.PeerCertificates[0].Raw)
	})
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	e := Endpoint{URL: srv.URL, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])}
	if _, err := e.ClientWithCertificate(nil); err == nil {
		t.Fatal("accepted a nil certificate source")
	}

	var current atomic.Pointer[tls.Certificate]
	failed := errors.New("certificate unavailable")
	client, err := e.ClientWithCertificate(func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		if info == nil || info.Version != tls.VersionTLS13 {
			t.Error("missing TLS 1.3 certificate request")
		}
		cert := current.Load()
		if cert == nil {
			return nil, failed
		}
		return cert, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		der, key := selfSigned(t)
		current.Store(&tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
		resp, getErr := client.Get(e.URL)
		if getErr != nil {
			t.Fatal(getErr)
		}
		got, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil || !bytes.Equal(got, der) {
			t.Fatalf("the service did not receive the current certificate: %v", readErr)
		}
	}
	// Both httptest servers use the same pinned key. This one never asks.
	silent := httptest.NewTLSServer(handler)
	t.Cleanup(silent.Close)
	plain := httptest.NewServer(handler)
	t.Cleanup(plain.Close)
	for _, url := range []string{silent.URL, plain.URL} {
		if resp, getErr := client.Get(url); getErr == nil {
			_ = resp.Body.Close()
			t.Error("sent a request without client authentication")
		}
	}
	current.Store(nil)
	if resp, getErr := client.Get(e.URL); getErr == nil {
		_ = resp.Body.Close()
		t.Fatal("sent a request after the source failed")
	} else if !errors.Is(getErr, failed) {
		t.Fatalf("lost the source error: %v", getErr)
	}
	if requests.Load() != 2 {
		t.Fatalf("the services received %d requests, want two", requests.Load())
	}
}

func TestClientWithCertificateRefusesMissingCredentialsAndWrongPin(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a request reached the service")
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	e := Endpoint{URL: srv.URL, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])}
	der, key := selfSigned(t)
	for _, cert := range []*tls.Certificate{nil, {}, {PrivateKey: key}, {Certificate: [][]byte{der}}} {
		client, err := e.ClientWithCertificate(func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return cert, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := client.Get(e.URL); err == nil {
			_ = resp.Body.Close()
			t.Error("accepted an incomplete client certificate")
		}
	}
	sum[0] ^= 1
	e.Pin = pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])
	client, err := e.ClientWithCertificate(func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		t.Error("asked for a certificate for the wrong pin")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Get(e.URL); err == nil {
		_ = resp.Body.Close()
		t.Fatal("accepted the wrong pin")
	} else if !errors.Is(err, errWrongKey) {
		t.Fatalf("wrong pin: %v", err)
	}
}
