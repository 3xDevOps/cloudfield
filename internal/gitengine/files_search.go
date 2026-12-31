package gitengine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/rootfs"
)

const (
	maxFindPaths        = 50_000
	maxPathBytes        = 4096
	maxSearchMatches    = 1_000
	maxSearchQueryBytes = 1_000
	maxMatchTextBytes   = 400
	// maxListingBytes bounds the paths of one files.find reply.
	maxListingBytes    = 8 << 20
	maxSearchFileBytes = 8 << 20
	// maxSearchLineBytes is the most of one line searched.
	maxSearchLineBytes = 1 << 20
	// One match cannot be stopped, so the bytes of a line it reads times its
	// program's instructions stay under maxLineWork.
	maxSearchInsts = 1_000
	maxLineWork    = maxSearchInsts * 16 << 10
	maxSearches    = 4
	// binaryProbeBytes is git's rule: a NUL in this much of a file makes it
	// binary.
	binaryProbeBytes = 8000
	searchTimeout    = 10 * time.Second
)

// ErrInvalidQuery identifies a files.search query that cannot be searched for.
var ErrInvalidQuery = errors.New("invalid search query")

// ErrSearchTimeout reports a search that ran past searchTimeout.
var ErrSearchTimeout = errors.New("the search took longer than 10 s; narrow the query")

// SearchQuery is what files.search looks for: Text as a fixed string, or as
// an RE2 regular expression with Regex.
type SearchQuery struct {
	Text          string
	Regex         bool
	CaseSensitive bool
}

// SearchMatch is one line files.search found; Line counts from 1, and
// Text[MatchStart:MatchEnd] is the line's first match.
type SearchMatch struct {
	Path       string
	Line       int
	Text       string
	MatchStart int
	MatchEnd   int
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
	paths, truncated, err := e.filesFind(ctx, workspace, run, ref)
	return paths, truncated, e.withoutHostPaths(run, err)
}

func (e *Engine) filesFind(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string) ([]string, bool, error) {
	if run == "" {
		repo, rev, err := e.baseRev(workspace, ref)
		if err != nil {
			return nil, false, err
		}
		paths, _, truncated, err := e.treeFiles(ctx, repo, rev, false)
		return paths, truncated, err
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return nil, false, err
	}
	if meta.VM {
		return e.vmFilesFind(ctx, run)
	}
	return e.checkoutFiles(ctx, run, checkout)
}

func (e *Engine) baseRev(workspace domain.WorkspaceID, ref string) (string, string, error) {
	repo, err := e.existingRepoPath(workspace)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(ref) == "" {
		return "", "", errors.New("gitengine: repository ref is required")
	}
	return repo, "refs/heads/" + ref, nil
}

