package sshd

import (
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/portable"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// recipeLabel names the recipe in left_out.
const recipeLabel = "~/" + protocol.EnvRecipePath

// exportRecipe adds the caller's environment recipe to f when they keep
// one. A recipe the home refuses, that is too large, binary or holds a
// control character, or in which
// the scanner finds something is left out with its reason.
func (s *Server) exportRecipe(member domain.MemberID, f *portable.File) error {
	content, err := s.cfg.Homes.HomeReadExisting(member, protocol.EnvRecipePath, portable.MaxAgentFileBytes)
	var refusal *memberhome.HomeError
	switch {
	case errors.Is(err, memberhome.ErrConfigNotFound):
	case errors.Is(err, memberhome.ErrConfigTooLarge):
		f.Leave(recipeLabel, "over the 256 KiB limit")
	case errors.As(err, &refusal):
		f.Leave(recipeLabel, refused(err))
	case err != nil:
		return homeFailure(err)
	default:
		f.SetRecipe(recipeLabel, content)
	}
	return nil
}

// planRecipe plans the file's recipe for the caller's home, where it is
// written and never run. refusal is why the caller may not use their home.
func (s *Server) planRecipe(member domain.MemberID, r *portable.Recipe, refusal *protocol.Error, overwrite bool) (protocol.MemberImportItem, []byte) {
	content := r.Content()
	it := protocol.MemberImportItem{Item: portable.SectionRecipe, Path: protocol.EnvRecipePath, Size: len(content), SHA256: r.SHA256}
	switch reason := portable.Secret(string(content)); {
	case reason != "":
		it = hidden(it, reason)
	case refusal != nil:
		it.Outcome, it.Reason = protocol.ImportLeave, refusal.Message
	case len(content) > portable.MaxAgentFileBytes:
		it.Outcome, it.Reason = protocol.ImportLeave, "over the 256 KiB limit"
	case portable.Binary(content):
		it.Outcome, it.Reason = protocol.ImportLeave, "binary file"
	case portable.Control(string(content)) != "":
		it.Outcome, it.Reason = protocol.ImportLeave, portable.Control(string(content))
	default:
		s.planWrite(member, &it, content, overwrite)
	}
	return it, content
}
