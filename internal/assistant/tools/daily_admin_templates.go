package tools

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	templateReply := []string{"template.name", "template.version"}
	scheduleReply := []string{"schedule.template", "schedule.cron", "schedule.next_fire_at"}
	for method, shape := range map[string]secretscreen.Shape{
		protocol.MethodTemplateSave:   {Params: protocol.TemplateSaveParams{}, Fields: templateReply},
		protocol.MethodTemplateDelete: {Params: protocol.TemplateDeleteParams{}, Fields: templateReply},
		protocol.MethodScheduleSave:   {Params: protocol.ScheduleSaveParams{}, Fields: scheduleReply},
		protocol.MethodScheduleDelete: {Params: protocol.ScheduleDeleteParams{}, Fields: scheduleReply},
		protocol.MethodMemoryRm:       {Params: protocol.MemoryRmParams{}, Fields: []string{"ids", "warnings"}},
	} {
		addAdminMethod(method, shape)
	}
}

// addAdminMethod serves method behind assistant-actions, confirmed on the
// card daily.admin.card writes of it, with shape.
func addAdminMethod(method string, shape secretscreen.Shape) {
	accessTiers[method] = tierConfirmed
	fields[method] = shape
	dailyMethods[method] = true
	actSummaries[method] = summarizeAdmin
	dailyFacts[method] = func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
		card, rpcErr := s.adminCard(ctx, method, params)
		return card.Facts, rpcErr
	}
}

// summarizeAdmin writes the card the server makes of an administration
// call, which refuses what the call's handler would refuse the member.
func summarizeAdmin(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	card, rpcErr := s.adminCard(ctx, req.Method, req.Params)
	if rpcErr != nil {
		return rpcErr
	}
	return s.dailyCard(ctx, req, c, card)
}

func (s *Server) adminCard(ctx context.Context, method string, params json.RawMessage) (protocol.DailyCard, *protocol.Error) {
	var card protocol.DailyCard
	return card, s.call(ctx, protocol.MethodDailyAdminCard, protocol.DailyAdminCardParams{Method: method, Params: params}, &card)
}
