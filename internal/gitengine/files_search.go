package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const (
	maxFindPaths        = 50_000
	maxSearchMatches    = 1_000
	maxSearchQueryBytes = 1_000
	maxMatchTextBytes   = 400
	// maxListingBytes bounds the paths and text of one files.find or
	// files.search reply.
	maxListingBytes = 8 << 20
	// maxGrepPathBytes is PATH_MAX: a longer path cannot be opened.
	maxGrepPathBytes = 4096
	searchTimeout    = 10 * time.Second
)

// ErrInvalidQuery identifies a files.search query git grep cannot take.
var ErrInvalidQuery = errors.New("invalid search query")

// ErrSearchTimeout reports a search that ran past searchTimeout.
var ErrSearchTimeout = errors.New("the search took longer than 10 s; narrow the query")

// SearchQuery is what files.search looks for: Text as a fixed string, or as
// an extended regular expression with Regex.
type SearchQuery struct {
	Text          string
	Regex         bool
	CaseSensitive bool
}

// SearchMatch is one line files.search found; Line counts from 1.
type SearchMatch struct {
	Path string
	Line int
	Text string
}

// ValidateSearchQuery refuses a query that is not one line of at most
// maxSearchQueryBytes.
func ValidateSearchQuery(query string) error {
	switch {
	case query == "":
		return fmt.Errorf("%w: query is required", ErrInvalidQuery)
	case len(query) > maxSearchQueryBytes:
		return fmt.Errorf("%w: query is over %d bytes", ErrInvalidQuery, maxSearchQueryBytes)
	case strings.ContainsAny(query, "\x00\n"):
		return fmt.Errorf("%w: query must be one line without NUL bytes", ErrInvalidQuery)
	}
	return nil
}

