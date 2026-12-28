package serverupdate

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate"
	"github.com/cloudfield-ai/cloudfield/internal/selfupdate/releasetest"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func notesPath(tag string) string { return "/repos/" + selfupdate.Repo + "/releases/tags/" + tag }

// newNotesService is a service whose release check reads feed and whose
// release host is release.
func newNotesService(t *testing.T, feed Releases, release *releasetest.Release, now func() time.Time) *Service {
	t.Helper()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{Store: db, Bus: newTestBus(t), StateDir: t.TempDir(), Releases: feed,
		Checker: selfupdate.NewChecker(release.URL, time.Hour), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// TestNotesAreFetchedOncePerTag: status with notes fetches the latest
// release's notes from the REST release of its tag once, cut at
// ReleaseNotesMax on a rune; a new latest release fetches its own once,
// and a failed fetch is tried again only after an hour. The verified
// manifest's commit and publication time come with them.
func TestNotesAreFetchedOncePerTag(t *testing.T) {
	setVersion(t, "v1.0.0")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	release := releasetest.Serve(t, "v1.1.0", nil)
	long := strings.Repeat("é", protocol.ReleaseNotesMax)
	release.SetNotes("v1.1.0", long)
	feed := &fakeFeed{}
	published := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	feed.set(selfupdate.Manifest{Version: "v1.1.0", Commit: "0123abc", PublishedAt: published}, nil)
	svc := newNotesService(t, feed, release, func() time.Time { return now })
	svc.runCheck(t.Context())
	status := func() protocol.ServerUpdateStatusResult {
		t.Helper()
		out, err := svc.Status(t.Context(), protocol.ServerUpdateStatusParams{Notes: true})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for range 2 {
		got := status()
		if n := got.Notes; n == nil || n.Tag != "v1.1.0" || !n.Cut || len(n.Text) > protocol.ReleaseNotesMax || !utf8.ValidString(n.Text) ||
			!strings.HasPrefix(long, n.Text) || n.FetchedAt != now.Format(time.RFC3339) || n.Error != "" {
			t.Fatalf("notes = %+v", got.Notes)
		}
		if got.LatestCommit != "0123abc" || got.LatestPublishedAt != published.Format(time.RFC3339) {
			t.Fatalf("latest commit %q, published %q; want the manifest's", got.LatestCommit, got.LatestPublishedAt)
		}
	}
	if n := release.Requests(notesPath("v1.1.0")); n != 1 {
		t.Fatalf("notes of v1.1.0 fetched %d times, want once", n)
	}
	if got, err := svc.Status(t.Context(), protocol.ServerUpdateStatusParams{}); err != nil || got.Notes != nil {
		t.Fatalf("status without notes = %+v, %v; want no notes", got.Notes, err)
	}

	feed.set(selfupdate.Manifest{Version: "v1.2.0", Commit: "4567def", PublishedAt: published}, nil)
	svc.runCheck(t.Context())
	for range 2 {
		if n := status().Notes; n == nil || n.Tag != "v1.2.0" || n.Error == "" || n.Text != "" {
			t.Fatalf("notes of a release with none = %+v, want the fetch's error", n)
		}
	}
	if n := release.Requests(notesPath("v1.2.0")); n != 1 {
		t.Fatalf("a failed fetch of v1.2.0 ran %d times within the hour, want once", n)
	}
	release.SetNotes("v1.2.0", "Fixes the login.")
	now = now.Add(time.Hour)
	if n := status().Notes; n == nil || n.Text != "Fixes the login." || n.Cut || n.Error != "" {
		t.Fatalf("notes an hour after a failed fetch = %+v", n)
	}
	if n := release.Requests(notesPath("v1.2.0")); n != 2 {
		t.Fatalf("v1.2.0 fetched %d times, want twice", n)
	}
}

// TestNoNotesFetchForADevBuild: a dev build, and a server with the update
// check opted out, return no notes and never ask the release host.
func TestNoNotesFetchForADevBuild(t *testing.T) {
	for _, tc := range []struct{ name, version, optOut string }{{"dev build", "dev", ""}, {"opted out", "v1.0.0", "1"}} {
		t.Run(tc.name, func(t *testing.T) {
			setVersion(t, tc.version)
			t.Setenv(selfupdate.OptOutEnv, tc.optOut)
			release := releasetest.Serve(t, "v1.1.0", nil)
			release.SetNotes(tc.version, "notes")
			svc := newNotesService(t, nil, release, time.Now)
			got, err := svc.Status(t.Context(), protocol.ServerUpdateStatusParams{Notes: true})
			if err != nil {
				t.Fatal(err)
			}
			if got.Notes != nil || release.Requests(notesPath(tc.version)) != 0 {
				t.Fatalf("notes = %+v after %d requests; want none and no request", got.Notes, release.Requests(notesPath(tc.version)))
			}
		})
	}
}
