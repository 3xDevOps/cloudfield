//go:build !linux

package server

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/assistant"
)

type InstallController struct{}
type installations struct {
	installs *assistant.EnvironmentInstalls
}

func (InstallController) prepare(context.Context, *Server, *Config, *artifact.Folder) (*installations, error) {
	return nil, errors.New("Environment publication requires a Linux server")
}
