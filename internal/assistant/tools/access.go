package tools

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// accessTiers are the methods the assistant reaches only while the
// server's assistant-access option is on, by the bridge, the raw socket or
// an approved card.
var accessTiers = map[string]string{}

// tier is method's tier and whether the socket serves it: tiers always,
// accessTiers only with Access.
func (s *Server) tier(method string) (string, bool) {
	if tier, ok := tiers[method]; ok {
		return tier, true
	}
	tier, ok := accessTiers[method]
	return tier, ok && s.Access
}

// Reachable refuses a method the socket does not serve, as dispatch does,
// for a call that runs outside dispatch, such as an approved card's.
func (s *Server) Reachable(method string) *protocol.Error {
	if _, ok := s.tier(method); ok {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeMethodNotFound, Message: fmt.Sprintf(
		"method not found: %s; allowed methods: %s", method, strings.Join(s.allowedMethods(), ", "))}
}

func (s *Server) allowedMethods() []string {
	names := slices.Collect(maps.Keys(tiers))
	if s.Access {
		names = slices.AppendSeq(names, maps.Keys(accessTiers))
	}
	slices.Sort(names)
	return names
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read,
// until restore: no method is behind the option yet.
func AccessMethodForTest(method string, confirmed bool) (restore func()) {
	tier := tierRead
	if confirmed {
		tier = tierConfirmed
	}
	accessTiers[method] = tier
	return func() { delete(accessTiers, method) }
}
