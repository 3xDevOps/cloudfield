package gitview

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Git starts git in views.
type Git struct {
	// root is an empty folder the view's root is mounted on.
	root string
	// path is git as the loader and the view see it.
	path  string
	files []Bind
}

// New lists the files git needs to start, git, its loader, its libraries
// and /etc/ld.so.cache, and starts git --version once in check. root must
// be an empty folder only the server can write.
func New(gitPath, root string, check View) (*Git, error) {
	path, err := exec.LookPath(gitPath)
	if err == nil {
		path, err = filepath.Abs(path)
	}
	if err != nil {
		return nil, fmt.Errorf("git view: find git: %w", err)
	}
	files, err := gitFiles(path)
	if err != nil {
		return nil, err
	}
	g := &Git{root: root, path: path, files: files}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := g.Command(ctx, check, "--version")
	cmd.Env = []string{"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	out, err := cmd.CombinedOutput()
	if err == nil && !strings.HasPrefix(string(out), "git version ") {
		err = errors.New("unexpected output")
	}
	if err != nil {
		return nil, fmt.Errorf("git view: start %s --version in a view: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	return g, nil
}

// Command returns git with args, to run in a view of view's paths. A view
// that cannot be set up fails the command with the step that failed.
func (g *Git) Command(ctx context.Context, view View, args ...string) *exec.Cmd {
	parent, nsErr := os.Readlink("/proc/thread-self/ns/mnt")
	argv := []string{Command, "--root", g.root, "--parent-ns", parent}
	for _, b := range g.files {
		argv = append(argv, "--exe", b.Target, b.Source)
	}
	for _, b := range view.Binds {
		flag := "--ro"
		switch {
		case b.NoFollow:
			flag = "--rw-nofollow"
		case b.Write:
			flag = "--rw"
		case b.NoSymfollow:
			flag = "--ro-nosymfollow"
		}
		argv = append(argv, flag, b.Target, b.Source)
	}
	argv = append(append(argv, "--", g.path), args...)
	// The running binary, even after an update replaced the file.
	cmd := exec.CommandContext(ctx, "/proc/self/exe", argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWPID | syscall.CLONE_NEWNET | syscall.CLONE_NEWIPC, Setsid: true}
	if nsErr != nil {
		cmd.Err = fmt.Errorf("git view: read the mount namespace: %w", nsErr)
	}
	return cmd
}

// gitFiles is git at path, the loader its ELF header names, the libraries
// that loader resolves for it and /etc/ld.so.cache, each at the path the
// loader opens, from where that path leads.
func gitFiles(path string) ([]Bind, error) {
	var files []Bind
	seen := map[string]bool{}
	add := func(target string) error {
		if seen[target] {
			return nil
		}
		seen[target] = true
		source, err := filepath.EvalSymlinks(target)
		if err != nil {
			return fmt.Errorf("git view: resolve %s: %w", target, err)
		}
		files = append(files, Bind{Target: target, Source: source})
		return nil
	}
	if err := add(path); err != nil {
		return nil, err
	}
	interp, err := interpreter(files[0].Source)
	if err != nil || interp == "" {
		return files, err
	}
	if err = add(interp); err != nil {
		return nil, err
	}
	cmd := exec.Command(interp, "--list", path)
	cmd.Env = []string{"LC_ALL=C"}
	out, runErr := cmd.Output()
	for line := range strings.SplitSeq(string(out), "\n") {
		lib := strings.Fields(line)
		if name, where, ok := strings.Cut(line, " => "); ok {
			lib = strings.Fields(where)
			if len(lib) == 0 || !filepath.IsAbs(lib[0]) {
				return nil, fmt.Errorf("git view: %s needs %s, which %s does not find; install it",
					path, strings.TrimSpace(name), interp)
			}
		}
		if len(lib) > 0 && filepath.IsAbs(lib[0]) {
			if err = add(lib[0]); err != nil {
				return nil, err
			}
		}
	}
	if runErr != nil {
		return nil, fmt.Errorf("git view: list the libraries of %s with %s --list: %w", path, interp, runErr)
	}
	if _, err = os.Stat("/etc/ld.so.cache"); err == nil {
		err = add("/etc/ld.so.cache")
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return files, nil
}

// interpreter is the loader the ELF file at path names, empty for a static
// one.
func interpreter(path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", fmt.Errorf("git view: read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			data, readErr := io.ReadAll(p.Open())
			if readErr != nil {
				return "", fmt.Errorf("git view: read the loader of %s: %w", path, readErr)
			}
			return strings.TrimRight(string(data), "\x00"), nil
		}
	}
	return "", nil
}
