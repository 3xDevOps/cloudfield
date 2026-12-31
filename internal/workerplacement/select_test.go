package workerplacement

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/fleetlink"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func asked() Request {
	return Request{
		Version: 1, Cell: "c1", Team: teamA, Controller: placementv1.ControllerName(public(seeded(2))), Epoch: 7,
		Session: "run-1", Generation: 1, Kind: "session", Class: "standard", Shape: placementv1.Shape{CPUMillis: 1500, MemoryBytes: 2 << 30},
		CreateID: "create0000000001", IssuedAt: signed.At(start), CreateBy: signed.At(start.Add(placementv1.Life)), EndBy: signed.At(start.Add(time.Hour)),
	}
}

// answering is a selection service that answers every request with status
// and body, and keeps the last request it was sent.
func answering(t *testing.T, status int, body string) (Service, *string) {
	t.Helper()
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/test/select" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s as %q: %v", r.Method, r.URL.Path, r.Header.Get("Content-Type"), err)
		}
		got = string(raw)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return Service{client: srv.Client(), url: srv.URL + "/test/select"}, &got
}

func TestServicePostsTheRequestAndReadsTheSelection(t *testing.T) {
	r := asked()
	want := Reply{Statement: r.statement(workerX, 4), OrderRef: refX}
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	service, got := answering(t, http.StatusOK, string(body)+"\n")
	reply, err := service.Select(t.Context(), r)
	if err != nil || reply != want {
		t.Fatalf("Select = %+v, %v", reply, err)
	}
	statement, err := r.selected(reply)
	if err != nil || statement != want.Statement {
		t.Fatalf("the answer read is not the selection sent: %v", err)
	}
	sent := `{"v":1,"cell":"c1","team":"tabcdefghijkl","controller":"` + r.Controller + `","epoch":7,` +
		`"session":"run-1","generation":1,"kind":"session","class":"standard","shape":{"cpu_millis":1500,"memory_bytes":2147483648},` +
		`"create_id":"create0000000001","issued_at":"2027-01-15T08:00:00Z","create_by":"2027-01-15T08:01:00Z","end_by":"2027-01-15T09:00:00Z"}`
	if *got != sent {
		t.Fatalf("the service was sent\n%s, want\n%s", *got, sent)
	}
}

func TestServiceReadsARefusalByItsStatus(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusBadRequest:          ErrMalformed,
		http.StatusForbidden:           ErrDenied,
		http.StatusConflict:            ErrConflict,
		http.StatusServiceUnavailable:  ErrUnavailable,
		http.StatusInternalServerError: ErrUnanswered,
		http.StatusAccepted:            ErrUnanswered,
		http.StatusFound:               ErrUnanswered,
	} {
		body, err := json.Marshal(Reply{Statement: asked().statement(workerX, 4), OrderRef: refX})
		if err != nil {
			t.Fatal(err)
		}
		service, _ := answering(t, status, string(body))
		reply, err := service.Select(t.Context(), asked())
		if !errors.Is(err, want) || reply != (Reply{}) {
			t.Errorf("Select answered HTTP %d = %+v, %v", status, reply, err)
		}
	}
}

func TestServiceTakesOnlyAWholeSelectionForAnAnswer(t *testing.T) {
	whole, err := json.Marshal(Reply{Statement: asked().statement(workerX, 4), OrderRef: refX})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"nothing":            "",
		"half an answer":     string(whole[:len(whole)/2]),
		"an unknown field":   `{"grant":"x",` + string(whole[1:]),
		"a field of a grant": strings.Replace(string(whole), `"statement":{`, `"statement":{"grant_id":"x",`, 1),
		"two answers":        string(whole) + string(whole),
		"a long answer":      strings.Replace(string(whole), refX, strings.Repeat("1", maxReply), 1),
	} {
		service, _ := answering(t, http.StatusOK, body)
		var reply Reply
		if reply, err = service.Select(t.Context(), asked()); !errors.Is(err, ErrUnanswered) || reply != (Reply{}) {
			t.Errorf("Select answered %s = %+v, %v", name, reply, err)
		}
	}
	gone, _ := answering(t, http.StatusOK, string(whole))
	gone.url = "http://127.0.0.1:1/test/select"
	if _, err = gone.Select(t.Context(), asked()); !errors.Is(err, ErrUnanswered) {
		t.Errorf("Select with no service = %v", err)
	}
}

