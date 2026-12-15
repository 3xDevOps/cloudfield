package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// accessSession is the assistant's tool list with assistant-access on.
func accessSession(t *testing.T, call Call) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "aether", Version: "v0"}, nil)
	RegisterAssistant(srv, call, true)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// TestLoadIsSummarizedNotRaw: the load action turns system.stats' hour of
// samples into the latest one and the hour's min, average and max, keeps
// the ten busiest containers, and puts their titles under untrusted.
func TestLoadIsSummarizedNotRaw(t *testing.T) {
	f := newFake(t)
	stats := protocol.SystemStatsResult{Host: protocol.SystemHost{CPUCores: 8}}
	for i := range 720 {
		stats.Samples = append(stats.Samples, protocol.SystemHostSample{TMS: int64(i) * 5000, Load1: float64(i % 10),
			CPUUser: 10, CPUSystem: 5, MemoryAvailableBytes: uint64(1000 + i)})
	}
	for i := range 12 {
		stats.Containers = append(stats.Containers, protocol.SystemContainer{OwnerKind: "run", OwnerID: fmt.Sprintf("run-%d", i), Title: fmt.Sprintf("Title %d", i)})
	}
	f.answers[protocol.MethodSystemStats] = returns(stats)
	_, out := run(t, accessSession(t, f.call), "aether_server_state", map[string]any{"action": "load"})
	all, plain := jsonOf(t, out), trusted(t, out)
	for _, want := range []string{`"load1":{"avg":4.5,"max":9,"min":0}`, `"cpu_percent":{"avg":15,"max":15,"min":15}`,
		`"memory_available_bytes":{"avg":1359.5,"max":1719,"min":1000}`, `"sample_count":720`} {
		if !strings.Contains(plain, want) {
			t.Errorf("load = %s, want %s", plain, want)
		}
	}
	if strings.Contains(all, `"samples"`) || strings.Contains(all, "run-10") || strings.Contains(plain, "Title") ||
		!strings.Contains(jsonOf(t, out["untrusted"]), "Title 9") || len(all) > 4000 {
		t.Fatalf("load = %s (%d bytes); want no raw samples, ten containers and their titles only under untrusted", all, len(all))
	}
}

// TestNotesAreClippedAndUntrusted: the version action asks for the
// release notes, which are not signed, and returns their text, as the
// server cut it, only under untrusted, with cut saying it was cut.
func TestNotesAreClippedAndUntrusted(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodServerUpdateStatus] = returns(protocol.ServerUpdateStatusResult{ServerVersion: "v1.0.0", LatestVersion: "v1.1.0",
		Notes: &protocol.ReleaseNotes{Tag: "v1.1.0", Text: injection, Cut: true}})
	_, out := run(t, accessSession(t, f.call), "aether_server_state", map[string]any{"action": "version"})
	if calls := called(f, protocol.MethodServerUpdateStatus); len(calls) != 1 || calls[0].params != `{"notes":true}` {
		t.Fatalf("server.update_status calls = %+v, want one asking for the notes", calls)
	}
	plain := trusted(t, out)
	if strings.Contains(plain, injection) || !strings.Contains(plain, `"cut":true`) || !strings.Contains(plain, `"latest_version":"v1.1.0"`) ||
		jsonOf(t, out["untrusted"]) != `{"release_notes":"`+injection+`"}` {
		t.Fatalf("version = %s, want the notes' text only under untrusted", jsonOf(t, out))
	}
}
