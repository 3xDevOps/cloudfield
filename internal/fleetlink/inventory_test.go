package fleetlink

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	inventoryv1 "github.com/3xDevOps/cloudfield/wire/inventory/v1"
)

// An inventory exchange made with a certificate shows it on every message,
// to the pinned service at the two paths it was given. One made without a
// certificate reaches no service that asks for one, and none is made for
// a certificate with no key.
func TestInventoryAsShowsTheWorkersCertificate(t *testing.T) {
	const requestPath, partPath = "/test/inventory/request", "/test/inventory/part"
	key := testKey(7)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	shown := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}

	type message struct {
		path string
		peer ed25519.PublicKey
	}
	seen := make(chan message, 4)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _ := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		seen <- message{r.URL.Path, peer}
		_, _ = w.Write([]byte("{}"))
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	e := Endpoint{URL: srv.URL, Pin: pinPrefix + base64.RawURLEncoding.EncodeToString(sum[:])}

	exchange, err := e.InventoryAs(shown, requestPath, partPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = exchange.Request(t.Context(), inventoryv1.RequestBody{WorkerID: testWorker}); err != nil {
		t.Fatalf("a request that shows the worker's certificate: %v", err)
	}
	if _, err = exchange.Part(t.Context(), inventoryv1.PartBody{}); err != nil {
		t.Fatalf("a part that shows the worker's certificate: %v", err)
	}
	for _, want := range []string{requestPath, partPath} {
		got := <-seen
		if got.path != want || !got.peer.Equal(key.Public()) {
			t.Errorf("the service took a message at %s from the key %x, want %s from the worker's", got.path, got.peer, want)
		}
	}

	plain, err := e.Inventory(requestPath, partPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = plain.Request(t.Context(), inventoryv1.RequestBody{WorkerID: testWorker}); err == nil {
		t.Error("a request that shows no certificate was answered by a service that asks for one")
	}
	select {
	case got := <-seen:
		t.Errorf("the service took a message at %s that showed no certificate", got.path)
	default:
	}

	if _, err = e.InventoryAs(tls.Certificate{}, requestPath, partPath); err == nil {
		t.Error("an exchange was made with no certificate to show")
	}
	if _, err = e.InventoryAs(tls.Certificate{Certificate: [][]byte{der}}, requestPath, partPath); err == nil {
		t.Error("an exchange was made with a certificate and no key for it")
	}
	if _, err = e.InventoryAs(shown, requestPath, "test/inventory/part"); err == nil {
		t.Error("an exchange was made for a path that is not one")
	}
}
