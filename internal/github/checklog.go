package github

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// logLimit is how much of a job log one read streams; annotationsMax,
// summaryMax and annotationMax bound what it returns of a check run.
// keyBlockTail is LogError for a tail that would start inside a key block
// whose END line it does not hold.
const keyBlockTail = "the end of this log begins inside a key or certificate block, so none of it is returned"

const (
	logLimit       = 8 * 1024 * 1024
	annotationsMax = 50
	summaryMax     = 4096
	annotationMax  = 300
)

type Annotation struct {
	Path      string
	StartLine int
	Message   string
}

// CheckLog is a check run on a pull request's head: its output, its first
// annotations, and for a GitHub Actions job the last bytes of its log.
// LogCut says the log ran past logLimit, so Log is the end of its first
// logLimit bytes. LogError says why an Actions job has no Log: GitHub's
// answer for a job log it does not find or no longer keeps, or
// keyBlockTail.
type CheckLog struct {
	ID                            int64
	Name, Status, Conclusion, App string
	DetailsURL, Title, Summary    string
	Annotations                   []Annotation
	Log, LogError                 string
	LogCut, OnActions             bool
}

// CheckNotOnHeadError refuses a check run that is not on the pull
// request's head commit.
type CheckNotOnHeadError struct {
	ID         int64
	Repository string
	Number     int
}

func (e *CheckNotOnHeadError) Error() string {
	return fmt.Sprintf("not found: check run %d is not on %s#%d's head", e.ID, e.Repository, e.Number)
}

func (e *CheckNotOnHeadError) Is(target error) bool { return target == ErrNotFound }

// MemberCheckLog reads check run checkRunID of fullName#number with
// member's own GitHub sign-in, read and verified again for this call, and
// refuses it unless it is on the pull request's head. For a GitHub Actions
// job it keeps the last tailBytes of the job's log. check runs before the
// sign-in is read, before every request and after the log is read.
func (s *Service) MemberCheckLog(ctx context.Context, member domain.MemberID, fullName string, number int, checkRunID int64, tailBytes int, check func(context.Context) error) (Account, CheckLog, error) {
	if !validFullName(fullName) || number <= 0 || checkRunID <= 0 || tailBytes <= 0 {
		return Account{}, CheckLog{}, errors.New("github: check log needs an owner/name on github.com, a positive number, check run id and tail")
	}
	if err := check(ctx); err != nil {
		return Account{}, CheckLog{}, err
	}
	token, account, credErr := s.existingCredentials(ctx, member)
	if credErr != nil {
		return Account{}, CheckLog{}, credErr
	}
	get := func(path string, dst any) error {
		if err := check(ctx); err != nil {
			return err
		}
		_, err := s.get(ctx, token, path, dst)
		return err
	}
	var pull struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := get("/repos/"+fullName+"/pulls/"+strconv.Itoa(number), &pull); err != nil {
		return Account{}, CheckLog{}, err
	}
	notOnHead := &CheckNotOnHeadError{ID: checkRunID, Repository: fullName, Number: number}
	runPath := "/repos/" + fullName + "/check-runs/" + strconv.FormatInt(checkRunID, 10)
	var run struct {
		ID         int64  `json:"id"`
		HeadSHA    string `json:"head_sha"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		DetailsURL string `json:"details_url"`
		App        struct {
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"app"`
		Output struct {
			Title       string `json:"title"`
			Summary     string `json:"summary"`
			Annotations int    `json:"annotations_count"`
		} `json:"output"`
	}
	if err := get(runPath, &run); errors.Is(err, ErrNotFound) {
		return Account{}, CheckLog{}, notOnHead
	} else if err != nil {
		return Account{}, CheckLog{}, err
	}
	if !validSHA(pull.Head.SHA) || run.ID != checkRunID || run.HeadSHA != pull.Head.SHA {
		return Account{}, CheckLog{}, notOnHead
	}
	l := CheckLog{ID: run.ID, Name: run.Name, Status: run.Status, Conclusion: run.Conclusion, App: run.App.Name, DetailsURL: run.DetailsURL,
		Title: run.Output.Title, Summary: truncate(run.Output.Summary, summaryMax), Annotations: []Annotation{}, OnActions: run.App.Slug == "github-actions"}
	if run.Output.Annotations > 0 {
		var annotations []struct {
			Path      string `json:"path"`
			StartLine int    `json:"start_line"`
			Message   string `json:"message"`
		}
		if err := get(runPath+"/annotations?per_page="+strconv.Itoa(annotationsMax), &annotations); err != nil {
			return Account{}, CheckLog{}, err
		}
		for _, a := range annotations[:min(len(annotations), annotationsMax)] {
			l.Annotations = append(l.Annotations, Annotation{Path: a.Path, StartLine: a.StartLine, Message: truncate(a.Message, annotationMax)})
		}
	}
	if !l.OnActions {
		return account, l, nil
	}
	if err := check(ctx); err != nil {
		return Account{}, CheckLog{}, err
	}
	// A GitHub Actions check run's id is its job's id, but for a check run
	// an action creates.
	location, err := s.jobLogLocation(ctx, token, "/repos/"+fullName+"/actions/jobs/"+strconv.FormatInt(checkRunID, 10)+"/logs")
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone) {
		l.LogError = err.Error()
		return account, l, nil
	}
	if err != nil {
		return Account{}, CheckLog{}, err
	}
	if err = check(ctx); err != nil {
		return Account{}, CheckLog{}, err
	}
	l.Log, l.LogCut, l.LogError, err = s.logTail(ctx, location, tailBytes)
	if err != nil {
		return Account{}, CheckLog{}, err
	}
	if err = check(ctx); err != nil {
		return Account{}, CheckLog{}, err
	}
	return account, l, nil
}

