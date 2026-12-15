package home

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

func TestShareHiddenPathIsAbsent(t *testing.T) {
	h := t.TempDir()
	for _, dir := range []string{".config/gh", ".ssh/keys"} {
		if err := os.MkdirAll(filepath.Join(h, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		".config/gh/hosts.yml":  "github.com:\n    oauth_token: made-up-login\n",
		".config/gh/config.yml": "git_protocol: https\n",
		".git-credentials":      "https://made-up:made-up@example.invalid\n",
		"notes.txt":             "kept\n",
		".ssh/keys/deploy":      "made-up key\n",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(h, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{
		{Source: h, Hidden: []string{".config/gh/hosts.yml", ".git-credentials", ".ssh"}},
	}}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	ctx := t.Context()

	for p, want := range map[string]syscall.Errno{
		"0/.config/gh/hosts.yml":  unix.ENOENT,
		"0/.git-credentials":      unix.ENOENT,
		"0/.config/gh/config.yml": 0,
		"0/notes.txt":             0,
		"0/.ssh":                  unix.ENOENT,
		"0/.ssh/keys":             unix.ENOENT,
		"0/.ssh/keys/deploy":      unix.ENOENT,
	} {
		if r, _ := s.Lookup(ctx, &guestpb.HomeNodeRequest{Path: p}); syscall.Errno(r.GetErrno()) != want {
			t.Errorf("lookup %s = %v, want %v", p, syscall.Errno(r.GetErrno()), want)
		}
	}
	listed := func(dir string) map[string]bool {
		r, _ := s.Readdir(ctx, &guestpb.HomeNodeRequest{Path: dir})
		if r.GetErrno() != 0 {
			t.Fatalf("readdir %s = %v", dir, syscall.Errno(r.GetErrno()))
		}
		names := map[string]bool{}
		for _, e := range r.GetEntries() {
			names[e.GetName()] = true
		}
		return names
	}
	if names := listed("0/.config/gh"); names["hosts.yml"] || !names["config.yml"] {
		t.Errorf("listing of .config/gh = %v, want config.yml without hosts.yml", names)
	}
	if names := listed("0"); names[".git-credentials"] || names[".ssh"] || !names["notes.txt"] {
		t.Errorf("listing of the home = %v, want notes.txt without .git-credentials", names)
	}
	if r, _ := s.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/.config/gh/hosts.yml", Handle: handle(1, unix.O_RDONLY)}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("open of the hidden file = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/.git-credentials", Create: true, Mode: 0o600, Handle: handle(2, unix.O_RDWR|unix.O_CREAT)}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("create over the hidden file = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Rename(ctx, &guestpb.HomeRenameRequest{Path: "0/notes.txt", NewPath: "0/.config/gh/hosts.yml"}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("rename onto the hidden file = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Rename(ctx, &guestpb.HomeRenameRequest{Path: "0/.config/gh/hosts.yml", NewPath: "0/copy.yml"}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("rename of the hidden file = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Link(ctx, &guestpb.HomeLinkRequest{Path: "0/.git-credentials", NewPath: "0/linked"}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("link of the hidden file = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	for name, data := range files {
		got, err := os.ReadFile(filepath.Join(h, name))
		if err != nil || string(got) != data {
			t.Errorf("%s on the host = %q, %v; want it unchanged", name, got, err)
		}
	}
}
