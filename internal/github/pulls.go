package github

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// filesPerPage is GitHub's largest page of a pull request's files;
// maxFilesPages is the last page it serves, as it lists at most 3000.
const (
	filesPerPage  = 100
	maxFilesPages = 30
)

type PullFile struct {
	Path, Status         string
	Additions, Deletions int
}

// PullDetails is a pull request's size and the check runs on its head
// commit, the first hundred of ChecksTotal. Files is one page of its
// changed files when one was asked for; NextFilesPage is the page after it
// while files remain.
type PullDetails struct {
	Number                             int
	State, Title, HeadSHA              string
	Additions, Deletions, ChangedFiles int
	Checks                             []CheckRun
	ChecksTotal                        int
	Files                              []PullFile
	NextFilesPage                      int
}

// MemberPullDetails reads fullName#number with member's own GitHub sign-in,
// read and verified again for this call, and filesPage of its files when
// filesPage is positive, refused when the pull request moved during the
// read. check runs before the sign-in is read and before every request, so
// access revoked mid-read stops it with check's error.
func (s *Service) MemberPullDetails(ctx context.Context, member domain.MemberID, fullName string, number, filesPage int, check func(context.Context) error) (Account, PullDetails, error) {
	if !ValidFullName(fullName) || number <= 0 {
		return Account{}, PullDetails{}, errors.New("github: pull request must be an owner/name on github.com and a positive number")
	}
	if filesPage < 0 || filesPage > maxFilesPages {
		return Account{}, PullDetails{}, errors.New("github: files page must be between 1 and " + strconv.Itoa(maxFilesPages))
	}
	if err := check(ctx); err != nil {
		return Account{}, PullDetails{}, err
	}
	token, account, err := s.existingCredentials(ctx, member)
	if err != nil {
		return Account{}, PullDetails{}, err
	}
	get := func(path string, dst any) error {
		if err := check(ctx); err != nil {
			return err
		}
		_, err := s.get(ctx, token, path, dst)
		return err
	}
	pullPath := "/repos/" + fullName + "/pulls/" + strconv.Itoa(number)
	var pull struct {
		Number   int        `json:"number"`
		Title    string     `json:"title"`
		State    string     `json:"state"`
		MergedAt *time.Time `json:"merged_at"`
		Head     struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Additions    int `json:"additions"`
		Deletions    int `json:"deletions"`
		ChangedFiles int `json:"changed_files"`
	}
	if err := get(pullPath, &pull); err != nil {
		return Account{}, PullDetails{}, err
	}
	if pull.Number != number || pull.State != "open" && pull.State != "closed" || !validSHA(pull.Head.SHA) {
		return Account{}, PullDetails{}, errors.New("github: API returned invalid pull request metadata")
	}
	d := PullDetails{Number: number, State: pull.State, Title: pull.Title, HeadSHA: pull.Head.SHA,
		Additions: pull.Additions, Deletions: pull.Deletions, ChangedFiles: pull.ChangedFiles, Checks: []CheckRun{}}
	if pull.MergedAt != nil {
		d.State = "merged"
	}
	var runs struct {
		Total int `json:"total_count"`
		Runs  []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			App        struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := get("/repos/"+fullName+"/commits/"+d.HeadSHA+"/check-runs?per_page=100", &runs); err != nil {
		return Account{}, PullDetails{}, err
	}
	d.ChecksTotal = runs.Total
	for _, r := range runs.Runs[:min(len(runs.Runs), 100)] {
		d.Checks = append(d.Checks, CheckRun{ID: r.ID, Name: r.Name, Status: r.Status, Conclusion: r.Conclusion, App: r.App.Name, AppID: r.App.ID})
	}
	if filesPage == 0 {
		return account, d, nil
	}
	var files []struct {
		Filename  string `json:"filename"`
		Status    string `json:"status"`
		Additions int    `json:"additions"`
		Deletions int    `json:"deletions"`
	}
	query := url.Values{"per_page": {strconv.Itoa(filesPerPage)}, "page": {strconv.Itoa(filesPage)}}
	if err := get(pullPath+"/files?"+query.Encode(), &files); err != nil {
		return Account{}, PullDetails{}, err
	}
	if len(files) > filesPerPage {
		return Account{}, PullDetails{}, errors.New("github: API returned too many files in one page")
	}
	// GitHub reads the files of the pull request's head at that request,
	// so a push since the metadata would pair one head with another's files.
	var again struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		ChangedFiles int `json:"changed_files"`
	}
	if err := get(pullPath, &again); err != nil {
		return Account{}, PullDetails{}, err
	}
	if again.Head.SHA != d.HeadSHA || again.ChangedFiles != d.ChangedFiles {
		return Account{}, PullDetails{}, errors.New("github: pull request " + fullName + "#" + strconv.Itoa(number) + " changed while it was read; read it again")
	}
	d.Files = make([]PullFile, 0, len(files))
	for _, f := range files {
		d.Files = append(d.Files, PullFile{Path: f.Filename, Status: f.Status, Additions: f.Additions, Deletions: f.Deletions})
	}
	if len(files) == filesPerPage && filesPage*filesPerPage < d.ChangedFiles && filesPage < maxFilesPages {
		d.NextFilesPage = filesPage + 1
	}
	return account, d, nil
}
