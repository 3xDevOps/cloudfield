package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGitServiceRenamesAndRemovesCheckoutPaths(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	if err := os.MkdirAll(filepath.Join(p.checkout, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "notes", "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.host.FilesRename(ctx, testWorkspace, testRun, "notes", "docs/notes"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(p.checkout, "docs", "notes", "a.txt")); err != nil || string(data) != "a\n" {
		t.Fatalf("renamed file = %q, %v", data, err)
	}
	if err := p.host.FilesRename(ctx, testWorkspace, testRun, "README", "docs/notes"); !errors.Is(err, gitengine.ErrPathExists) {
		t.Fatalf("rename onto an existing path = %v, want ErrPathExists", err)
	}
	if err := p.host.FilesRemove(ctx, testWorkspace, testRun, "docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.checkout, "docs")); !os.IsNotExist(err) {
		t.Fatalf("removed folder: %v", err)
	}
	if err := p.host.FilesRemove(ctx, testWorkspace, testRun, "docs"); !errors.Is(err, gitengine.ErrPathNotFound) {
		t.Fatalf("remove a missing path = %v, want ErrPathNotFound", err)
	}
}

// guestBeforePaths answers as a guest that predates RenamePath and
// RemovePath.
type guestBeforePaths struct{ *gitService }

func (guestBeforePaths) RenamePath(context.Context, *guestpb.RenamePathRequest) (*guestpb.PathReply, error) {
	return nil, status.Error(codes.Unimplemented, "method RenamePath not implemented")
}

func (guestBeforePaths) RemovePath(context.Context, *guestpb.RemovePathRequest) (*guestpb.PathReply, error) {
	return nil, status.Error(codes.Unimplemented, "method RemovePath not implemented")
}

func TestAnOlderGuestSaysItCannotRenameOrRemove(t *testing.T) {
	p := newGitPair(t, func(s *gitService) guestpb.GitServer { return guestBeforePaths{s} })
	ctx := testContext(t)
	if err := p.host.FilesRename(ctx, testWorkspace, testRun, "README", "MOVED"); !errors.Is(err, guest.ErrGuestPathsOutdated) {
		t.Fatalf("rename on an older guest = %v, want ErrGuestPathsOutdated", err)
	}
	if err := p.host.FilesRemove(ctx, testWorkspace, testRun, "README"); !errors.Is(err, guest.ErrGuestPathsOutdated) {
		t.Fatalf("remove on an older guest = %v, want ErrGuestPathsOutdated", err)
	}
}

// guestBeforeSearch answers as a guest that predates Find and Search.
type guestBeforeSearch struct{ *gitService }

func (guestBeforeSearch) Find(context.Context, *guestpb.FindRequest) (*guestpb.FindReply, error) {
	return nil, status.Error(codes.Unimplemented, "method Find not implemented")
}

func (guestBeforeSearch) Search(context.Context, *guestpb.SearchRequest) (*guestpb.SearchReply, error) {
	return nil, status.Error(codes.Unimplemented, "method Search not implemented")
}

func TestAnOlderGuestSaysItCannotFindOrSearch(t *testing.T) {
	p := newGitPair(t, func(s *gitService) guestpb.GitServer { return guestBeforeSearch{s} })
	ctx := testContext(t)
	if _, _, err := p.host.FilesFind(ctx, testWorkspace, testRun, ""); !errors.Is(err, guest.ErrGuestSearchOutdated) {
		t.Fatalf("find on an older guest = %v, want ErrGuestSearchOutdated", err)
	}
	if _, _, err := p.host.FilesSearch(ctx, testWorkspace, testRun, "", gitengine.SearchQuery{Text: "x"}); !errors.Is(err, guest.ErrGuestSearchOutdated) {
		t.Fatalf("search on an older guest = %v, want ErrGuestSearchOutdated", err)
	}
}

// guestWithMatch answers every Search with match.
type guestWithMatch struct {
	*gitService
	match *guestpb.SearchMatch
}

func (g guestWithMatch) Search(context.Context, *guestpb.SearchRequest) (*guestpb.SearchReply, error) {
	return &guestpb.SearchReply{Matches: []*guestpb.SearchMatch{g.match}}, nil
}

func TestTheServerRefusesAnInvalidMatch(t *testing.T) {
	for _, m := range []*guestpb.SearchMatch{
		{Path: "a.txt", Line: 1, Text: "abc", MatchStart: 1, MatchEnd: 4},
		{Path: "a.txt", Line: 1, Text: "abc", MatchStart: 2, MatchEnd: 1},
		{Path: "a.txt", Line: 1, Text: "abc", MatchStart: -1, MatchEnd: 1},
		{Path: strings.Repeat("d/", 2048) + "a.txt", Line: 1, Text: "abc", MatchStart: 1, MatchEnd: 2},
	} {
		p := newGitPair(t, func(s *gitService) guestpb.GitServer { return guestWithMatch{s, m} })
		if _, _, err := p.host.FilesSearch(testContext(t), testWorkspace, testRun, "", gitengine.SearchQuery{Text: "b"}); err == nil || !strings.Contains(err.Error(), "sent an invalid match") {
			t.Errorf("match %d:%d of %q in a %d-byte path = %v, want it refused", m.MatchStart, m.MatchEnd, m.Text, len(m.Path), err)
		}
	}
}
