package carry

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// QuestionOwn are the answer.questions condition's own facts: the question
// as classed and the option ids it lists now.
type QuestionOwn struct {
	Question class.QuestionFacts `json:"question"`
	Options  []string            `json:"options"`
}

// PermissionOwn are the answer.permissions condition's own facts.
type PermissionOwn struct {
	Permission class.PermissionFacts `json:"permission"`
}

// Reader reads a call's facts as they are now.
type Reader func(ctx context.Context, c Call) (CallFacts, error)

var errNoReader = errors.New("carry: no fact reader for this condition")

// AnswerQuestions decides a question answered alone with one listed option.
type AnswerQuestions struct{ Read Reader }

// AnswerPermissions decides a permission reply given alone, once.
type AnswerPermissions struct{ Read Reader }

const (
	answerVersion = 1
	answerStep    = stepAnswers
)

var answerLevels = []int{1, 2, 3}

func (AnswerQuestions) Capability() store.GrantCapability   { return store.CapAnswerQuestions }
func (AnswerQuestions) Name() string                        { return string(store.CapAnswerQuestions) }
func (AnswerQuestions) Version() int                        { return answerVersion }
func (AnswerQuestions) Levels() []int                       { return answerLevels }
func (AnswerQuestions) Methods() []string                   { return []string{"question.answer"} }
func (AnswerQuestions) Step() int                           { return answerStep }
func (AnswerPermissions) Capability() store.GrantCapability { return store.CapAnswerPermissions }
func (AnswerPermissions) Name() string                      { return string(store.CapAnswerPermissions) }
func (AnswerPermissions) Version() int                      { return answerVersion }
func (AnswerPermissions) Levels() []int                     { return answerLevels }
func (AnswerPermissions) Methods() []string                 { return []string{"run.input.respond"} }
func (AnswerPermissions) Step() int                         { return answerStep }

func (a AnswerQuestions) Facts(ctx context.Context, c Call) (CallFacts, error) {
	return read(ctx, a.Read, c)
}

func (a AnswerPermissions) Facts(ctx context.Context, c Call) (CallFacts, error) {
	return read(ctx, a.Read, c)
}

func (a AnswerQuestions) Recheck(ctx context.Context, facts, shown CallFacts) ([]string, error) {
	return recheck(ctx, a.Read, facts, shown)
}

func (a AnswerPermissions) Recheck(ctx context.Context, facts, shown CallFacts) ([]string, error) {
	return recheck(ctx, a.Read, facts, shown)
}

func (a AnswerQuestions) Check(c Call, f CallFacts) Verdict {
	var own QuestionOwn
	if err := json.Unmarshal(f.Own, &own); err != nil {
		return refuse(reason.ReadError, err.Error())
	}
	a2 := class.AnswerFacts{Kind: class.AnswerQuestion, Option: c.Option}
	return Judge(a.Capability(), a.Step(), f.Common, answer(f.Common, own.Question, a2, c, own.Options, none))
}

// onceKinds are the only permission options answered alone.
var onceKinds = []string{"allow_once", "reject_once"}

func (a AnswerPermissions) Check(c Call, f CallFacts) Verdict {
	var own PermissionOwn
	if err := json.Unmarshal(f.Own, &own); err != nil {
		return refuse(reason.ReadError, err.Error())
	}
	kinds := own.Permission.OptionKinds
	once := func() (reason.Reason, string) {
		if kind := kinds[c.Option]; !slices.Contains(onceKinds, kind) {
			return reason.Floor, kind
		}
		return "", ""
	}
	a2 := class.AnswerFacts{Kind: class.AnswerPermission, Option: c.Option}
	return Judge(a.Capability(), a.Step(), f.Common, answer(f.Common, class.QuestionFacts{}, a2, c, slices.Collect(maps.Keys(kinds)), once))
}

func none() (reason.Reason, string) { return "", "" }

// chosen is the code of an answer that is not one listed option alone.
func chosen(c Call, listed []string) reason.Reason {
	switch {
	case c.Text != "" || c.Values:
		return reason.FreeText
	case !slices.Contains(listed, c.Option):
		return reason.NoListedOption
	}
	return ""
}

func read(ctx context.Context, r Reader, c Call) (CallFacts, error) {
	if r == nil {
		return CallFacts{}, errNoReader
	}
	return r(ctx, c)
}

// recheck reads the call's facts again and names the common facts that
// changed against those shown, "own" when the condition's own did.
func recheck(ctx context.Context, r Reader, facts, shown CallFacts) ([]string, error) {
	now, err := read(ctx, r, facts.Call)
	if err != nil {
		return nil, err
	}
	a, err := fields(now.Common)
	if err != nil {
		return nil, err
	}
	b, err := fields(shown.Common)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, k := range slices.Sorted(maps.Keys(a)) {
		if string(a[k]) != string(b[k]) {
			changed = append(changed, k)
		}
	}
	if string(now.Own) != string(shown.Own) {
		changed = append(changed, "own")
	}
	return changed, nil
}

func fields(c Common) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	return m, json.Unmarshal(raw, &m)
}
