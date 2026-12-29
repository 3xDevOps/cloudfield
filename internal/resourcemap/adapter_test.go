package resourcemap

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workersample"
)

type inventoryV1 []workersample.Session

func (v inventoryV1) Sessions(context.Context) ([]workersample.Session, error) { return v, nil }

func TestV1Observe(t *testing.T) {
	const team teamkey.Key = "taaaaaaaaaaaa"
	const other teamkey.Key = "tbbbbbbbbbbbb"
	policy := &operator.Policy{Verified: func() (operator.Limits, bool) {
		return operator.Limits{VCPUs: 8, MemoryBytes: 20 << 30, DiskBytes: 60 << 30}, true
	}}
	local := operator.Limits{VCPUs: 10, DiskBytes: 50 << 30}
	helpers := map[VMKey][]HelperSample{}
	sessions := inventoryV1{{Team: other, ID: "a", Generation: 1, State: workersample.Awake, ReadUsage: func(context.Context) (workersample.Usage, error) {
		t.Fatal("unexpected read")
		return workersample.Usage{}, nil
	}}}
	reads := 0
	cpu := uint64(0)
	for _, id := range []string{"a", "b", "c"} {
		sessions = append(sessions, workersample.Session{Team: team, ID: id, Generation: 1, State: workersample.Awake, ReadUsage: func(context.Context) (workersample.Usage, error) {
			reads++
			return workersample.Usage{CPUUsec: &cpu, UnitInode: 1, MemoryBytes: counter(4 << 30), DiskBytes: counter(10 << 30)}, nil
		}})
		helpers[VMKey{team, id, 1}] = append(group(domain.RunID(id+"1"), .5, gib, gib), group(domain.RunID(id+"2"), .5, gib, gib)...)
	}
	var prev map[VMKey]Reading
	read := func(at time.Time) Map {
		m, next, err := Observe(t.Context(), team, policy, local, sessions, prev, helpers, at)
		if err != nil {
			t.Fatal(err)
		}
		prev = next
		return m
	}
	first := read(now.Add(-time.Minute))
	if first.CPU.Missing != 3 || first.CPU.Free.OK() {
		t.Fatal(first.CPU)
	}
	cpu = 120e6
	m := read(now)
	if reads != 6 || len(m.Blocks) != 3 || m.CPU.Used != 6 || m.Memory.Used != 12*gib || m.Disk.Used != 30*gib {
		t.Fatalf("reads %d totals %+v", reads, m)
	}
	near(t, "CPU", m.CPU.Free, 2)
	near(t, "memory", m.Memory.Free, 8*gib)
	near(t, "disk", m.Disk.Free, 20*gib)
	for _, b := range m.Blocks {
		if len(b.Parts) != 3 {
			t.Fatal(b.Parts)
		}
		near(t, "shared", b.Parts[2].CPU, 1)
	}
	sessions[1].Generation++
	sessions[2].ReadUsage = func(context.Context) (workersample.Usage, error) {
		return workersample.Usage{MemoryBytes: counter(0)}, workersample.ErrStale
	}
	sessions[3].ReadUsage = func(context.Context) (workersample.Usage, error) { return workersample.Usage{}, nil }
	m = read(now.Add(time.Second))
	if m.CPU.Missing != 3 || m.Memory.Missing != 2 || m.Disk.Missing != 2 || m.Memory.Free.OK() || len(m.Blocks[0].Parts) != 0 || len(m.Blocks[1].Parts) != 0 {
		t.Fatal(m)
	}
}
