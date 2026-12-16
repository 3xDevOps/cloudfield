package tools

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/contextlevel"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// audiences are req's non-empty free-text params and who reads each. A
// param whose reader cannot be read has no audience, which asks first.
func (s *Server) audiences(ctx context.Context, req protocol.Request) []contextlevel.AudienceOf {
	var out []contextlevel.AudienceOf
	add := func(param, text string, a contextlevel.Audience, tree domain.RunID) {
		if text != "" {
			out = append(out, contextlevel.AudienceOf{Param: param, Audience: a, Tree: tree})
		}
	}
	switch req.Method {
	case protocol.MethodRunLaunch:
		var p struct {
			Task   string `json:"task"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(req.Params, &p)
		add("task", p.Task, contextlevel.ToOwnTree, "")
		add("reason", p.Reason, contextlevel.ToMember, "")
	case protocol.MethodTemplateLaunch:
		var p struct {
			Params map[string]string `json:"params"`
			Reason string            `json:"reason"`
		}
		_ = json.Unmarshal(req.Params, &p)
		for name, v := range p.Params {
			add("params."+name, v, contextlevel.ToOwnTree, "")
		}
		add("reason", p.Reason, contextlevel.ToMember, "")
	case protocol.MethodRunInject:
		p, _ := protocol.DecodeParams[protocol.RunInjectParams](req.Params)
		a, tree := s.sessionAudience(ctx, p.RunID)
		add("message", p.Message, a, tree)
	case protocol.MethodRunRoomPost:
		p, _ := protocol.DecodeParams[protocol.RunRoomPostParams](req.Params)
		a, tree := s.sessionAudience(ctx, p.RunID)
		add("body", p.Body, a, tree)
	case protocol.MethodRunInputRespond:
		p, _ := protocol.DecodeParams[protocol.RunInputRespondParams](req.Params)
		if len(p.Values) > 0 {
			a, tree := s.sessionAudience(ctx, p.RunID)
			values, _ := json.Marshal(p.Values)
			add("values", string(values), a, tree)
		}
	case protocol.MethodQuestionAnswer:
		p, _ := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params)
		if p.Text != "" {
			a, tree := s.sessionAudience(ctx, s.questionRun(ctx, p.QuestionID))
			add("text", p.Text, a, tree)
		}
	case protocol.MethodMemoryAdd:
		p, _ := protocol.DecodeParams[protocol.MemoryAddParams](req.Params)
		a := contextlevel.ToTeam
		if p.Scope == "member" {
			a = contextlevel.ToOwnAny
		}
		add("text", p.Text, a, "")
	case protocol.MethodRunPRCreate:
		p, _ := protocol.DecodeParams[protocol.RunPRCreateParams](req.Params)
		add("title", p.Title, contextlevel.Outward, "")
		add("body", p.Body, contextlevel.Outward, "")
	case protocol.MethodAssistantRemember:
		p, _ := protocol.DecodeParams[protocol.AssistantRememberParams](req.Params)
		add("text", p.Text, contextlevel.ToMember, "")
	case protocol.MethodWatchCreate:
		p, _ := protocol.DecodeParams[protocol.WatchCreateParams](req.Params)
		add("label", p.Label, contextlevel.ToMember, "")
	case protocol.MethodWatchUpdate:
		p, _ := protocol.DecodeParams[protocol.WatchUpdateParams](req.Params)
		if p.Label != nil {
			add("label", *p.Label, contextlevel.ToMember, "")
		}
	}
	return out
}

// sessionAudience is who reads words sent to session id: the member's own
// tree, or the team when another member owns it. With the session unread
// it is no audience.
func (s *Server) sessionAudience(ctx context.Context, id string) (contextlevel.Audience, domain.RunID) {
	if id == "" {
		return 0, ""
	}
	params, _ := json.Marshal(protocol.RunIDParams{RunID: id})
	run, rpcErr := s.getRun(ctx, params)
	if rpcErr != nil {
		return 0, ""
	}
	if run.MemberID != s.Member {
		return contextlevel.ToTeam, ""
	}
	if run.RootRunID != "" {
		return contextlevel.ToOwnTree, domain.RunID(run.RootRunID)
	}
	return contextlevel.ToOwnTree, domain.RunID(run.ID)
}

// questionRun is the session that asked question id, as Needs you lists it.
func (s *Server) questionRun(ctx context.Context, id string) string {
	var res protocol.AttentionListResult
	if s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res) != nil {
		return ""
	}
	for _, it := range append(res.Items, res.Defaulted...) {
		if q := it.Question; q != nil && q.ID == id {
			return it.RunID
		}
	}
	return ""
}
