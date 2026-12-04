package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// maxIgnoreRulesBytes bounds a .gitignore the walk copies into its rule
// tree.
const maxIgnoreRulesBytes = 8 << 20

// ignoreChecks sends each path to one of two running git check-ignore
// --no-index: one matching against the checkout, and one against the rule
// tree, a server-owned folder that holds, at the same paths, the
// .gitignore files git reads for a folder whose own rules come from the
// index.
type ignoreChecks struct {
	start        func(workTree string) (*ignoreCheck, error)
	blob         func(id string) ([]byte, error)
	rules        string
	plain, ruled *ignoreCheck
}

// ask reports which of paths git ignores, matched against the rule tree
// when fromRules is set.
func (c *ignoreChecks) ask(fromRules bool, paths []string) (map[string]bool, error) {
	if len(paths) == 0 {
		return map[string]bool{}, nil
	}
	check, workTree := &c.plain, ""
	if fromRules {
		check, workTree = &c.ruled, c.rules
	}
	if *check == nil {
		started, err := c.start(workTree)
		if err != nil {
			return nil, err
		}
		*check = started
	}
	return (*check).ignored(paths)
}

// ruleTree returns the rule tree, creating it on first use.
func (c *ignoreChecks) ruleTree() (string, error) {
	if c.rules == "" {
		dir, err := os.MkdirTemp("", "cloudfield-ignore-rules-")
		if err != nil {
			return "", fmt.Errorf("gitengine: ignore rules: %w", err)
		}
		c.rules = dir
	}
	return c.rules, nil
}

func (c *ignoreChecks) close() error {
	var errs []error
	for _, check := range []*ignoreCheck{c.plain, c.ruled} {
		if check != nil {
			errs = append(errs, check.close())
		}
	}
	if c.rules != "" {
		errs = append(errs, os.RemoveAll(c.rules))
	}
	return errors.Join(errs...)
}

// readIgnoreBlob reads the .gitignore blob id from the objects git runs
// with.
func (e *Engine) readIgnoreBlob(ctx context.Context, argv, env []string, id string) ([]byte, error) {
	out, over, err := e.runGitWith(ctx, argv, env, nil, maxIgnoreRulesBytes, "cat-file", "blob", id)
	if err != nil {
		return nil, err
	}
	if over {
		return nil, fmt.Errorf("gitengine: .gitignore blob %s exceeds %d bytes", id, maxIgnoreRulesBytes)
	}
	return []byte(out), nil
}

// ignoreCheck is one git check-ignore kept running for a walk. It matches
// patterns only and never reads a repository inside the worktree.
type ignoreCheck struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr bytes.Buffer
	done   bool
}

// startIgnoreCheck starts git check-ignore --no-index over workTree in
// place of the one argv names, or over that one when workTree is empty.
func (e *Engine) startIgnoreCheck(ctx context.Context, argv, env []string, workTree string) (*ignoreCheck, error) {
	argv = slices.Clone(argv)
	if i := slices.Index(argv, "--work-tree"); i >= 0 && workTree != "" {
		argv[i+1] = workTree
	}
	c := &ignoreCheck{cmd: exec.CommandContext(ctx, e.cfg.GitPath,
		slices.Concat(argv, []string{"check-ignore", "--no-index", "--stdin", "-z", "-v", "-n"})...)}
	c.cmd.Env = env
	c.cmd.Stderr = &c.stderr
	in, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("gitengine: git check-ignore: %w", err)
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("gitengine: git check-ignore: %w", err)
	}
	if err = c.cmd.Start(); err != nil {
		return nil, fmt.Errorf("gitengine: git check-ignore: %w", err)
	}
	c.in, c.out = in, bufio.NewReader(out)
	return c, nil
}

// ignored reports which of paths git ignores. Each is sent as ./path, so a
// name such as ":!x" is not read as pathspec magic. git answers each path,
// in order, with four fields: the matching pattern's source, line and
// text, all empty when none matches, then the path; a matching "!" pattern
// re-includes it.
func (c *ignoreCheck) ignored(paths []string) (map[string]bool, error) {
	ignored := make(map[string]bool)
	var input strings.Builder
	for _, name := range paths {
		input.WriteString("./" + name + "\x00")
	}
	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(c.in, input.String())
		written <- err
	}()
	for _, name := range paths {
		var fields [4]string
		for i := range fields {
			field, err := c.out.ReadString(0)
			if err != nil {
				if closeErr := c.close(); closeErr != nil {
					return nil, closeErr
				}
				return nil, fmt.Errorf("gitengine: read git check-ignore: %w", err)
			}
			fields[i] = strings.TrimSuffix(field, "\x00")
		}
		if fields[0] != "" && !strings.HasPrefix(fields[2], "!") {
			ignored[name] = true
		}
	}
	if err := <-written; err != nil {
		return nil, fmt.Errorf("gitengine: write git check-ignore: %w", err)
	}
	return ignored, nil
}

// close ends the check, reporting git's own error, which also explains a
// failed read. git exits 1 when it ignored none of the paths.
func (c *ignoreCheck) close() error {
	if c.done {
		return nil
	}
	c.done = true
	_ = c.in.Close()
	err := c.cmd.Wait()
	if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("gitengine: git check-ignore: %w: %s", err, strings.TrimSpace(c.stderr.String()))
	}
	return nil
}
