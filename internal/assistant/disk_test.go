package assistant

import (
	"testing"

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
