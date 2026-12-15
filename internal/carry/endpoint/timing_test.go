package endpoint

import (
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// randomCommit writes size incompressible bytes in dir and commits them
// with git, which runs a git command in dir.
func randomCommit(tb testing.TB, dir string, git func(args ...string), size int) {
	tb.Helper()
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), b, 0o644); err != nil {
		tb.Fatal(err)
	}
	git("add", "-A")
	git("commit", "--quiet", "-m", fmt.Sprintf("%d random bytes", size))
}

// pushTimes pushes one commit of size bytes to the forge directly and one
// through the endpoint, and returns how long each took.
func pushTimes(tb testing.TB, e *env, direct string, n, size int) (time.Duration, time.Duration) {
	tb.Helper()
	randomCommit(tb, direct, func(args ...string) { hostGit(tb, e.f, direct, args...) }, size)
	start := time.Now()
	hostGit(tb, e.f, direct, "push", "--quiet", "origin", fmt.Sprintf("HEAD:refs/heads/direct-%d", n))
	directTime := time.Since(start)

	randomCommit(tb, e.work, func(args ...string) { e.git(tb, e.work, args...) }, size)
	start = time.Now()
	if out, err := e.push("origin", "HEAD:"+testBranch); err != nil {
		tb.Fatalf("push through the endpoint: %v\n%s", err, out)
	}
	return directTime, time.Since(start)
}

// sessionRepoBytes is the disk the session's repository uses beyond the
// workspace repository it borrows from.
func sessionRepoBytes(tb testing.TB, e *env) int64 {
	tb.Helper()
	var total int64
	err := filepath.WalkDir(e.h.repoPath(testRun, testWS), func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return total
}

func directClone(tb testing.TB, e *env) string {
	tb.Helper()
	dir := filepath.Join(tb.TempDir(), "direct")
	hostGit(tb, e.f, "", "clone", "--quiet", e.f.GitURL(e.fullName), dir)
	return dir
}

// BenchmarkCarryPushThroughEndpoint compares a push through the endpoint
// with the same push straight to the fake forge.
func BenchmarkCarryPushThroughEndpoint(b *testing.B) {
	for _, size := range []int{1 << 20, 50 << 20, 500 << 20} {
		b.Run(fmt.Sprintf("%dMiB", size>>20), func(b *testing.B) {
			e := newEnv(b, envOptions{})
			direct := directClone(b, e)
			var directTotal, endpointTotal time.Duration
			n := 0
			for b.Loop() {
				d, p := pushTimes(b, e, direct, n, size)
				directTotal, endpointTotal = directTotal+d, endpointTotal+p
				n++
			}
			b.ReportMetric(float64(directTotal.Nanoseconds())/float64(n), "direct-ns/op")
			b.ReportMetric(float64(endpointTotal.Nanoseconds())/float64(n), "endpoint-ns/op")
			b.ReportMetric(float64(endpointTotal)/float64(directTotal), "ratio")
			b.ReportMetric(float64(sessionRepoBytes(b, e)), "session-repo-bytes")
		})
	}
}

// TestCarryPushTimingRecorded writes the time of a push through the
// endpoint against a direct push to the test's output.
func TestCarryPushTimingRecorded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, envOptions{})
	direct := directClone(t, e)
	d, p := pushTimes(t, e, direct, 0, 1<<20)
	t.Logf("carry push timing, 1 MiB: direct %s, through the endpoint %s, ratio %.2f, session repository %d bytes",
		d, p, float64(p)/float64(d), sessionRepoBytes(t, e))
}