// checkoutFiles is FilesFind for a checkout on this machine.
func (e *Engine) checkoutFiles(ctx context.Context, run domain.RunID, checkout string) ([]string, bool, error) {
	records, err := e.checkoutPaths(ctx, run, checkout, "")
	if err != nil {
		return nil, false, err
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, false, fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	dirs := map[string]bool{".": true}
	var paths []string
	for _, name := range records {
		// As in a tree listing, a missing, symlink or special file, and a file
		// in a symlinked folder, is left out.
		if !listablePath(name) || !realDir(root, path.Dir(name), dirs) {
			continue
		}
		if info, statErr := root.Lstat(name); statErr == nil && info.Mode().IsRegular() {
			paths = append(paths, name)
		}
	}
	paths, truncated := boundPaths(paths)
	return paths, truncated, nil
}

// realDir reports whether dir and each folder above it is a folder in root,
// not a symlink, remembering every answer in known.
func realDir(root *os.Root, dir string, known map[string]bool) bool {
	ok, seen := known[dir]
	if !seen {
		if ok = realDir(root, path.Dir(dir), known); ok {
			info, err := root.Lstat(dir)
			ok = err == nil && info.IsDir()
		}
		known[dir] = ok
	}
	return ok
}

// checkoutPaths lists the paths under dir that the Files view shows: the
// tracked, untracked and ignored ones, but nothing in a folder ignored as a
// whole.
func (e *Engine) checkoutPaths(ctx context.Context, run domain.RunID, checkout, dir string) ([]string, error) {
	call, release, err := e.checkoutGit(ctx, run, checkout)
	if err != nil {
		return nil, err
	}
	defer release()
	worktrees, err := e.linkedWorktreeDirs(checkout)
	if err != nil {
		return nil, err
	}
	var pathspec []string
	if dir != "" {
		prefix := strings.TrimSuffix(dir, "/") + "/"
		// Git 2.43 can drop tracked files when an exclusion is shorter
		// than the directory prefix. Only exclude worktrees below it.
		for _, wt := range worktrees {
			if strings.HasPrefix(prefix, wt+"/") {
				return nil, nil
			}
		}
		worktrees = slices.DeleteFunc(worktrees, func(wt string) bool { return !strings.HasPrefix(wt, prefix) })
		pathspec = []string{"--", ":(top,literal)" + prefix}
	}
	pathspec = excludePathspecs(pathspec, worktrees)
	output, _, err := e.runGitWith(ctx, call, nil, -1, append([]string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}, pathspec...)...)
	if err != nil {
		return nil, err
	}
	// Ignored files such as an uploaded .env are listed; --directory reports a
	// wholly ignored folder such as node_modules as one "name/" record, which
	// is skipped rather than walked.
	ignored, _, err := e.runGitWith(ctx, call, nil, -1, append([]string{"ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory"}, pathspec...)...)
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

type blob struct {
	id   string
	size int64
}

// treeFiles lists the files of rev, a ref or a tree, as a tree listing of
// it shows them, with the blob of each.
func (e *Engine) treeFiles(ctx context.Context, repo, rev string, regular bool) ([]string, map[string]blob, bool, error) {
	// Room for every path a reply holds with its mode, type, object id and
	// size.
	out, over, err := e.gitBounded(ctx, repo, maxListingBytes+maxFindPaths*100, "ls-tree", "-r", "-l", "-z", "--end-of-options", rev)
	if err != nil {
		return nil, nil, false, err
	}
	if over {
		out = out[:bytes.LastIndexByte(out, 0)+1]
	}
	var paths []string
	blobs := make(map[string]blob)
	for record := range bytes.SplitSeq(out, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		meta, name, ok := strings.Cut(string(record), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return nil, nil, false, errors.New("gitengine: malformed ls-tree output")
		}
		if fields[1] != "blob" || regular && fields[0] != "100644" && fields[0] != "100755" || !listablePath(name) {
			continue
		}
		size, parseErr := strconv.ParseInt(fields[3], 10, 64)
		if parseErr != nil {
			return nil, nil, false, fmt.Errorf("gitengine: parse size of %s: %w", name, parseErr)
		}
		paths = append(paths, name)
		blobs[name] = blob{id: fields[2], size: size}
	}
	paths, truncated := boundPaths(paths)
	return paths, blobs, truncated || over, nil
}

// listablePath reports whether name can be a path in a files.find or
// files.search reply.
func listablePath(name string) bool {
	return name != "" && len(name) <= maxPathBytes && !strings.HasSuffix(name, "/") && ValidatePath(name) == nil && utf8.ValidString(name)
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

// FilesSearch finds the lines that match q in the text files FilesFind
// lists, within searchTimeout, and reports whether there were more than one
// reply holds or more files than FilesFind lists.
func (e *Engine) FilesSearch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string, q SearchQuery) ([]SearchMatch, bool, error) {
	re, err := compileQuery(q)
	if err != nil {
		return nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	matches, truncated, err := e.filesSearch(ctx, workspace, run, ref, q, re)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, false, ErrSearchTimeout
	}
	return matches, truncated, e.withoutHostPaths(run, err)
}

// withoutHostPaths names the files in err's message from the run's checkout
// or the engine's folders, since a member who may only view reads it.
func (e *Engine) withoutHostPaths(run domain.RunID, err error) error {
	if err == nil {
		return nil
	}
	checkout := filepath.Join(e.cfg.CheckoutsDir, string(run))
	msg := strings.NewReplacer(checkout+"/", "", e.cfg.ReposDir+"/", "", e.cfg.CheckoutsDir+"/", "").Replace(err.Error())
	return relabeled{err, msg}
}

type relabeled struct {
	error
	msg string
}

func (r relabeled) Error() string { return r.msg }

func (r relabeled) Unwrap() error { return r.error }

// matcher is a compiled query and how much of a line it searches.
type matcher struct {
	*regexp.Regexp
	lineBytes int
}

func compileQuery(q SearchQuery) (matcher, error) {
	if err := ValidateSearchQuery(q.Text); err != nil {
		return matcher{}, err
	}
	pattern := regexp.QuoteMeta(q.Text)
	if q.Regex {
		pattern = q.Text
	}
	flags := syntax.Perl
	if !q.CaseSensitive {
		flags |= syntax.FoldCase
	}
	parsed, err := syntax.Parse(pattern, flags)
	if err != nil {
		return matcher{}, fmt.Errorf("%w: %v", ErrInvalidQuery, err)
	}
	prog, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return matcher{}, fmt.Errorf("%w: %v", ErrInvalidQuery, err)
	}
	if q.Regex && len(prog.Inst) > maxSearchInsts {
		return matcher{}, fmt.Errorf("%w: this pattern is too complex", ErrInvalidQuery)
	}
	if !q.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return matcher{}, fmt.Errorf("%w: %v", ErrInvalidQuery, err)
	}
	return matcher{re, min(maxSearchLineBytes, maxLineWork/len(prog.Inst))}, nil
}

