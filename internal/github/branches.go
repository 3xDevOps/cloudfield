package github

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type pullBranch struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo struct {
		Name string `json:"full_name"`
	} `json:"repo"`
}

type openPull struct {
	Number int        `json:"number"`
	State  string     `json:"state"`
	Title  string     `json:"title"`
	Head   pullBranch `json:"head"`
	Base   pullBranch `json:"base"`
}

func (p openPull) branch(repo string) (domain.BranchPR, error) {
	if p.Number < 1 || !strings.EqualFold(p.Base.Repo.Name, repo) || !ValidFullName(p.Head.Repo.Name) || !validSHA(p.Head.SHA) ||
		!domain.ValidMirrorBranch(p.Head.Ref) || !domain.ValidMirrorBranch(p.Base.Ref) {
		return domain.BranchPR{}, errors.New("github: pull request has no usable head or base")
	}
	return domain.BranchPR{Number: p.Number, Title: p.Title, Repository: p.Base.Repo.Name, HeadRepository: p.Head.Repo.Name, HeadBranch: p.Head.Ref, BaseBranch: p.Base.Ref}, nil
}

// PullHead reads the launcher's view of a specific PR, including its exact
// commit, independently of any previously displayed page.
func (s *Service) PullHead(ctx context.Context, member domain.MemberID, repo string, number int) (domain.BranchPR, string, error) {
	if !ValidFullName(repo) || number <= 0 {
		return domain.BranchPR{}, "", errors.New("github: expected an owner/name and a positive pull request number")
	}
	token, _, err := s.existingCredentials(ctx, member)
	if err != nil {
		return domain.BranchPR{}, "", err
	}
	var p openPull
	if _, err = s.get(ctx, token, "/repos/"+repo+"/pulls/"+strconv.Itoa(number), &p); err != nil {
		return domain.BranchPR{}, "", err
	}
	if p.Number != number || p.State != "open" {
		return domain.BranchPR{}, "", fmt.Errorf("github: #%d is not an open pull request in %s", number, repo)
	}
	pr, err := p.branch(repo)
	return pr, p.Head.SHA, err
}

// OpenPulls filters each page locally. Workspace searches can contain
// private branch names that must not be sent to GitHub.
func (s *Service) OpenPulls(ctx context.Context, member domain.MemberID, repo, query string, page int) ([]domain.BranchPR, bool, error) {
	if !ValidFullName(repo) || page < 1 {
		return nil, false, errors.New("github: expected an owner/name and a positive page")
	}
	token, _, err := s.existingCredentials(ctx, member)
	if err != nil {
		return nil, false, err
	}
	var pulls []openPull
	header, err := s.get(ctx, token, "/repos/"+repo+"/pulls?state=open&per_page=50&page="+strconv.Itoa(page), &pulls)
	if err != nil {
		return nil, false, err
	}
	_, more := nextLink(header.Values("Link"))
	query = strings.ToLower(query)
	var found []domain.BranchPR
	for _, p := range pulls {
		if p.State != "open" || query != "" && !strings.Contains(strings.ToLower(p.Title), query) && !strings.Contains(strings.ToLower(p.Head.Ref), query) && !strings.Contains(strconv.Itoa(p.Number), query) {
			continue
		}
		pr, err := p.branch(repo)
		if err != nil {
			// GitHub can still list a PR whose fork was deleted.
			continue
		}
		found = append(found, pr)
	}
	return found, more, nil
}
