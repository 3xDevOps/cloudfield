// Command fakegh is a stand-in for GitHub's OAuth and user API, for a
// proof run only. It serves HTTPS with a throwaway CA it writes to -ca,
// for github.com and api.github.com, which the edge's private /etc/hosts
// maps to -listen's address. The person "approving" at GitHub is chosen by
// the login query parameter the proof's browser adds to the authorize URL.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type user struct {
	ID    int64
	Login string
	Email string
}

var users = map[string]user{
	"alice": {1001, "alice", "alice@example.test"},
	"bob":   {1002, "bob", "bob@example.test"},
	"carol": {1003, "carol", "carol@example.test"},
}

func token() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func main() {
	listen := flag.String("listen", "127.77.0.1:443", "HTTPS listen address")
	caPath := flag.String("ca", "", "file to write the CA certificate to")
	pidPath := flag.String("pidfile", "", "file to write this process id to")
	flag.Parse()

	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "proof fake GitHub CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		log.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "github.com"},
		DNSNames:  []string{"github.com", "api.github.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o644); err != nil {
		log.Fatal(err)
	}

	var mu sync.Mutex
	type pending struct {
		challenge string
		u         user
	}
	codes := map[string]pending{}
	tokens := map[string]user{}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		u, ok := users[q.Get("login")]
		if !ok || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			http.Error(w, "unknown login or no S256 challenge", http.StatusBadRequest)
			return
		}
		code := token()
		mu.Lock()
		codes[code] = pending{q.Get("code_challenge"), u}
		mu.Unlock()
		back, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		log.Printf("authorize: %s approved for client_id %s", u.Login, q.Get("client_id"))
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		code := r.FormValue("code")
		mu.Lock()
		p, ok := codes[code]
		delete(codes, code)
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		good := ok && base64.RawURLEncoding.EncodeToString(sum[:]) == p.challenge
		t := token()
		if good {
			tokens[t] = p.u
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !good {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			log.Printf("access_token: refused a code")
			return
		}
		log.Printf("access_token: issued for %s", p.u.Login)
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": t, "token_type": "bearer", "scope": "user:email"})
	})
	who := func(r *http.Request) (user, bool) {
		mu.Lock()
		defer mu.Unlock()
		u, ok := tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		return u, ok
	}
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok {
			http.Error(w, "bad credentials", http.StatusUnauthorized)
			return
		}
		log.Printf("api %s /user: %s", r.Host, u.Login)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": u.ID, "login": u.Login, "name": u.Login})
	})
	mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, r *http.Request) {
		u, ok := who(r)
		if !ok {
			http.Error(w, "bad credentials", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"email": u.Email, "primary": true, "verified": true}})
	})

	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}}}
	if *pidPath != "" {
		if err := os.WriteFile(*pidPath, []byte(strings.TrimSpace(big.NewInt(int64(os.Getpid())).String())+"\n"), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("fake GitHub on https://%s (github.com, api.github.com)", *listen)
	log.Fatal(srv.ListenAndServeTLS("", ""))
}
