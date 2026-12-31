package operator

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"unicode/utf8"
)

// MembershipRequest names one account of one team.
type MembershipRequest struct {
	Team     string `json:"team"`
	Provider string `json:"provider"`
	Subject  string `json:"subject"`
}

var (
	ErrNoTeam    = errors.New("no operator file has been accepted")
	ErrOtherTeam = errors.New("team is not this server's team")
)

var providerName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var subjectText = regexp.MustCompile(`^[!-~]{1,255}$`)

// ParseMembershipTeam accepts only the team of a local checkpoint request.
func ParseMembershipTeam(data []byte) (string, error) {
	var team string
	fields := object{"team": &team}
	if !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || len(fields) != 0 || !teamID.MatchString(team) {
		return "", errors.New("invalid membership team")
	}
	return team, nil
}

// ParseMembershipRequest reads exactly the three string keys.
func ParseMembershipRequest(data []byte) (MembershipRequest, error) {
	var v MembershipRequest
	fields := object{"team": &v.Team, "provider": &v.Provider, "subject": &v.Subject}
	if !utf8.Valid(data) {
		return v, errors.New("invalid UTF-8")
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return v, err
	}
	if len(fields) != 0 {
		return v, errors.New("expected team, provider and subject")
	}
	return v, v.validate()
}

func (v MembershipRequest) validate() error {
	if !teamID.MatchString(v.Team) {
		return errors.New("invalid team")
	}
	if !providerName.MatchString(v.Provider) {
		return errors.New("invalid provider")
	}
	if !subjectText.MatchString(v.Subject) {
		return errors.New("invalid subject")
	}
	if v.Provider == "github" {
		if n, err := strconv.ParseInt(v.Subject, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != v.Subject {
			return errors.New("invalid subject")
		}
	}
	return nil
}

// CheckTeam accepts only the team of the accepted operator file.
func (p *Policy) CheckTeam(team string) error {
	v := p.Current()
	if v.Seq == 0 || !teamID.MatchString(v.TeamID) {
		return ErrNoTeam
	}
	if team != v.TeamID {
		return ErrOtherTeam
	}
	return nil
}
