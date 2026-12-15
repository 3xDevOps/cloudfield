package server

import "errors"

func (cfg *Config) checkTeamOptions() error {
	if cfg.AssistantTeamResponder && !cfg.AssistantTeam {
		return errors.New("server: -assistant-team-responder requires -assistant-team")
	}
	if !cfg.AssistantTeam {
		return nil
	}
	if !cfg.AssistantMemory {
		return errors.New("server: -assistant-team requires -assistant-memory")
	}
	if cfg.AssistantTeamResponder {
		return errors.New("server: -assistant-team-responder requires the Assistant sandbox")
	}
	return errors.New("server: -assistant-team requires active Assistant context checks")
}