func TestEditorHoldReleaseRequiresExactReply(t *testing.T) {
	req := Reservation{Request: asked(), Spec: refY}.holdRequest()
	for name, body := range map[string]string{
		"empty": "", "incomplete": "{", "null": "null", "array": "[]",
		"field": `{"released":true}`, "two objects": "{}{}", "junk": "{}x",
		"closing brace": "{}}", "closing bracket": "{}]",
		"leading space": " {}", "inner space": "{ }", "newline": "{}\n",
		"oversize": "{}" + strings.Repeat(" ", maxReply),
	} {
		service, _ := answering(t, http.StatusOK, body)
		holder := editorHoldService{Service: service, release: service.url}
		if err := holder.releaseEditorHold(t.Context(), req); !errors.Is(err, ErrUnanswered) {
			t.Errorf("release answered with %s = %v", name, err)
		}
	}
	for status, want := range map[int]error{
		http.StatusForbidden: ErrDenied, http.StatusConflict: ErrConflict, http.StatusServiceUnavailable: ErrUnavailable,
		http.StatusAccepted: ErrUnanswered, http.StatusNoContent: ErrUnanswered, http.StatusFound: ErrUnanswered,
	} {
		service, _ := answering(t, status, "{}")
		holder := editorHoldService{Service: service, release: service.url}
		if err := holder.releaseEditorHold(t.Context(), req); !errors.Is(err, want) {
			t.Errorf("release answered HTTP %d = %v", status, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "3")
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(srv.Close)
	holder := editorHoldService{Service: Service{client: srv.Client()}, release: srv.URL}
	if err := holder.releaseEditorHold(t.Context(), req); !errors.Is(err, ErrUnanswered) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("release with a truncated reply = %v", err)
	}
}

// shown is a certificate of key's own making, as a controller shows one.
func shown(t *testing.T, key ed25519.PrivateKey) tls.Certificate {
	t.Helper()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: start, NotAfter: start.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func pinnedService(t *testing.T, handler http.Handler) fleetlink.Endpoint {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	return fleetlink.Endpoint{URL: srv.URL, Pin: "sha256:" + base64.RawURLEncoding.EncodeToString(sum[:])}
}

// A service made with At shows the controller's certificate to the
// service with the pinned key, and asks nothing of any other machine: not
// one with another key, and not one a redirect names.
func TestAtAsksOnlyThePinnedServiceAndShowsItsCertificate(t *testing.T) {
	key := seeded(2)
	body, err := json.Marshal(Reply{Statement: asked().statement(workerX, 4), OrderRef: refX})
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan ed25519.PublicKey, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("/test/select", func(w http.ResponseWriter, r *http.Request) {
		peer, _ := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		seen <- peer
		_, _ = w.Write(body)
	})
	mux.Handle("/test/moved", http.RedirectHandler("/test/select", http.StatusTemporaryRedirect))
	e := pinnedService(t, mux)

	service, err := At(e, shown(t, key), "/test/select")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := service.Select(t.Context(), asked())
	if err != nil || reply.OrderRef != refX {
		t.Fatalf("Select = %+v, %v", reply, err)
	}
	if peer := <-seen; !peer.Equal(public(key)) {
		t.Fatalf("the service was shown the key %x", peer)
	}

	moved, err := At(e, shown(t, key), "/test/moved")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = moved.Select(t.Context(), asked()); !errors.Is(err, ErrUnanswered) {
		t.Errorf("Select answered with a redirect = %v", err)
	}
	e.Pin = "sha256:" + base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size))
	other, err := At(e, shown(t, key), "/test/select")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.Select(t.Context(), asked()); !errors.Is(err, ErrUnanswered) {
		t.Errorf("Select of a service with another key = %v", err)
	}
	if len(seen) != 0 {
		t.Error("a request reached a service it was not for")
	}
	for _, path := range []string{"", "test/select", "/test/select?worker=w1", "/test/select#x"} {
		if _, err = At(e, shown(t, key), path); err == nil {
			t.Errorf("At took the path %q", path)
		}
	}
}

