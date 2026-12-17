package sluhach

import (
	"context"
	"fmt"

	"sluhach/internal/command"
	"sluhach/internal/config"
	"sluhach/internal/service"

	"sluhach/pkg/models"
	"sluhach/pkg/stt"
)

type Sluhach struct {
	cmd *command.Command
}

func New(
	serviceRoot string,
) (*Sluhach, error) {
	_config, err := config.New()
	if err != nil {
		return nil, fmt.Errorf("config error: %w", err)
	}
	_stt := stt.New(_config.ModelDir)
	_manager := models.New(_config.ModelDir)
	_service := service.New(serviceRoot)
	_cmd := command.New(
		_stt,
		_manager,
		_service,
		_config.ModelDir,
	)
	return &Sluhach{
		cmd: _cmd,
	}, nil
}

func (s *Sluhach) Start(ctx context.Context) error {
	return s.cmd.Execute(ctx)
}
