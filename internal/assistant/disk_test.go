package assistant

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestStatusCarriesTheAssistantDisk(t *testing.T) {
	w := newIdleWorld(t)
	measure := &protocol.AssistantDisk{Bytes: 3 << 20, TotalBytes: 90 << 20, LimitBytes: 2 << 30, Parts: protocol.AssistantDiskParts{Home: 2 << 20, History: 1 << 20, Install: 87 << 20}, MeasuredAt: "2026-12-15T10:00:00Z"}
	w.host.disk = measure
	w.boot()
	st, err := w.svc.Status(t.Context(), w.member)
	if err != nil || st.Disk != nil {
		t.Fatalf("with the sandbox off, status disk = %+v, %v; want none", st.Disk, err)
	}
	w.svc.cfg.Sandbox = true
	st, err = w.svc.Status(t.Context(), w.member)
	if err != nil || st.Disk == nil || *st.Disk != *measure {
		t.Fatalf("with the sandbox on, status disk = %+v, %v; want %+v", st.Disk, err, measure)
	}
}

// endedLog is an item log a test plants as the conversation a reset ends.
const endedLog = `{"seq":1}` + "\n"

// measures records each MeasureAssistantDisk call, whether the ended item
// log was still on disk at it, under its own name or a kept one, and
// answers with err.
type measures struct {
	mu     sync.Mutex
	logged []bool
	err    error
}

func (m *measures) hook(w *queueWorld) func(domain.MemberID) error {
	return func(member domain.MemberID) error {
		path := w.svc.logPath(member)
		body, _ := os.ReadFile(path)
		kept, _ := filepath.Glob(path + keptSuffix + "*")
		m.mu.Lock()
		defer m.mu.Unlock()
		m.logged = append(m.logged, string(body) == endedLog || len(kept) > 0)
		return m.err
	}
}

func (m *measures) calls() []bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]bool(nil), m.logged...)
}

func TestAnAdapterEndMeasuresTheAssistantFiles(t *testing.T) {
	w := newIdleWorld(t)
	var got measures
	w.host.measure = got.hook(w)
	w.start()
	execs := w.host.started()
	if _, err := execs[len(execs)-1].Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(got.calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(got.calls()) == 0 {
		t.Fatal("the adapter ended with nothing queued and the Assistant's files were not measured")
	}
}

func TestNewConversationMeasuresAfterTheLogIsGone(t *testing.T) {
	w := newIdleWorld(t)
	var got measures
	w.host.measure = got.hook(w)
	w.start()
	if err := os.WriteFile(w.svc.logPath(w.member), []byte(endedLog), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(got.calls())
	if _, err := w.svc.Reset(t.Context(), w.member); err != nil {
		t.Fatal(err)
	}
	calls := got.calls()
	if len(calls) == before || calls[len(calls)-1] {
		t.Fatalf("measures %v after %d; want a last one after the ended item log was gone", calls, before)
	}

	row, err := w.svc.stored(t.Context(), w.member)
	if err != nil {
		t.Fatal(err)
	}
	got.mu.Lock()
	got.err = errors.New("measure failed")
	got.mu.Unlock()
	if _, err = w.svc.Reset(t.Context(), w.member); err == nil || !strings.Contains(err.Error(), "the new conversation started") || !strings.Contains(err.Error(), "measure failed") {
		t.Fatalf("reset with a failed measure = %v, want the reset stated and the measure's error", err)
	}
	after, err := w.svc.stored(t.Context(), w.member)
	if err != nil || after.Generation <= row.Generation {
		t.Fatalf("generation %d after the reset, from %d (%v); want it advanced", after.Generation, row.Generation, err)
	}
}
