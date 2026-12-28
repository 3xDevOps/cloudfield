//go:build integration && linux

package runtime

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
)

// TestDockerSubpathLoginSignedInAgain signs an added login in again the way
// the server does, by renaming a sign-in's files over the login's, while
// session A runs on it: session B then starts and passes the inode check on
// the new files, and A keeps running on the credentials file and profile
// directory it mounted, the latter kept beside the login. A reopened A
// resolves its mounts again, as the engine does at every start, and gets
// the new files.
func TestDockerSubpathLoginSignedInAgain(t *testing.T) {
	t.Parallel()
	d := newSubpathDocker(t)
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	const member, agent = domain.MemberID("mem-test"), "claude"
	settled := func(id domain.LoginID, credentials, profile string) string {
		t.Helper()
		dir, err := logins.Add(member, agent, id)
		if err != nil {
			t.Fatal(err)
		}
		writeTree(t, dir, map[string]string{memberhome.LoginCredentials: credentials, memberhome.LoginAnthropic + "/profile": profile})
		if err := logins.Settle(member, agent, id, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription}); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	const (
		credentials = "/root/.claude/.credentials.json"
		profile     = "/root/.config/anthropic"
	)
	work := settled("lgn-work000000", "test-old-login", "test-old-profile")
	subpathVolume(t, d, work)
	spec := func(tag string) Spec {
		return subpathSpec(tag,
			Mount{HostPath: work, Subpath: memberhome.LoginCredentials, ContainerPath: credentials},
			Mount{HostPath: work, Subpath: memberhome.LoginAnthropic, ContainerPath: profile})
	}
	oldInode := inode(t, filepath.Join(work, memberhome.LoginCredentials))
	a := createContainer(t, d, spec("a"))
	if err := d.Start(t.Context(), a); err != nil {
		t.Fatalf("Start() of session A: %v", err)
	}
	wantContent(t, d, a, credentials, "test-old-login")

	settled("lgn-again00000", "test-new-login", "test-new-profile")
	if err := logins.Replace(member, agent, "lgn-again00000", "lgn-work000000"); err != nil {
		t.Fatalf("Replace() while session A runs: %v", err)
	}
	if err := logins.Remove(member, agent, "lgn-again00000"); err != nil {
		t.Fatal(err)
	}
	if readHost(t, filepath.Join(work, memberhome.LoginCredentials)) != "test-new-login" || inode(t, filepath.Join(work, memberhome.LoginCredentials)) == oldInode {
		t.Fatal("the login's credentials file is not the sign-in's after Replace")
	}

	b := createContainer(t, d, spec("b"))
	if err := d.Start(t.Context(), b); err != nil {
		t.Fatalf("Start() of session B after the login was signed in again: %v", err)
	}
	wantContent(t, d, b, credentials, "test-new-login")
	wantContent(t, d, b, profile+"/profile", "test-new-profile")

	wantContent(t, d, a, credentials, "test-old-login")
	if got := strings.Fields(mustSh(t, d, a, "ls -di "+credentials))[0]; got != strconv.FormatUint(oldInode, 10) {
		t.Fatalf("session A's credentials are inode %s; want the old %d", got, oldInode)
	}
	wantContent(t, d, a, profile+"/profile", "test-old-profile")
	mustSh(t, d, a, "printf test-refreshed > "+profile+"/profile")
	if got := readHost(t, filepath.Join(work+".replaced", "lgn-again00000", "profile")); got != "test-refreshed" {
		t.Fatalf("session A's refresh reached %q; want the kept profile", got)
	}
	if readHost(t, filepath.Join(work, memberhome.LoginAnthropic, "profile")) != "test-new-profile" {
		t.Fatal("session A's refresh reached the login's new profile")
	}

	if err := d.Stop(t.Context(), a, 2*time.Second); err != nil {
		t.Fatalf("Stop() of session A: %v", err)
	}
	if err := d.Start(t.Context(), a); err != nil {
		t.Fatalf("Start() of session A reopened: %v", err)
	}
	reopened := mustSh(t, d, a, "cat "+credentials)
	t.Logf("session A reopened reads %q", reopened)
	if reopened != "test-new-login" {
		t.Fatalf("session A reopened reads %q; want the login's files now", reopened)
	}
}
