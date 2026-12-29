package relay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

// TestRegionalProbeReasons probes a regional relay that answers its info
// on https://example.com, the host the test server's certificate names,
// and finds it up only when the answer is of this edge's key, for the
// listed origin, with the default port named or not, a clock within
// ClockSkew and no drain.
func TestRegionalProbeReasons(t *testing.T) {
	e := newEnv(t)
	var mu sync.Mutex
	var info edgeproto.RegionalInfo
	var offset time.Duration
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != edgeproto.PathRegionalInfo {
			http.NotFound(w, r)
			return
		}
		answer := info
		answer.Time = time.Now().Add(offset)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	e.r.probe = &http.Client{Transport: tr}

	fingerprint := edgeproto.EdgeKeyFingerprint(e.r.pub)
	good := func(f func(*edgeproto.RegionalInfo)) edgeproto.RegionalInfo {
		i := edgeproto.RegionalInfo{Origin: "https://example.com", Fingerprint: fingerprint}
		if f != nil {
			f(&i)
		}
		return i
	}
	for _, tt := range []struct {
		name, listed string
		info         edgeproto.RegionalInfo
		status       int
		want         string
	}{
		{"up", "https://example.com", good(nil), http.StatusOK, ""},
		{"up, the relay naming port 443", "https://example.com", good(func(i *edgeproto.RegionalInfo) { i.Origin = "https://example.com:443" }), http.StatusOK, ""},
		{"up, the relay naming its host in capitals", "https://example.com", good(func(i *edgeproto.RegionalInfo) { i.Origin = "https://EXAMPLE.com" }), http.StatusOK, ""},
		{"listed with another port", "https://example.com:8443", good(nil), http.StatusOK, `other origin: the relay serves "https://example.com"`},
		{"another relay's origin", "https://example.com", good(func(i *edgeproto.RegionalInfo) { i.Origin = "https://relay2.example.com" }), http.StatusOK, "other origin"},
		{"another edge's key", "https://example.com", good(func(i *edgeproto.RegionalInfo) { i.Fingerprint = "SHA256:other" }), http.StatusOK,
			`other edge key: the relay holds "SHA256:other", this edge's is ` + fingerprint},
		{"draining", "https://example.com", good(func(i *edgeproto.RegionalInfo) { i.Draining = true }), http.StatusOK, "draining"},
		{"refusing", "https://example.com", good(nil), http.StatusServiceUnavailable, "GET https://example.com/v1/relay answered 503 Service Unavailable"},
		{"up, the relay holding this edge's key second", "https://example.com",
			good(func(i *edgeproto.RegionalInfo) {
				i.Fingerprint, i.Fingerprints = "SHA256:other", []string{"SHA256:other", fingerprint}
			}), http.StatusOK, ""},
		{"two keys, neither this edge's", "https://example.com",
			good(func(i *edgeproto.RegionalInfo) {
				i.Fingerprint, i.Fingerprints = "SHA256:other", []string{"SHA256:other", "SHA256:third"}
			}), http.StatusOK,
			`other edge key: the relay holds "SHA256:other" and "SHA256:third", this edge's is ` + fingerprint},
		{"two keys, this edge's only in the field older relays fill", "https://example.com",
			good(func(i *edgeproto.RegionalInfo) { i.Fingerprints = []string{"SHA256:other", "SHA256:third"} }), http.StatusOK,
			`other edge key: the relay holds "SHA256:other" and "SHA256:third", this edge's is ` + fingerprint},
	} {
		mu.Lock()
		info, status = tt.info, tt.status
		mu.Unlock()
		_, err := e.r.probeRegional(t.Context(), tt.listed)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: probe = %v, want %q", tt.name, err, tt.want)
		}
	}
	for _, tt := range []struct {
		name   string
		offset time.Duration
	}{
		{"clock ahead", edgeproto.ClockSkew + 15*time.Second},
		{"clock behind", -edgeproto.ClockSkew - 15*time.Second},
	} {
		mu.Lock()
		info, status, offset = good(nil), http.StatusOK, tt.offset
		mu.Unlock()
		_, err := e.r.probeRegional(t.Context(), "https://example.com")
		var skew time.Duration
		if err != nil {
			reported, _, _ := strings.Cut(strings.TrimPrefix(err.Error(), "clock off by "), ",")
			skew, _ = time.ParseDuration(reported)
		}
		if skew.Abs() <= edgeproto.ClockSkew || (skew > 0) != (tt.offset > 0) ||
			!strings.HasSuffix(err.Error(), ", more than "+edgeproto.ClockSkew.String()+": set the clocks of the relay and the edge") {
			t.Errorf("%s: probe = %v, want the clock off by more than %s, in the direction of %s", tt.name, err, edgeproto.ClockSkew, tt.offset)
		}
	}
}

