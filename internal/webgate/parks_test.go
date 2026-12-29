package webgate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type parkBackend struct {
	historyBackend
	req   protocol.ParkExportRequest
	image string
	size  int64
	err   error
}

func (b *parkBackend) ParkExport(_ context.Context, req protocol.ParkExportRequest) (io.ReadCloser, protocol.ParkExport, error) {
	b.req = req
	if b.err != nil {
		return nil, protocol.ParkExport{}, b.err
	}
	return io.NopCloser(strings.NewReader(b.image)), protocol.ParkExport{Size: b.size}, nil
}

func parkExport(t *testing.T, backend Backend, path, body string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var authorization string
	g, err := New(Config{Authorize: func(r *http.Request, _ bool) (Backend, *Refusal) {
		authorization = r.Header.Get("Authorization")
		return backend, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = g.Close() }()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec, authorization
}

// The export is a download the browser saves, never a page it renders: the
// bearer comes from the form body, the checkout and manifest from the path,
// and the answer is an attachment of exactly the announced length.
func TestParkExportIsAnAttachmentOfTheAnnouncedLength(t *testing.T) {
	backend := &parkBackend{image: "raw image", size: 9}
	rec, authorization := parkExport(t, backend, "/api/runs/run-1/parks/run-1-r1/abc123", "token=secret")
	if rec.Code != http.StatusOK || rec.Body.String() != "raw image" || authorization != "Bearer secret" {
		t.Fatalf("export = %d %q with authorization %q", rec.Code, rec.Body.String(), authorization)
	}
	if want := (protocol.ParkExportRequest{RunID: "run-1", ParkRef: protocol.ParkRef{Checkout: "run-1-r1", Manifest: "abc123"}}); backend.req != want {
		t.Fatalf("backend asked for %+v, want %+v", backend.req, want)
	}
	for header, want := range map[string]string{
		"Content-Disposition":     `attachment; filename="parked-checkout-run-1-r1.raw"`,
		"Content-Length":          "9",
		"Content-Type":            "application/octet-stream",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           "no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Fatalf("%s = %q, want %q", header, got, want)
		}
	}
}

// The server's refusal reaches the browser as it was given, and a stream
// that ends before the announced length aborts the response.
func TestParkExportRefusalAndShortStream(t *testing.T) {
	refused := &protocol.Error{Code: protocol.CodeDenied, Message: "only the member who owns session run-1 may"}
	rec, _ := parkExport(t, &parkBackend{err: refused}, "/api/runs/run-1/parks/run-1/abc123", "token=secret")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), refused.Message) {
		t.Fatalf("refused export = %d %q", rec.Code, rec.Body.String())
	}
	rec, _ = parkExport(t, &historyBackend{}, "/api/runs/run-1/parks/run-1/abc123", "token=secret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("export through a gateway with no park stream = %d, want 404", rec.Code)
	}
	defer func() {
		if aborted, _ := recover().(error); !errors.Is(aborted, http.ErrAbortHandler) {
			t.Fatalf("a short stream ended with %v, want the response aborted", aborted)
		}
	}()
	parkExport(t, &parkBackend{image: "raw", size: 9}, "/api/runs/run-1/parks/run-1/abc123", "token=secret")
}

func TestParkExportAcceptsOneFormToken(t *testing.T) {
	backend := &parkBackend{}
	rec, authorization := parkExport(t, backend, "/api/runs/run-1/parks/run-1/abc123", "token=first&token=second")
	if rec.Code != http.StatusBadRequest || authorization != "" || backend.req.RunID != "" {
		t.Fatalf("ambiguous export form reached backend or returned %d", rec.Code)
	}
}
