package home

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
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
		{Source: h, Hidden: ".config/gh/hosts.yml\n.git-credentials\n.ssh"},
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

// A directory on the way to a hidden path keeps its name and stays a
// directory, so what it holds is never reached under another name, while
// the files beside the hidden path are written as in any other directory.
func TestShareKeepsTheWayToAHiddenPath(t *testing.T) {
	h := t.TempDir()
	for _, dir := range []string{".config/gcloud", ".config/app", "other", ".aws"} {
		if err := os.MkdirAll(filepath.Join(h, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{".config/gcloud/credentials.db": "made-up login\n", ".config/app/settings": "kept\n", ".aws/credentials": "made-up key\n"} {
		if err := os.WriteFile(filepath.Join(h, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(".aws", filepath.Join(h, "alias")); err != nil {
		t.Fatal(err)
	}
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{
		{Source: h, Hidden: ".config/gcloud\n.aws\n.cargo/credentials.toml\n.docker/config.json"},
	}}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	ctx := t.Context()
	rename := func(from, to string, flags uint32) syscall.Errno {
		r, _ := s.Rename(ctx, &guestpb.HomeRenameRequest{Path: from, NewPath: to, Flags: flags})
		return syscall.Errno(r.GetErrno())
	}
	for _, c := range []struct {
		name     string
		from, to string
		flags    uint32
		want     syscall.Errno
	}{
		{"the directory above a hidden one, moved", "0/.config", "0/moved", 0, unix.EBUSY},
		{"a directory moved over the one above a hidden one", "0/other", "0/.config", 0, unix.EBUSY},
		{"the directory above a hidden one, exchanged", "0/.config", "0/other", unix.RENAME_EXCHANGE, unix.EBUSY},
		{"a directory exchanged with the one above a hidden one", "0/other", "0/.config", unix.RENAME_EXCHANGE, unix.EBUSY},
		{"a directory moved to where one above a hidden path would be", "0/other", "0/.cargo", 0, unix.EBUSY},
		{"the hidden directory, exchanged", "0/.config/gcloud", "0/other", unix.RENAME_EXCHANGE, unix.ENOENT},
		{"a directory exchanged with the hidden one", "0/other", "0/.aws", unix.RENAME_EXCHANGE, unix.ENOENT},
		{"a file beneath the hidden directory", "0/.aws/credentials", "0/copy", 0, unix.ENOENT},
		{"a directory beside the hidden one", "0/.config/app", "0/.config/app2", 0, 0},
	} {
		if got := rename(c.from, c.to, c.flags); got != c.want {
			t.Errorf("rename of %s = %v, want %v", c.name, got, c.want)
		}
	}
	if r, _ := s.Remove(ctx, &guestpb.HomeRemoveRequest{Path: "0/.config", Dir: true}); syscall.Errno(r.GetErrno()) != unix.EBUSY {
		t.Errorf("removal of the directory above a hidden one = %v, want EBUSY", syscall.Errno(r.GetErrno()))
	}
	for _, p := range []string{"0/.docker", "0/.cargo", "0/.aws", "0/.config/gcloud"} {
		r, _ := s.Symlink(ctx, &guestpb.HomeSymlinkRequest{Path: p, Target: []byte("other")})
		if errno := syscall.Errno(r.GetErrno()); errno != unix.EBUSY && errno != unix.ENOENT {
			t.Errorf("symlink at %s = %v, want a refusal", p, errno)
		}
		if _, err := os.Lstat(filepath.Join(h, p[2:])); p == "0/.docker" && err == nil {
			t.Errorf("a symlink was made at %s", p)
		}
	}
	if r, _ := s.Link(ctx, &guestpb.HomeLinkRequest{Path: "0/.config/app2/settings", NewPath: "0/.docker"}); syscall.Errno(r.GetErrno()) != unix.EBUSY {
		t.Errorf("link at the name above a hidden path = %v, want EBUSY", syscall.Errno(r.GetErrno()))
	}
	// The symlink the home already held names the hidden directory: the
	// service follows none, and the name it points at is absent.
	if r, _ := s.Lookup(ctx, &guestpb.HomeNodeRequest{Path: "0/alias/credentials"}); r.GetErrno() == 0 {
		t.Error("a file of the hidden directory was found through a symlink to it")
	}
	if r, _ := s.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/alias/credentials", Handle: handle(1, unix.O_RDONLY)}); r.GetErrno() == 0 {
		t.Error("a file of the hidden directory was opened through a symlink to it")
	}

	if r, _ := s.Mknod(ctx, &guestpb.HomeMknodRequest{Path: "0/.docker", Mode: unix.S_IFDIR | 0o755}); r.GetErrno() != 0 {
		t.Errorf("mkdir of the directory above a hidden path = %v, want it made", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Mknod(ctx, &guestpb.HomeMknodRequest{Path: "0/.docker/daemon.json", Mode: unix.S_IFREG | 0o644}); r.GetErrno() != 0 {
		t.Errorf("create beside a hidden path = %v, want it made", syscall.Errno(r.GetErrno()))
	}
	if r, _ := s.Mknod(ctx, &guestpb.HomeMknodRequest{Path: "0/.docker/config.json", Mode: unix.S_IFREG | 0o644}); syscall.Errno(r.GetErrno()) != unix.ENOENT {
		t.Errorf("create at a hidden path = %v, want ENOENT", syscall.Errno(r.GetErrno()))
	}
	if got := rename("0/.docker/daemon.json", "0/.docker/daemon.bak", 0); got != 0 {
		t.Errorf("rename beside a hidden path = %v, want it done", got)
	}
	if r, _ := s.Remove(ctx, &guestpb.HomeRemoveRequest{Path: "0/.docker/daemon.bak"}); r.GetErrno() != 0 {
		t.Errorf("removal beside a hidden path = %v, want it done", syscall.Errno(r.GetErrno()))
	}
	if got, err := os.ReadFile(filepath.Join(h, ".config/gcloud/credentials.db")); err != nil || string(got) != "made-up login\n" {
		t.Errorf("the hidden file on the host = %q, %v; want it unchanged where it was", got, err)
	}
}

func TestShareWithAHiddenListItCannotHideByServesNothing(t *testing.T) {
	h := t.TempDir()
	if err := os.WriteFile(filepath.Join(h, "notes.txt"), []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{"../elsewhere", "/etc", ".ssh/", ".netrc\n\n.ssh", "."} {
		s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: h, Hidden: hidden}}}, Reserve{MinFree: -1})
		if r, _ := s.Lookup(t.Context(), &guestpb.HomeNodeRequest{Path: "0/notes.txt"}); syscall.Errno(r.GetErrno()) != unix.EINVAL {
			t.Errorf("lookup in a share hiding %q = %v, want EINVAL", hidden, syscall.Errno(r.GetErrno()))
		}
		s.close()
	}
}
