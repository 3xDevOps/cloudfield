package workerplacement

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

// Parts that are not switched on make nothing, whatever else they hold,
// and parts switched on without the controller's links or a directory for
// its reservations make no Placer either.
func TestComposeMakesNothingUnlessItIsSwitchedOnAndWhole(t *testing.T) {
	s := newSite(t)
	parts := Parts[*machine]{Scope: s.scope(teamA), Key: s.key, Reservations: Dir(t.TempDir()), Path: "/test/select"}
	if p, err := Compose(parts); !errors.Is(err, ErrOff) || p != nil {
		t.Fatalf("Compose of parts that are off = %v, %v", p, err)
	}
	parts.On = true
	if p, err := Compose(parts); err == nil || errors.Is(err, ErrOff) || p != nil {
		t.Fatalf("Compose with no links = %v, %v", p, err)
	}
}

func TestComposeEditorHoldRelease(t *testing.T) {
	editor, want := newSite(t).editorPlacer(newHolds())
	cfg := editor.cfg
	var current atomic.Pointer[tls.Certificate]
	var held atomic.Pointer[[]byte]
	endpoint := pinnedService(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("release sent %s %s as %q", r.Method, r.URL, r.Header.Get("Content-Type"))
		}
		if cert := current.Load(); cert == nil || !bytes.Equal(r.TLS.PeerCertificates[0].Raw, cert.Certificate[0]) {
			t.Error("release did not show the current certificate")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if r.URL.RequestURI() == "/test/hold" {
			held.Store(&raw)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if original := held.Load(); r.URL.RequestURI() != "/test/give-back" || original == nil || !bytes.Equal(raw, *original) {
			t.Error("release did not repeat the original hold request")
		}
		_, _ = io.WriteString(w, "{}")
	}))
	parts := Parts[*machine]{
		On: true, Scope: cfg.Scope, Key: cfg.Key, Service: endpoint, Path: "/test/select",
		HoldPath: "/test/hold", FinalizePath: "/test/finalize",
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return current.Load(), nil },
		Reservations:         Dir(t.TempDir()), Links: new(workeradmission.Links[*machine]),
		Limits: cfg.Limits, Unused: cfg.Unused, Called: cfg.Called, Now: cfg.Now, Check: cfg.check,
	}
	ordinary, err := Compose(parts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ordinary.cfg.Holder.(editorReleaser); ok {
		t.Fatal("service can release editor holds without a release path")
	}
	parts.ReleaseHoldPath = "/test/give-back"
	for name, change := range map[string]func(*Parts[*machine]){
		"no hold":         func(p *Parts[*machine]) { p.HoldPath = "" },
		"no finalize":     func(p *Parts[*machine]) { p.FinalizePath = "" },
		"neither":         func(p *Parts[*machine]) { p.HoldPath, p.FinalizePath = "", "" },
		"hold path":       func(p *Parts[*machine]) { p.ReleaseHoldPath = p.HoldPath },
		"relative path":   func(p *Parts[*machine]) { p.ReleaseHoldPath = "release" },
		"query":           func(p *Parts[*machine]) { p.ReleaseHoldPath += "?other" },
		"fragment":        func(p *Parts[*machine]) { p.ReleaseHoldPath += "#other" },
		"direct selector": func(p *Parts[*machine]) { p.Selector = cfg.Selector },
		"direct holder":   func(p *Parts[*machine]) { p.Holder = cfg.Holder },
		"both direct":     func(p *Parts[*machine]) { p.Selector, p.Holder = cfg.Selector, cfg.Holder },
	} {
		bad := parts
		change(&bad)
		if p, composeErr := Compose(bad); composeErr == nil || p != nil {
			t.Errorf("Compose accepted %s", name)
		}
	}
	p, err := Compose(parts)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.cfg.Holder.(Releaser); ok {
		t.Fatal("ordinary Abandon can call the editor release path")
	}
	first := shown(t, seeded(1))
	current.Store(&first)
	if _, err = p.Select(t.Context(), want, vmSpec()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("hold = %v", err)
	}
	current.Store(nil)
	if err = p.ReleaseEditorHold(t.Context(), want, vmSpec()); !errors.Is(err, ErrUnanswered) {
		t.Errorf("release with no current certificate = %v", err)
	}
	for _, seed := range []byte{2, 3} {
		cert := shown(t, seeded(seed))
		current.Store(&cert)
		if p, err = Compose(parts); err != nil {
			t.Fatal(err)
		}
		if err = p.ReleaseEditorHold(t.Context(), want, vmSpec()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReservationStoresImageDigestOnlyForCheckedDispatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check func(context.Context, Reservation) error
	}{
		{"joined machine", nil},
		{"checked worker", func(context.Context, Reservation) error { return nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newSite(t).holding(newHolds()).cfg
			dir := Dir(t.TempDir())
			p, err := Compose(Parts[*machine]{
				On: true, Scope: cfg.Scope, Key: cfg.Key, Selector: cfg.Selector, Holder: cfg.Holder,
				Reservations: dir, Links: new(workeradmission.Links[*machine]), Check: tc.check,
				Limits: cfg.Limits, Unused: cfg.Unused, Called: cfg.Called, Now: cfg.Now,
			})
			if err != nil {
				t.Fatal(err)
			}
			p.cfg.Authorized = cfg.Authorized
			spec := vmSpec()
			spec.ImageDigest = refX
			r, err := p.Select(t.Context(), wanted(), spec)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(dir.path(r.key()))
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err = json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if _, stored := fields["image_digest"]; stored != (tc.check != nil) {
				t.Fatalf("image_digest present = %v", stored)
			}
			saved, ok, err := dir.Load(r.key())
			if err != nil || !ok || (tc.check != nil && saved.ImageDigest != spec.ImageDigest) {
				t.Fatalf("reservation lost its image binding, err %v", err)
			}
			spec.ImageDigest = refY
			if _, err = p.Select(t.Context(), wanted(), spec); !errors.Is(err, ErrReserved) {
				t.Fatalf("changed image digest on retry = %v", err)
			}
		})
	}
}
