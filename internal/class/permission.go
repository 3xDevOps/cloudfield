package class

import (
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Request kinds a session's agent raises, as acphost names them.
const (
	RequestPermission = "permission"
	RequestQuestion   = "question"
)

// ACP option kinds.
const (
	OptionAllowOnce    = "allow_once"
	OptionRejectOnce   = "reject_once"
	OptionAllowAlways  = "allow_always"
	OptionRejectAlways = "reject_always"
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

// requestMarks are the raises a request id alone decides.
func requestMarks(id string) Verdict {
	var v Verdict
	if strings.HasPrefix(id, domain.SudoRequestPrefix) {
		v = v.Raise(only(Authority, Reason{Code: reason.ElevatedPermission, Detail: id}))
	}
	if strings.HasPrefix(id, domain.CarryRequestPrefix) {
		v = v.Raise(only(Authority, Reason{Code: reason.CarryRequest, Detail: id}))
	}
	return v
}

// PermissionClass is the verdict of answering p with option for member. A
// tool permission is answered alone only with an option of a known once
// kind.
func PermissionClass(p PermissionFacts, member domain.MemberID, option string, r Reading) Verdict {
	v := requestMarks(p.RequestID)
	optionKind := p.OptionKinds[option]
	switch optionKind {
	case OptionAllowAlways, OptionRejectAlways:
		v = v.Raise(only(Authority, Reason{Code: reason.LastingPermission, Detail: option}))
	case OptionAllowOnce, OptionRejectOnce:
	default:
		if p.Kind == RequestPermission {
			v = v.Raise(only(Authority, Reason{Code: reason.FactsUnreadable, Detail: fmt.Sprintf("option %q has kind %q", option, optionKind)}))
		}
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
	if p.ToolKind == "delete" && optionKind != OptionRejectOnce {
		v = v.Raise(Of(Irreversible, Reason{Code: reason.ToolDelete}))
	}
	return v.Raise(targetNow(p.Run, member, r))
}
