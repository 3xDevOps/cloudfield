package scheduler

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/cloudfield-ai/cloudfield/internal/control"
)

func TestSizeCheckLetsTerminalControlPersist(t *testing.T) {
	e := newKeptTerminalEnv(t)
	leases := control.New(control.Config{PersistSurface: e.sched.PersistDevelopmentLease})
	e.sched.cfg.Control = leases
	run, _ := e.launchFake(t, "terminal control")
	terminal := startTestTerminal(t, e, run.ID, "build")
	surface := control.Surface{Kind: control.SurfaceTerminal, ID: terminal.TerminalID, Incarnation: terminal.Incarnation}
	holder := control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	shell := e.sched.lockForShell(run.ID)
	synctest.Test(t, func(t *testing.T) {
		proceed := make(chan struct{})
		acquired := make(chan error, 1)
		go func() {
			_, _, err := leases.AcquireSurface(string(run.ID), surface, holder, "tab", false, 0, func() error {
				<-proceed
				// The next step persists this lease under the shell lock.
				// Probe it first so a regression fails without hanging.
				if !shell.TryLock() {
					return errors.New("size check holds the shell lock while waiting for terminal control")
				}
				shell.Unlock()
				return nil
			})
			acquired <- err
		}()
		synctest.Wait()

		var attached []sizeAttachment
		var terminals []string
		read := make(chan error, 1)
		go func() {
			var err error
			terminals, err = e.sched.sizeTerminals(t.Context(), run.ID, &attached)
			read <- err
		}()
		synctest.Wait()
		close(proceed)
		if err := errors.Join(<-acquired, <-read); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(terminals, []string{terminal.TerminalID + ", running"}) ||
			len(attached) != 1 || attached[0].member != holder.MemberID || !attached[0].control {
			t.Fatalf("terminals %v, controllers %+v", terminals, attached)
		}
	})
}
