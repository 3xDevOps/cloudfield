package class

import (
	"strings"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Request kinds a session's agent raises, as acphost names them.
const (
	RequestPermission = "permission"
	RequestQuestion   = "question"
)

// PermissionFacts are a pending request's typed facts. A permission request
// has no stored verdict: it is classed when it is decided.
type PermissionFacts struct {
	Run       RunFacts
	RequestID string
	Kind      string // RequestPermission | RequestQuestion
	ToolKind  string
	// OptionKinds maps each option id to its ACP kind: allow_once,
	// allow_always, reject_once or reject_always.
	OptionKinds map[string]string
	HasSchema   bool
	URL         bool
}

// PermissionClass is the verdict of answering p with option for member.
func PermissionClass(p PermissionFacts, member domain.MemberID, option string, r Reading) Verdict {
	var v Verdict
	optionKind := p.OptionKinds[option]
	if strings.HasPrefix(p.RequestID, domain.SudoRequestPrefix) {
		v = v.Raise(only(Authority, Reason{Code: reason.ElevatedPermission, Detail: p.RequestID}))
	}
	if strings.HasPrefix(p.RequestID, domain.CarryRequestPrefix) {
		v = v.Raise(only(Authority, Reason{Code: reason.CarryRequest, Detail: p.RequestID}))
	}
	if optionKind == "allow_always" || optionKind == "reject_always" {
		v = v.Raise(only(Authority, Reason{Code: reason.LastingPermission, Detail: option}))
	}
	switch p.Kind {
	case RequestQuestion:
	case RequestPermission:
		if !domain.AutoAllowToolKind(p.ToolKind) {
			v = v.Raise(only(Authority, Reason{Code: reason.ElevatedPermission, Detail: p.ToolKind}))
		}
	default:
		v = v.Raise(only(Authority, Reason{Code: reason.ElevatedPermission, Detail: p.Kind}))
	}
	if p.URL {
		v = v.Raise(only(Plain, Reason{Code: reason.LinkRequest}))
	}
	if p.HasSchema {
		v = v.Raise(only(Plain, Reason{Code: reason.FormRequest}))
	}
	if p.ToolKind == "delete" && !strings.HasPrefix(optionKind, "reject_") {
		v = v.Raise(Of(Irreversible, Reason{Code: reason.ToolDelete}))
	}
	return v.Raise(targetNow(p.Run, member, r))
}