// FilesFind lists, sorted, the path of every file the Files view shows for
// a workspace base branch at ref or a run's checkout, and reports whether
// there were more than one reply holds.
func (e *Engine) FilesFind(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string) ([]string, bool, error) {
	if run == "" {
		repo, err := e.existingRepoPath(workspace)
		if err != nil {
			return nil, false, err
		}
		if strings.TrimSpace(ref) == "" {
			return nil, false, errors.New("gitengine: repository ref is required")
		}
		return e.findTree(ctx, repo, "refs/heads/"+ref, false)
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return nil, false, err
	}
	if meta.VM {
		return e.vmFilesFind(ctx, run)
	}
	records, err := e.checkoutPaths(ctx, run, checkout, "")
	if err != nil {
		return nil, false, err
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, false, fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	var paths []string
	for _, name := range records {
		if !listablePath(name) {
			continue
		}
		// As in a tree listing, a missing, symlink or special file is left out.
		if info, statErr := root.Lstat(name); statErr == nil && info.Mode().IsRegular() {
			paths = append(paths, name)
		}
	}
	paths, truncated := boundPaths(paths)
	return paths, truncated, nil
}

// checkoutPaths lists the paths under dir that the Files view shows: the
// tracked, untracked and ignored ones, but nothing in a folder ignored as a
// whole.
func (e *Engine) checkoutPaths(ctx context.Context, run domain.RunID, checkout, dir string) ([]string, error) {
	var pathspec []string
	if dir != "" {
		pathspec = []string{"--", strings.TrimSuffix(dir, "/") + "/"}
	}
	output, _, err := e.gitCheckoutBounded(ctx, run, checkout, -1, append([]string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}, pathspec...)...)
	if err != nil {
		return nil, err
	}
	// Ignored files such as an uploaded .env are listed; --directory reports a
	// wholly ignored folder such as node_modules as one "name/" record, which
	// is skipped rather than walked.
	ignored, _, err := e.gitCheckoutBounded(ctx, run, checkout, -1, append([]string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"}, pathspec...)...)
	if err != nil {
		return nil, err
	}
	records := strings.Split(output, "\x00")
	for _, record := range strings.Split(ignored, "\x00") {
		if !strings.HasSuffix(record, "/") {
			records = append(records, record)
		}
	}
	return records, nil
}

// findTree lists the files of rev, a ref or a tree, as a tree listing of it
// shows them.
func (e *Engine) findTree(ctx context.Context, repo, rev string, regular bool) ([]string, bool, error) {
	// Room for every path a reply holds with its mode, type and object id.
	out, over, err := e.gitBounded(ctx, repo, maxListingBytes+maxFindPaths*80, "ls-tree", "-r", "-z", rev, "--")
	if err != nil {
		return nil, false, err
	}
	if over {
		out = out[:bytes.LastIndexByte(out, 0)+1]
	}
	var paths []string
	for record := range bytes.SplitSeq(out, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		meta, name, ok := strings.Cut(string(record), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, false, errors.New("gitengine: malformed ls-tree output")
		}
		if fields[1] != "blob" || regular && fields[0] != "100644" && fields[0] != "100755" || !listablePath(name) {
			continue
		}
		paths = append(paths, name)
	}
	paths, truncated := boundPaths(paths)
	return paths, truncated || over, nil
}

// listablePath reports whether name can be a path in a files.find or
// files.search reply.
func listablePath(name string) bool {
	return name != "" && !strings.HasSuffix(name, "/") && ValidatePath(name) == nil && utf8.ValidString(name)
}

// boundPaths sorts paths and keeps as many as one reply holds.
func boundPaths(paths []string) ([]string, bool) {
	slices.Sort(paths)
	paths = slices.Compact(paths)
	size := 0
	for i, name := range paths {
		if size += len(name); i == maxFindPaths || size > maxListingBytes {
			return paths[:i], true
		}
	}
	return paths, false
}

// FilesSearch finds the lines that hold q in the text files FilesFind
// lists, within searchTimeout, and reports whether there were more than one
// reply holds.
func (e *Engine) FilesSearch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string, q SearchQuery) ([]SearchMatch, bool, error) {
	if err := ValidateSearchQuery(q.Text); err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	matches, truncated, err := e.filesSearch(ctx, workspace, run, ref, q)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, false, ErrSearchTimeout
	}
	return matches, truncated, err
}

func (e *Engine) filesSearch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string, q SearchQuery) ([]SearchMatch, bool, error) {
	if run == "" {
		repo, err := e.existingRepoPath(workspace)
		if err != nil {
			return nil, false, err
		}
		if strings.TrimSpace(ref) == "" {
			return nil, false, errors.New("gitengine: repository ref is required")
		}
		return e.grepTree(ctx, repo, "refs/heads/"+ref, q)
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return nil, false, err
	}
	if meta.VM {
		return e.vmFilesSearch(ctx, run, q)
	}
	call, release, err := e.checkoutGit(ctx, run, checkout)
	if err != nil {
		return nil, false, err
	}
	defer release()
	skip, err := e.linkedWorktreeDirs(checkout)
	if err != nil {
		return nil, false, err
	}
	ignored, _, err := e.runGitWith(ctx, call, nil, -1, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, false, err
	}
	for record := range strings.SplitSeq(ignored, "\x00") {
		if strings.HasSuffix(record, "/") {
			skip = append(skip, record)
		}
	}
	// git grep walks the current folder for untracked files, not the work
	// tree. Excluding ignored files would leave out tracked and single
	// ignored files, which the Files view shows; a folder ignored as a whole
	// is never walked.
	args := slices.Concat([]string{"-C", checkout}, call.argv, grepArgs(q, "--untracked", "--no-exclude-standard"), excludePathspecs([]string{"--"}, skip))
	cmd := e.gitCommand(ctx, call.view, args...)
	cmd.Env = call.env
	return grep(cmd, "", q.Text)
}

