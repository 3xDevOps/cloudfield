package sshd

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	githubservice "github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/github/githubtest"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestPullRequestReadsThroughTheToolSocket: the assistant's pull request
// reads, called on its tool socket with assistant-access on, reach GitHub
// through the real reader with the member's own sign-in, here a fake
// GitHub behind an HTTPS proxy. It replaces http.DefaultTransport, so it
// does not run in parallel.
func TestPullRequestReadsThroughTheToolSocket(t *testing.T) {
	gh, err := githubtest.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gh.Close() })
	saved := http.DefaultTransport
	http.DefaultTransport = gh.Transport()
	t.Cleanup(func() { http.DefaultTransport = saved })
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := newAccessEnv(t, func(c *Config) { c.Services.GitHub = githubservice.New(homes) })
	if err = e.db.SetWorkspaceOrigin(t.Context(), e.wsA.ID, "https://github.com/"+githubtest.Repository+".git"); err != nil {
		t.Fatal(err)
	}
	home, err := homes.Path(e.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, ".config", "gh", "hosts.yml"), []byte(githubtest.HostsFile), 0o600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &tools.Server{Caller: e.srv.AssistantLocal(e.a.ID), Member: string(e.a.ID), Access: true,
		AdmitRead: func(context.Context, string) (func(), *protocol.Error) { return func() {}, nil }}
	go func() { _ = srv.Serve(t.Context(), ln) }()
	target := protocol.PRTarget{Repository: githubtest.Repository, Number: githubtest.Number}

	var details protocol.PRDetailsResult
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodPRDetails, protocol.PRDetailsParams{PRTarget: target, Files: true}, &details); err != nil {
		t.Fatalf("pr.details: %v", err)
	}
	var paths []string
	for _, f := range details.Files {
		paths = append(paths, f.Path)
	}
	if details.Additions != 12 || details.Deletions != 3 || details.ReadAs != githubtest.Login || details.Account != "you" ||
		len(details.Checks) != 1 || details.Checks[0].ID != githubtest.FailingCheck ||
		!slices.Equal(paths, []string{"internal/cart/totals.go", "internal/cart/totals_test.go"}) {
		t.Fatalf("pr.details = %+v; want 12+/3-, the failing check's id, read as %s, and no credential file", details, githubtest.Login)
	}
	other := protocol.PRDetailsParams{PRTarget: protocol.PRTarget{Repository: "acme/other", Number: githubtest.Number}}
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodPRDetails, other, &protocol.PRDetailsResult{}); err == nil ||
		!strings.Contains(err.Error(), "not found: only a workspace's own repository") {
		t.Fatalf("pr.details of another repository = %v; want only a workspace's own repository", err)
	}

	var log protocol.PRCheckLogResult
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodPRCheckLog, protocol.PRCheckLogParams{PRTarget: target, CheckRunID: githubtest.FailingCheck}, &log); err != nil {
		t.Fatalf("pr.check_log: %v", err)
	}
	if len(log.Annotations) != 1 || log.Annotations[0].Message != "got 41, want 42" || !strings.Contains(log.LogTail, githubtest.FailingTest) ||
		len(log.LogTail) > protocol.DefaultCheckLogTail || len(githubtest.FailingLog()) <= protocol.DefaultCheckLogTail {
		t.Fatalf("pr.check_log = %+v; want the annotation and at most %d bytes of tail naming %s", log, protocol.DefaultCheckLogTail, githubtest.FailingTest)
	}
	if auth := gh.LogAuthorization(); len(auth) != 1 || auth[0] != "" {
		t.Fatalf("job log requests carried Authorization %q; want one request without it", auth)
	}
	wrongHead := protocol.PRCheckLogParams{PRTarget: target, CheckRunID: githubtest.OtherCheck}
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodPRCheckLog, wrongHead, &protocol.PRCheckLogResult{}); err == nil ||
		!strings.Contains(err.Error(), "not found: check run 202 is not on acme/shop#42's head") {
		t.Fatalf("pr.check_log of another commit's check = %v; want not on the head", err)
	}

	var queue protocol.PRQueueResult
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodPRQueue, target, &queue); err != nil {
		t.Fatalf("pr.queue: %v", err)
	}
	if queue.Queued || queue.Removal == nil || queue.Removal.Reason != "failed_checks" || queue.EntriesTotal != 2 || len(queue.Entries) != 2 ||
		queue.Entries[0].Number != 40 || queue.ReadAs != githubtest.Login {
		t.Fatalf("pr.queue = %+v; want not queued, removed for failed_checks, and two entries", queue)
	}
}
