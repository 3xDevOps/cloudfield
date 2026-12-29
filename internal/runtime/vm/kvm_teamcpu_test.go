//go:build kvm

package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

type unitCPU struct {
	at              time.Time
	stat            sysstats.CgroupCPUStat
	usage, throttle bool
}

func readUnitCPU(dir string) unitCPU {
	// CgroupCPU leaves absent controller counters at zero.
	raw, err := os.ReadFile(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return unitCPU{}
	}
	st, err := sysstats.CgroupCPU(dir)
	if err != nil {
		return unitCPU{}
	}
	fields := "\n" + string(raw)
	return unitCPU{at: time.Now(), stat: st, usage: strings.Contains(fields, "\nusage_usec "), throttle: strings.Contains(fields, "\nthrottled_usec ")}
}

func (a unitCPU) comparison(b unitCPU) string {
	service, pressure, throttle := "unavailable", "unavailable", "unavailable"
	if d := b.at.Sub(a.at); a.usage && b.usage && d > 0 && b.stat.UsageUsec >= a.stat.UsageUsec {
		service = fmt.Sprintf("%.5f cores", float64(b.stat.UsageUsec-a.stat.UsageUsec)/1e6/d.Seconds())
	}
	if x, y := a.stat.PressureSomeUsec, b.stat.PressureSomeUsec; x != nil && y != nil && *y >= *x {
		pressure = fmt.Sprintf("%.0f us", *y-*x)
	}
	if a.throttle && b.throttle && b.stat.ThrottledUsec >= a.stat.ThrottledUsec {
		throttle = fmt.Sprintf("%d us", b.stat.ThrottledUsec-a.stat.ThrottledUsec)
	}
	return fmt.Sprintf("service %s, CPU pressure some %s, unit throttled %s", service, pressure, throttle)
}

func TestUnitCPUComparison(t *testing.T) {
	dir := t.TempDir()
	snapshot := func(stat, psi string, sec int64) unitCPU {
		for name, data := range map[string]string{"cpu.stat": stat, "cpu.pressure": psi} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		s := readUnitCPU(dir)
		s.at = time.Unix(sec, 0)
		return s
	}
	missing := readUnitCPU(dir)
	a := snapshot("usage_usec 10\nthrottled_usec 20\n", "some total=30\n", 0)
	b := snapshot("usage_usec 30000010\nthrottled_usec 25\n", "some total=37\n", 60)
	if got := a.comparison(b); got != "service 0.50000 cores, CPU pressure some 7 us, unit throttled 5 us" {
		t.Fatal(got)
	}
	for _, s := range []unitCPU{missing, snapshot("usage_usec 1\nthrottled_usec 2\n", "some total=3\n", 61), snapshot("user_usec 100\n", "some total=0\n", 62)} {
		if got := b.comparison(s); strings.Count(got, "unavailable") != 3 {
			t.Fatal(got)
		}
	}
}

func TestTeamEchoSummary(t *testing.T) {
	r := echoTimes{missing: 2}
	if got := r.summary(); got != "lost 2/2" {
		t.Fatal(got)
	}
	r.took = []time.Duration{time.Millisecond}
	if got := r.summary(); got != "lost 2/3, p95 1ms, longest 1ms" {
		t.Fatal(got)
	}
	for range 18 {
		r.took = append(r.took, 2*time.Millisecond)
	}
	r.took = append(r.took, 12*time.Millisecond)
	if got := r.summary(); got != "lost 2/22, p95 2ms, longest 12ms" {
		t.Fatal(got)
	}
}