// searchTurn waits within ctx until fewer than maxSearches searches read
// files; done ends this one's turn.
func (e *Engine) searchTurn(ctx context.Context) (done func(), err error) {
	select {
	case e.searches <- struct{}{}:
		return func() { <-e.searches }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *Engine) filesSearch(ctx context.Context, workspace domain.WorkspaceID, run domain.RunID, ref string, q SearchQuery, re matcher) ([]SearchMatch, bool, error) {
	if run == "" {
		repo, rev, err := e.baseRev(workspace, ref)
		if err != nil {
			return nil, false, err
		}
		return e.searchTree(ctx, repo, rev, re)
	}
	checkout, meta, err := e.writableCheckout(workspace, run)
	if err != nil {
		return nil, false, err
	}
	if meta.VM {
		return e.vmFilesSearch(ctx, run, q, re)
	}
	done, err := e.searchTurn(ctx)
	if err != nil {
		return nil, false, err
	}
	defer done()
	paths, more, err := e.checkoutFiles(ctx, run, checkout)
	if err != nil {
		return nil, false, err
	}
	root, err := e.openCheckoutRoot(checkout)
	if err != nil {
		return nil, false, fmt.Errorf("gitengine: open checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	s := newSearcher(ctx, re)
	for _, name := range paths {
		if err = s.searchFile(root, name); err != nil {
			return nil, false, err
		}
		if s.full {
			break
		}
	}
	return s.matches, more || s.full, nil
}

// searchFile searches name in root unless it is gone, not a regular file,
// reached through a symlink or over maxSearchFileBytes.
func (s *searcher) searchFile(root *os.Root, name string) error {
	file, err := rootfs.Open(root, name)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || info.Size() > maxSearchFileBytes {
		return nil
	}
	return s.scan(name, io.LimitReader(file, info.Size()))
}

// searchTree searches the regular files of rev, a ref or a tree, through
// one git cat-file.
func (e *Engine) searchTree(ctx context.Context, repo, rev string, re matcher) ([]SearchMatch, bool, error) {
	done, err := e.searchTurn(ctx)
	if err != nil {
		return nil, false, err
	}
	defer done()
	paths, blobs, more, err := e.treeFiles(ctx, repo, rev, true)
	if err != nil {
		return nil, false, err
	}
	var names []string
	var ids strings.Builder
	for _, name := range paths {
		if b := blobs[name]; b.size <= maxSearchFileBytes {
			names = append(names, name)
			ids.WriteString(b.id + "\n")
		}
	}
	cmd, err := e.repoCommand(ctx, repo, "-C", repo, "-c", "safe.directory=*", "cat-file", "--batch")
	if err != nil {
		return nil, false, err
	}
	cmd.Env = e.gitEnv()
	cmd.Stdin = strings.NewReader(ids.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("gitengine: git cat-file: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("gitengine: git cat-file: %w", err)
	}
	s := newSearcher(ctx, re)
	readErr := s.scanBatch(bufio.NewReader(stdout), names)
	if readErr != nil || s.full {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	switch {
	case readErr != nil:
		return nil, false, readErr
	case s.full:
		return s.matches, true, nil
	case err != nil:
		return nil, false, fmt.Errorf("gitengine: git cat-file: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return s.matches, more, nil
}

// scanBatch searches the blobs git cat-file --batch prints to out, one for
// each of names.
func (s *searcher) scanBatch(out *bufio.Reader, names []string) error {
	for _, name := range names {
		header, err := out.ReadString('\n')
		if err != nil {
			return fmt.Errorf("gitengine: read %s: %w", name, err)
		}
		fields := strings.Fields(header)
		if len(fields) != 3 || fields[1] != "blob" {
			return fmt.Errorf("gitengine: read %s: unexpected object header %q", name, header)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			return fmt.Errorf("gitengine: read %s: %w", name, err)
		}
		content := io.LimitReader(out, size)
		if err = s.scan(name, content); err != nil || s.full {
			return err
		}
		if _, err = io.Copy(io.Discard, content); err != nil {
			return fmt.Errorf("gitengine: read %s: %w", name, err)
		}
		if _, err = out.Discard(1); err != nil {
			return fmt.Errorf("gitengine: read %s: %w", name, err)
		}
	}
	return nil
}

// searcher collects the matches of one search; full is set once a reply
// holds no more.
type searcher struct {
	ctx     context.Context
	re      matcher
	lines   *bufio.Reader
	matches []SearchMatch
	full    bool
}

func newSearcher(ctx context.Context, re matcher) *searcher {
	return &searcher{ctx: ctx, re: re, lines: bufio.NewReaderSize(nil, re.lineBytes)}
}

// scan searches name's content, read from r, line by line, unless it is
// binary.
func (s *searcher) scan(name string, r io.Reader) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	s.lines.Reset(r)
	head, err := s.lines.Peek(binaryProbeBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("gitengine: read %s: %w", name, err)
	}
	if bytes.IndexByte(head, 0) >= 0 || bytes.HasPrefix(head, []byte("%PDF-")) {
		return nil
	}
	for n := 1; ; n++ {
		if err = s.ctx.Err(); err != nil {
			return err
		}
		line, readErr := s.lines.ReadSlice('\n')
		if len(line) > 0 {
			s.match(name, n, line)
		}
		if s.full {
			return nil
		}
		for errors.Is(readErr, bufio.ErrBufferFull) {
			if err = s.ctx.Err(); err != nil {
				return err
			}
			_, readErr = s.lines.ReadSlice('\n')
		}
		switch {
		case errors.Is(readErr, io.EOF):
			return nil
		case readErr != nil:
			return fmt.Errorf("gitengine: read %s: %w", name, readErr)
		}
	}
}

func (s *searcher) match(name string, n int, line []byte) {
	line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
	loc := s.re.FindIndex(line)
	switch {
	case loc == nil:
	case len(s.matches) == maxSearchMatches:
		s.full = true
	default:
		text, start, end := matchWindow(line, loc[0], loc[1])
		s.matches = append(s.matches, SearchMatch{Path: name, Line: n, Text: text, MatchStart: start, MatchEnd: end})
	}
}

// matchWindow is at most maxMatchTextBytes of line, as valid UTF-8, around
// its match line[start:end], and where that match is in it.
func matchWindow(line []byte, start, end int) (string, int, int) {
	// A slice cut inside a character turns its end into U+FFFD; the slices
	// take enough more than is kept that the cut below drops it.
	const take = maxMatchTextBytes + utf8.UTFMax - 1
	valid := func(b []byte) string { return strings.ToValidUTF8(string(b), "�") }
	match := keepFirst(valid(line[start:min(end, start+take)]), maxMatchTextBytes)
	room := maxMatchTextBytes - len(match)
	before := valid(line[max(0, start-take):start])
	after := valid(line[end:min(len(line), end+take)])
	before = keepLast(before, max(room/2, room-len(after)))
	after = keepFirst(after, room-len(before))
	return before + match + after, len(before), len(before) + len(match)
}

// keepFirst is the longest start of s of at most n bytes that ends where a
// character starts.
func keepFirst(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// keepLast is the longest end of s of at most n bytes that starts where a
// character starts.
func keepLast(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}
