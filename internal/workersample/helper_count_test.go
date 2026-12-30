package workersample

import (
	"strings"
	"testing"
)

func TestObserveHelperCount(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage Usage
		want  string
	}{
		{"disabled", Usage{MemoryBytes: u64(42)}, `"use":{"memory_bytes":42}`},
		{"zero", Usage{Helpers: u64(0), MemoryBytes: u64(42)}, `"helpers":0,"use":{"memory_bytes":42}`},
		{"no readings", Usage{}, `"use":{}`},
		{"count only", Usage{Helpers: u64(0)}, `"helpers":0,"use":{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := twoTeams()
			w.vms = []*fakeVM{{team: teamA, id: "a1", generation: 1, state: Awake, usage: tc.usage}}
			sample, gaps := observe(t, w.sampler(t))
			if len(gaps) != 1 || gaps[0] != (Gap{Source: SourceReserve}) {
				t.Fatalf("unexpected gaps: %+v", gaps)
			}
			want := `{"vm_id":"a1","state":"awake",` + tc.want + `}`
			if got := encode(t, sample); !strings.Contains(got, want) {
				t.Errorf("want %s in %s", want, got)
			}
		})
	}
}
