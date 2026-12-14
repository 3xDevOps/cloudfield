package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// accessTiers are the methods the assistant reaches only while the
// server's assistant-access option is on, by the bridge, the raw socket or
// an approved card.
var accessTiers = map[string]string{}

// fields is, per method of accessTiers, what secretscreen.Reply keeps of
// its reply: the fields the assistant receives, and where it names files.
var fields = map[string]secretscreen.Shape{}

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

func (s *Server) marked(ctx context.Context) bool {
	return s.Marked != nil && s.Marked(ctx)
}

func (s *Server) refuseAccess(method string) *protocol.Error {
	if s.RefuseAccess == nil {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " needs a turn the member started"}
	}
	return s.RefuseAccess(method)
}

// accessShape is what the screen keeps of method's reply, for a method of
// accessTiers, which is screened whatever its tier.
func accessShape(method string) (secretscreen.Shape, bool) {
	if _, ok := accessTiers[method]; !ok {
		return secretscreen.Shape{}, false
	}
	return fields[method], true
}

func screenError(method string, err error) *protocol.Error {
	if errors.Is(err, secretscreen.ErrCredentialFile) {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + err.Error()}
	}
	return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": " + err.Error()}
}

// AccessMethodForTest adds method to accessTiers, confirmed or a read, and
// its shape to fields, until restore: no method is behind the option yet.
func AccessMethodForTest(method string, confirmed bool, shape secretscreen.Shape) (restore func()) {
	tier := tierRead
	if confirmed {
		tier = tierConfirmed
	}
	accessTiers[method], fields[method] = tier, shape
	return func() {
		delete(accessTiers, method)
		delete(fields, method)
	}
}