func (e *Engine) grepTree(ctx context.Context, repo, rev string, q SearchQuery) ([]SearchMatch, bool, error) {
	cmd, err := e.repoCommand(ctx, repo, slices.Concat([]string{"-C", repo, "-c", "safe.directory=*"}, grepArgs(q), []string{rev, "--"})...)
	if err != nil {
		return nil, false, err
	}
	cmd.Env = e.gitEnv()
	return grep(cmd, rev+":", q.Text)
}

// grepArgs is a git grep for q, printing "path\0line\0text\n" records, that
// skips binary files. The pattern follows every option, so no query is
// taken for one.
func grepArgs(q SearchQuery, options ...string) []string {
	args := append([]string{"grep", "-I", "-n", "-z", "--full-name"}, options...)
	if q.Regex {
		args = append(args, "-E")
	} else {
		args = append(args, "-F")
	}
	if !q.CaseSensitive {
		args = append(args, "-i")
	}
	return append(args, "-e", q.Text)
}

// grep runs cmd, a git grep from grepArgs whose paths start with prefix,
// and returns its matches, stopping it once a reply holds no more.
func grep(cmd *exec.Cmd, prefix, query string) ([]SearchMatch, bool, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("gitengine: git grep: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("gitengine: git grep: %w", err)
	}
	matches, more, readErr := readMatches(bufio.NewReader(stdout), prefix)
	if more || readErr != nil {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case readErr != nil:
		return nil, false, readErr
	case more:
		return matches, true, nil
	case err == nil:
		return matches, false, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return nil, false, nil
	case strings.Contains(stderr.String(), "'"+query+"': "):
		return nil, false, fmt.Errorf("%w: %s", ErrInvalidQuery, strings.TrimSpace(stderr.String()))
	}
	return nil, false, fmt.Errorf("gitengine: git grep: %w: %s", err, strings.TrimSpace(stderr.String()))
}

// readMatches reads git grep records until the output ends or a reply holds
// no more, and reports whether output was left.
func readMatches(r *bufio.Reader, prefix string) ([]SearchMatch, bool, error) {
	var matches []SearchMatch
	size := 0
	for len(matches) < maxSearchMatches {
		name, long, err := readField(r, 0, maxGrepPathBytes)
		var number, line []byte
		if err == nil {
			number, _, err = readField(r, 0, 20)
		}
		if err == nil {
			line, _, err = readField(r, '\n', maxMatchTextBytes+utf8.UTFMax)
		}
		if errors.Is(err, io.EOF) {
			return matches, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("gitengine: read git grep: %w", err)
		}
		path, ok := strings.CutPrefix(string(name), prefix)
		n, numberErr := strconv.Atoi(string(number))
		if !ok || numberErr != nil || n < 1 {
			return nil, false, errors.New("gitengine: malformed git grep output")
		}
		if long || !listablePath(path) {
			continue
		}
		text := matchText(line)
		if size += len(path) + len(text); size > maxListingBytes {
			return matches, true, nil
		}
		matches = append(matches, SearchMatch{Path: path, Line: n, Text: text})
	}
	_, err := r.Peek(1)
	return matches, err == nil, nil
}

// readField reads r up to delim and returns at most limit bytes of what
// came before it, and whether there was more.
func readField(r *bufio.Reader, delim byte, limit int) ([]byte, bool, error) {
	var field []byte
	n := 0
	for {
		chunk, err := r.ReadSlice(delim)
		if err == nil {
			chunk = chunk[:len(chunk)-1]
		}
		n += len(chunk)
		field = append(field, chunk[:min(len(chunk), limit-len(field))]...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return field, n > limit, err
		}
	}
}

// matchText is a matching line as valid UTF-8 of at most
// maxMatchTextBytes, cut where a character starts.
func matchText(line []byte) string {
	text := strings.ToValidUTF8(string(line), "�")
	if len(text) <= maxMatchTextBytes {
		return text
	}
	n := maxMatchTextBytes
	for !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}