// jobLogLocation is where the job log endpoint at path redirects to: an
// https URL without userinfo, which is read without the token.
func (s *Service) jobLogLocation(ctx context.Context, token, path string) (*url.URL, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := apiRequest(ctx, token, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Do(req)
	if err != nil {
		return nil, transportError(ctx, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusFound {
		if response.StatusCode == http.StatusOK {
			return nil, errors.New("github: job log endpoint did not redirect")
		}
		return nil, responseError(response, token, time.Now())
	}
	location, err := url.Parse(response.Header.Get("Location"))
	if err != nil || location.Scheme != "https" || location.Host == "" || location.User != nil {
		return nil, errors.New("github: job log redirect is not an https URL")
	}
	return location, nil
}

// logTail streams at most logLimit bytes of the log at location and keeps
// the whole lines of their last tail bytes. A tail that would start inside
// a key block starts after its END line, and is empty with why set when it
// holds none. cut says the log was longer.
func (s *Service) logTail(ctx context.Context, location *url.URL, tail int) (string, bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return "", false, "", errors.New("github: invalid job log request")
	}
	response, err := s.client.Do(req)
	if err != nil {
		return "", false, "", transportError(ctx, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", false, "", fmt.Errorf("github: job log: %s", statusLine(response.StatusCode, ""))
	}
	body := io.LimitReader(response.Body, logLimit)
	// One byte more than the tail shows whether the tail starts a line.
	kept := make([]byte, 0, 2*(tail+1))
	chunk := make([]byte, 32*1024)
	var lines keyLines
	for {
		n, err := body.Read(chunk)
		lines.scan(chunk[:n])
		kept = append(kept, chunk[:n]...)
		if len(kept) > tail+1 {
			kept = append(kept[:0], kept[len(kept)-tail-1:]...)
			lines.forget(lines.read - int64(len(kept)))
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", false, "", transportError(ctx, err)
		}
	}
	n, _ := io.ReadFull(response.Body, make([]byte, 1))
	cut := n == 1
	if len(kept) > tail {
		kept = afterLine(kept)
		if lines.openAt(lines.read - int64(len(kept))) {
			end := bytes.Index(kept, []byte(endMarker))
			if end < 0 {
				return "", cut, keyBlockTail, nil
			}
			kept = afterLine(kept[end:])
		}
	}
	if cut {
		kept = kept[:bytes.LastIndexByte(kept, '\n')+1]
	}
	return strings.ToValidUTF8(string(kept), "\uFFFD"), cut, "", nil
}

const (
	beginMarker = "-----BEGIN "
	endMarker   = "-----END "
)

// keyLines follows, line by line, whether a log is inside a key block: a
// line holding a BEGIN marker opens one and a line holding an END marker
// closes it; on a line holding both, the later one counts.
type keyLines struct {
	read int64
	// line is the end of the current line so far, long enough to hold a
	// marker that a read splits.
	line   []byte
	marker int
	open   bool
	// starts are the offsets of the lines that start in the kept bytes,
	// each with whether a key block is open there.
	starts []lineStart
}

type lineStart struct {
	offset int64
	open   bool
}

func (k *keyLines) scan(b []byte) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		part := b
		if i >= 0 {
			part = b[:i]
		}
		k.line = append(k.line, part...)
		if begin, end := bytes.LastIndex(k.line, []byte(beginMarker)), bytes.LastIndex(k.line, []byte(endMarker)); begin > end {
			k.marker = 1
		} else if end > begin {
			k.marker = -1
		}
		if keep := len(beginMarker) - 1; len(k.line) > keep {
			k.line = append(k.line[:0], k.line[len(k.line)-keep:]...)
		}
		if i < 0 {
			k.read += int64(len(b))
			return
		}
		if k.marker != 0 {
			k.open = k.marker > 0
		}
		k.line, k.marker = k.line[:0], 0
		k.read += int64(i + 1)
		k.starts = append(k.starts, lineStart{offset: k.read, open: k.open})
		b = b[i+1:]
	}
}

// forget drops the line starts before offset.
func (k *keyLines) forget(offset int64) {
	i := 0
	for i < len(k.starts) && k.starts[i].offset < offset {
		i++
	}
	k.starts = append(k.starts[:0], k.starts[i:]...)
}

// openAt reports whether a key block is open at the line that starts at
// offset.
func (k *keyLines) openAt(offset int64) bool {
	for _, s := range k.starts {
		if s.offset == offset {
			return s.open
		}
	}
	return false
}

// afterLine is what follows b's first line break, nil without one.
func afterLine(b []byte) []byte {
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return nil
	}
	return b[i+1:]
}

func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("github: API request: %w", ctx.Err())
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return unreachableError("github: API request timed out")
	}
	return unreachableError("github: API request failed")
}
