// Package classtest holds fakes for internal/class and the method class rows
// until the Assistant's method table carries them.
package classtest

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/class"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Reader is a class.Reader over maps. A missing entry is an error, and Err,
// when set, is returned by every read.
type Reader struct {
	Runs        map[domain.RunID]class.RunFacts
	Questions   map[string]Question
	Permissions map[string]class.PermissionFacts // by request id
	Warnings    map[domain.RunID][]string
	Budgets     map[domain.WorkspaceID]string
	RoomAskers  map[string]domain.MemberID // by correlation id
	Relays      map[string][]domain.RunID  // by watch id
	Err         error
}

// Question is a stored question.
type Question struct {
	Facts   class.QuestionFacts
	Verdict class.Verdict
}

func (f *Reader) Run(_ context.Context, id domain.RunID) (class.RunFacts, error) {
	if f.Err != nil {
		return class.RunFacts{}, f.Err
	}
	t, ok := f.Runs[id]
	if !ok {
		return class.RunFacts{}, fmt.Errorf("run %s not found", id)
	}
	return t, nil
}

func (f *Reader) Question(_ context.Context, id string) (class.QuestionFacts, class.Verdict, error) {
	if f.Err != nil {
		return class.QuestionFacts{}, class.Verdict{}, f.Err
	}
	q, ok := f.Questions[id]
	if !ok {
		return class.QuestionFacts{}, class.Verdict{}, fmt.Errorf("question %s not found", id)
	}
	return q.Facts, q.Verdict, nil
}

func (f *Reader) Permission(_ context.Context, _ domain.RunID, request string) (class.PermissionFacts, error) {
	if f.Err != nil {
		return class.PermissionFacts{}, f.Err
	}
	p, ok := f.Permissions[request]
	if !ok {
		return class.PermissionFacts{}, fmt.Errorf("request %s not found", request)
	}
	return p, nil
}

func (f *Reader) CloseWarnings(_ context.Context, run domain.RunID) ([]string, error) {
	return f.Warnings[run], f.Err
}

func (f *Reader) Budget(_ context.Context, ws domain.WorkspaceID) (string, error) {
	if f.Err != nil {
		return "", f.Err
	}
	return f.Budgets[ws], nil
}

func (f *Reader) RoomQuestionFrom(_ context.Context, _ domain.RunID, correlation string) (domain.MemberID, error) {
	return f.RoomAskers[correlation], f.Err
}

func (f *Reader) WatchRelays(_ context.Context, watch string) ([]domain.RunID, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	runs, ok := f.Relays[watch]
	if !ok {
		return nil, fmt.Errorf("watch %s not found", watch)
	}
	return runs, nil
}

// Carry is a class.Carry over a map; a missing run is not carried.
type Carry map[domain.RunID]class.CarryFacts

func (c Carry) CarryOf(_ context.Context, run domain.RunID) (class.CarryFacts, error) {
	return c[run], nil
}

// ClassOf is the verdict of one call of method by Methods.
func ClassOf(ctx context.Context, r class.Reader, member domain.MemberID, method string, params json.RawMessage, reading class.Reading) class.Verdict {
	row, ok := Methods[method]
	if !ok {
		return class.OfMethod(ctx, r, member, method, nil, params, reading)
	}
	return class.OfMethod(ctx, r, member, method, &row, params, reading)
}
