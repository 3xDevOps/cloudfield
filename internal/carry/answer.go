package carry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// QuestionOwn are the answer.questions condition's own facts: the question
// as classed, its session, whether it is open and the option ids it lists
// now.
type QuestionOwn struct {
	ID       string              `json:"id"`
	Open     bool                `json:"open"`
	Question class.QuestionFacts `json:"question"`
	Run      class.RunFacts      `json:"run"`
	Options  []string            `json:"options"`
}

// PermissionOwn are the answer.permissions condition's own facts.
type PermissionOwn struct {
	Open       bool                  `json:"open"`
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
	if bad := decode(a, f, &own); bad != "" {
		return refuse(reason.ReadError, bad)
	}
	if bad := bound(c, f.Common, own.ID, own.Run.ID, own.Question.Run); bad != "" {
		return refuse(reason.ReadError, bad)
	}
	com := f.Common
	com.Class = class.QuestionClass(com.Class.Raise(class.OfQuestion(own.Question)), own.Run, com.Member, class.Reading{})
	listed := own.Options
	if !own.Open {
		listed = nil
	}
	an := class.AnswerFacts{Kind: class.AnswerQuestion, Option: c.Option}
	return judge(a.Capability(), a.Step(), com, answer(com, own.Question, an, c, listed))
}

func (a AnswerPermissions) Check(c Call, f CallFacts) Verdict {
	var own PermissionOwn
	if bad := decode(a, f, &own); bad != "" {
		return refuse(reason.ReadError, bad)
	}
	if bad := bound(c, f.Common, own.Permission.RequestID, own.Permission.Run.ID); bad != "" {
		return refuse(reason.ReadError, bad)
	}
	com := f.Common
	com.Class = com.Class.Raise(class.PermissionClass(own.Permission, com.Member, c.Option, class.Reading{}))
	kinds := own.Permission.OptionKinds
	var listed []string
	if own.Open {
		listed = slices.Collect(maps.Keys(kinds))
	}
	an := class.AnswerFacts{Kind: class.AnswerPermission, Option: c.Option}
	base := answer(com, class.QuestionFacts{}, an, c, listed)
	return judge(a.Capability(), a.Step(), com, func() (reason.Reason, string) {
		code, detail := base()
		if code != "" && code != reason.BringClass {
			return code, detail
		}
		if kind := kinds[c.Option]; !slices.Contains(onceKinds, kind) {
			return reason.Floor, kind
		}
		return code, detail
	})
}

// onceKinds are the only option kinds a permission reply is given alone
// with, whatever the request's kind.
var onceKinds = []string{class.OptionAllowOnce, class.OptionRejectOnce}

// decode reads f's own facts into own, or says why they cannot be used:
// facts of an older condition version, or no own section.
func decode(cond Condition, f CallFacts, own any) string {
	if f.Version != cond.Version() {
		return fmt.Sprintf("facts of version %d, condition version %d", f.Version, cond.Version())
	}
	if len(f.Own) == 0 || string(f.Own) == "null" {
		return "no facts of the " + cond.Name() + " condition"
	}
	if err := json.Unmarshal(f.Own, own); err != nil {
		return err.Error()
	}
	return ""
}

// bound says why facts read for one call cannot decide c: another member,
// session or item, or own facts of another session than runs names.
func bound(c Call, com Common, item string, runs ...domain.RunID) string {
	if c.Member != com.Member || c.Run != com.Run || c.Item != item || item == "" {
		return fmt.Sprintf("facts of %s/%s/%s, call %s/%s/%s", com.Member, com.Run, item, c.Member, c.Run, c.Item)
	}
	for _, run := range runs {
		if run != c.Run {
			return fmt.Sprintf("facts of item %s in %s, call in %s", item, run, c.Run)
		}
	}
	return ""
}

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