// Reservations kept in a directory are read back as they were kept, by a
// controller that starts again, each under its own team, session and
// generation.
func TestDirKeepsReservationsAcrossARestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reservations")
	first := Reservation{Revision: 1, Operator: "o", Request: asked()}
	other := Reservation{Revision: 1, Operator: "o", Request: asked(), Worker: workerY, Seq: 2, OrderRef: refY}
	other.Request.Team, other.Request.CreateID = teamB, "create0000000002"
	if _, ok, err := Dir(dir).Load(first.key()); ok || err != nil {
		t.Fatalf("Load from no directory = %v, %v", ok, err)
	}
	for _, r := range []Reservation{first, other} {
		if err := Dir(dir).Save(r); err != nil {
			t.Fatal(err)
		}
	}
	first.Revision, first.Worker, first.Seq, first.OrderRef = 2, workerX, 4, refX
	first.Admit, first.Create, first.Boot = 1, Call{ID: "c", Seq: 2, State: Sent}, Call{ID: "b", Seq: 3}
	if err := Dir(dir).Save(first); err != nil {
		t.Fatal(err)
	}
	for _, want := range []Reservation{first, other} {
		got, ok, err := Dir(dir).Load(want.key())
		if err != nil || !ok || got != want {
			t.Errorf("team %s's reservation = %+v, %v, %v", want.Request.Team, got, ok, err)
		}
	}
	later := first.key()
	later.Generation = 2
	if _, ok, err := Dir(dir).Load(later); ok || err != nil {
		t.Errorf("Load of a generation never reserved = %v, %v", ok, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("the directory holds %d files with its lock, %v", len(entries), err)
	}
}

// A reservation is kept only at the revision that follows the one stored:
// a Save of what another Save has since replaced, by this controller or
// another started on the same directory, keeps nothing.
func TestDirKeepsOnlyTheRevisionThatFollows(t *testing.T) {
	dir := Dir(t.TempDir())
	r := Reservation{Operator: "o", Request: asked()}
	for _, revision := range []int64{0, 2} {
		r.Revision = revision
		if err := dir.Save(r); !errors.Is(err, ErrStale) {
			t.Fatalf("the first Save at revision %d = %v", revision, err)
		}
	}
	r.Revision = 1
	if err := dir.Save(r); err != nil {
		t.Fatal(err)
	}
	second := r
	second.Revision, second.Worker, second.Seq, second.OrderRef = 2, workerX, 4, refX
	if err := dir.Save(second); err != nil {
		t.Fatal(err)
	}
	stale := r
	stale.Revision, stale.Worker, stale.Seq, stale.OrderRef = 2, workerY, 4, refY
	for _, revision := range []int64{1, 2, 4} {
		stale.Revision = revision
		if err := dir.Save(stale); !errors.Is(err, ErrStale) {
			t.Errorf("Save at revision %d over revision 2 = %v", revision, err)
		}
	}
	if got, ok, err := dir.Load(r.key()); err != nil || !ok || got != second {
		t.Fatalf("the reservation = %+v, %v, %v", got, ok, err)
	}
}

// A file that holds another create's reservation, or one this build
// cannot read whole, is not a reservation.
func TestDirRefusesAReservationThatIsNotTheOneAsked(t *testing.T) {
	dir := Dir(t.TempDir())
	r := Reservation{Revision: 1, Operator: "o", Request: asked(), Worker: workerX, Seq: 4, OrderRef: refX}
	if err := dir.Save(r); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(dir.path(r.key()))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		of      func(*Key)
		content string
	}{
		"another operator's": {func(k *Key) { k.Operator = "p" }, string(kept)},
		"another cell's":     {func(k *Key) { k.Cell = "c2" }, string(kept)},
		"another team's":     {func(k *Key) { k.Team = teamB }, string(kept)},
		"another session's":  {func(k *Key) { k.Session = "run-2" }, string(kept)},
		"an unknown field":   {func(*Key) {}, `{"grant":"x",` + string(kept[1:])},
		"half a file":        {func(*Key) {}, string(kept[:len(kept)/2])},
	} {
		k := r.key()
		c.of(&k)
		if err = os.WriteFile(dir.path(k), []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, ok, loadErr := dir.Load(k)
		if loadErr == nil || ok || got != (Reservation{}) {
			t.Errorf("Load of %s reservation = %+v, %v, %v", name, got, ok, loadErr)
		}
	}
}
