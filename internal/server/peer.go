package server

import "errors"

func (cfg *Config) checkTeamOptions() error {
	if !cfg.AssistantTeam {
		return nil
	}
	if !cfg.AssistantMemory {
		return errors.New("server: -assistant-team requires -assistant-memory")
	}
	return errors.New("server: -assistant-team requires active Assistant context checks")
}
