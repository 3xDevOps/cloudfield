package gitengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	// maxGitmodulesBytes bounds the .gitmodules read for
	// submodulesIgnoredAll.
	maxGitmodulesBytes = 1 << 20
	// maxGitmodulesName bounds one submodule's name in .gitmodules.
	maxGitmodulesName = 4 << 10
)

// submodulesIgnoredAll returns the paths .gitmodules marks "ignore = all",
// which git's diff hides unless --ignore-submodules is given. It reads
// .gitmodules as git does: the worktree's copy, else, when the worktree
// has none, the index's, and none while the index holds it in conflict.
// The worktree's copy is read through the checkout's root as a regular
// file of at most maxGitmodulesBytes, and parsed here as data. A
// .gitmodules it cannot read or parse hides nothing.
func (e *Engine) submodulesIgnoredAll(ctx context.Context, run domain.RunID, checkout string) (map[string]bool, error) {
	argv, env, release, err := e.checkoutGit(ctx, run, checkout)
	if err != nil {
		return nil, err
	}
	defer release()
	stages, _, err := e.runGitWith(ctx, argv, env, nil, -1, "ls-files", "-z", "-s", "--", ".gitmodules")
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(stages, "\x00") {
		if meta, _, ok := strings.Cut(entry, "\t"); ok && !strings.HasSuffix(meta, " 0") {
			return nil, nil
		}
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, fmt.Errorf("gitengine: open checkout for .gitmodules: %w", err)
	}
	data, err := readRootFile(root, ".gitmodules", maxGitmodulesBytes)
	_ = root.Close()
	if err != nil {
		// git reads the index's copy only when the worktree has none; a
		// worktree copy refused here hides nothing.
		if stages == "" || !errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		blob, over, blobErr := e.runGitWith(ctx, argv, env, nil, maxGitmodulesBytes, "cat-file", "blob", ":.gitmodules")
		if blobErr != nil || over {
			return nil, nil
		}
		data = []byte(blob)
	}
	return parseGitmodules(string(data)), nil
}

// parseGitmodules returns the paths data, a .gitmodules, marks
// "ignore = all". It reads git's config syntax for the keys path and
// ignore of [submodule "<name>"] sections and returns nil on anything it
// does not parse, such as a continued line or a name over
// maxGitmodulesName bytes.
func parseGitmodules(data string) map[string]bool {
	paths := make(map[string]string)
	ignore := make(map[string]string)
	var name string
	var inSubmodule bool
	for line := range strings.SplitSeq(data, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			var ok bool
			if inSubmodule, name, line, ok = parseSection(line); !ok {
				return nil
			}
		}
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		key, raw, _ := strings.Cut(line, "=")
		value, ok := parseValue(raw)
		if !ok {
			return nil
		}
		if !inSubmodule {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "path":
			paths[name] = value
		case "ignore":
			ignore[name] = value
		}
	}
	ignored := make(map[string]bool)
	for name, value := range ignore {
		if value == "all" && paths[name] != "" {
			ignored[paths[name]] = true
		}
	}
	return ignored
}

// parseSection reads a section header at the start of line and returns
// whether it is a submodule section, its name, and the rest of the line.
func parseSection(line string) (submodule bool, name, rest string, ok bool) {
	header, rest, found := strings.Cut(line[1:], "]")
	if !found {
		return false, "", "", false
	}
	section, quoted, hasName := strings.Cut(header, " ")
	if hasName {
		quoted = strings.TrimSpace(quoted)
		if len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
			return false, "", "", false
		}
		var b strings.Builder
		for i := 1; i < len(quoted)-1; i++ {
			if quoted[i] == '\\' && i+1 < len(quoted)-1 {
				i++
			}
			b.WriteByte(quoted[i])
		}
		name = b.String()
	} else if section, name, hasName = strings.Cut(header, "."); hasName {
		name = strings.ToLower(name)
	}
	if len(name) > maxGitmodulesName {
		return false, "", "", false
	}
	return strings.EqualFold(section, "submodule"), name, strings.TrimSpace(rest), true
}

// parseValue reads a config value as git does: quotes group, a backslash
// escapes, and an unquoted # or ; starts a comment. A value ending in a
// backslash continues on the next line, which it does not parse.
func parseValue(raw string) (string, bool) {
	var b strings.Builder
	var quoted bool
	pending := 0
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case c == '\\':
			if i+1 == len(raw) {
				return "", false
			}
			i++
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			case '\\', '"':
				b.WriteByte(raw[i])
			default:
				return "", false
			}
			pending = 0
		case c == '"':
			quoted = !quoted
			pending = 0
		case !quoted && (c == '#' || c == ';'):
			i = len(raw)
		case !quoted && (c == ' ' || c == '\t'):
			if b.Len() > 0 {
				b.WriteByte(c)
				pending++
			}
		default:
			b.WriteByte(c)
			pending = 0
		}
	}
	if quoted {
		return "", false
	}
	value := b.String()
	return value[:len(value)-pending], true
}

// rawGitlinkPaths returns the paths whose `git diff --raw` record changes,
// adds or removes a gitlink, the records git's ignore setting applies to;
// a change between a gitlink and another type is not one of them.
func rawGitlinkPaths(out string) map[string]bool {
	paths := make(map[string]bool)
	tokens := strings.Split(out, "\x00")
	for i := 0; i+1 < len(tokens); i++ {
		if !strings.HasPrefix(tokens[i], ":") {
			continue
		}
		if fields := strings.Fields(tokens[i][1:]); len(fields) >= 2 && gitlinkSide(fields[0]) && gitlinkSide(fields[1]) &&
			(fields[0] == "160000" || fields[1] == "160000") {
			paths[tokens[i+1]] = true
		}
		i++
	}
	return paths
}

// gitlinkSide reports whether mode, one side of a raw diff record, is a
// gitlink or absent.
func gitlinkSide(mode string) bool {
	return mode == "160000" || mode == "000000"
}
