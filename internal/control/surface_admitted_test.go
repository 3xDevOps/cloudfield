package control

import (
	"testing"
	"time"
)

// TestSurfaceStatusAnswersWhileAnAdmittedMutationRuns: the holder reads at
// once while its admitted mutation, such as a page load, holds the surface,
// and a takeover still lands only after that mutation returned.
func TestSurfaceStatusAnswersWhileAnAdmittedMutationRuns(t *testing.T) {
	s := New(Config{})
	surface := Surface{Kind: SurfaceBrowser, ID: "browser", Incarnation: "one"}
	human := Principal{Kind: PrincipalMember, MemberID: "member"}
	held := acquireTestSurface(t, s, "run", surface, assistantOf, "card")
	running, release, done := make(chan struct{}), make(chan struct{}), make(chan time.Time, 1)
	go func() {
		_ = s.AdmitSurface("run", surface, assistantOf, "card", held.Generation, func() error {
			close(running)
			<-release
			done <- time.Now()
			return nil
		})
	}()
	<-running
	answered := make(chan SurfaceSnapshot, 1)
	go func() {
		status, _ := s.SurfaceStatus("run", surface)
		answered <- status
	}()
	select {
	case status := <-answered:
		if status.Principal != assistantOf || status.SessionID != "card" || status.Generation != held.Generation {
			t.Fatalf("status while the mutation runs = %+v", status)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("the status waited for the mutation")
	}
	taken := make(chan time.Time, 1)
	go func() {
		if _, _, err := s.AcquireSurface("run", surface, human, "tab", true, held.Generation, allowSurface); err != nil {
			t.Error(err)
		}
		taken <- time.Now()
	}()
	select {
	case <-taken:
		t.Fatal("the takeover landed while the mutation ran")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	returned, landed := <-done, <-taken
	if landed.Before(returned) {
		t.Fatal("the takeover landed before the mutation returned")
	}
	if status, _ := s.SurfaceStatus("run", surface); status.Principal != human {
		t.Fatalf("holder after the takeover = %+v", status)
	}
}