// TestRegionalProbeBoundsHeaders probes a regional relay whose info is of
// this edge but comes with more than 64 KiB of headers: it is down.
func TestRegionalProbeBoundsHeaders(t *testing.T) {
	e := newEnv(t)
	fingerprint := edgeproto.EdgeKeyFingerprint(e.r.pub)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Padding", strings.Repeat("x", 100<<10))
		_ = json.NewEncoder(w).Encode(edgeproto.RegionalInfo{Origin: "http://" + r.Host, Fingerprint: fingerprint, Time: time.Now()})
	}))
	defer srv.Close()
	if _, err := e.r.probeRegional(t.Context(), srv.URL); err == nil || !strings.Contains(err.Error(), "headers exceeded") {
		t.Fatalf("probe = %v", err)
	}
}

// TestRegionalProbeLeavesNoConnectionToAStalledRelay probes, three times,
// a regional relay that accepts TCP and never answers the TLS handshake:
// once the probes give up, no connection to it stays open.
func TestRegionalProbeLeavesNoConnectionToAStalledRelay(t *testing.T) {
	e := newEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var open, accepted atomic.Int64
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			open.Add(1)
			accepted.Add(1)
			go func() {
				_, _ = io.Copy(io.Discard, c)
				_ = c.Close()
				open.Add(-1)
			}()
		}
	}()
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		_, err = e.r.probeRegional(ctx, "https://"+ln.Addr().String())
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("probe = %v, want the deadline exceeded", err)
		}
	}
	eventually(t, "no connection to the stalled relay left open", func() bool {
		return accepted.Load() == 3 && open.Load() == 0
	})
}

// TestRegionalRelaysListedProbedAndChosen lists a regional relay and one
// that is gone: every ready lists both, probes mark each up or down with
// the reason, and a server's Home counts it under the relay it names
// when the edge lists that relay, and under none otherwise.
func TestRegionalRelaysListedProbedAndChosen(t *testing.T) {
	var fingerprint atomic.Pointer[string]
	var draining atomic.Bool
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp := fingerprint.Load()
		if fp == nil {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(edgeproto.RegionalInfo{Origin: "http://" + r.Host, Fingerprint: *fp, Time: time.Now(), Draining: draining.Load()})
	}))
	defer fake.Close()
	gone := httptest.NewServer(nil)
	gone.Close()
	e := newEnvWith(t, 0, &fakeEgress{months: map[string]int64{}}, fake.URL, gone.URL)

	a := enroll(t, e, newSigner(t))
	if !slices.Equal(a.ready.RegionalRelays, []string{fake.URL, gone.URL}) {
		t.Fatalf("ready lists %v", a.ready.RegionalRelays)
	}
	state := func(i int) Regional { return e.r.Metrics().Regionals[i] }
	eventually(t, "the probe at start", func() bool {
		return strings.Contains(state(0).Reason, "answered 503") && strings.Contains(state(1).Reason, "connection refused")
	})
	if g := state(1); g.State != RegionalDown {
		t.Fatalf("relay that is gone: %+v", g)
	}
	fp := edgeproto.EdgeKeyFingerprint(e.r.pub)
	fingerprint.Store(&fp)
	for _, step := range []struct {
		draining bool
		want     Regional
	}{
		{false, Regional{Origin: fake.URL, State: RegionalUp}},
		{true, Regional{Origin: fake.URL, State: RegionalDown, Reason: "draining"}},
		{false, Regional{Origin: fake.URL, State: RegionalUp}},
	} {
		draining.Store(step.draining)
		e.r.probeRegionals()
		if got := state(0); got != step.want {
			t.Fatalf("draining %v: %+v, want %+v", step.draining, got, step.want)
		}
	}

	for _, tt := range []struct {
		home string
		want []int
	}{
		{fake.URL, []int{1, 0}},
		{"https://elsewhere.example.test", []int{0, 0}},
		{gone.URL, []int{0, 1}},
		{"", []int{0, 0}},
	} {
		a.send(t, edgeproto.Home{RegionalRelay: tt.home})
		eventually(t, "servers by regional relay after home "+tt.home, func() bool {
			return slices.Equal([]int{state(0).Servers, state(1).Servers}, tt.want)
		})
	}
	if m := e.r.Metrics(); m.UnclaimedServers != 1 {
		t.Fatalf("the server's control channel did not stay: %+v", m)
	}
}
