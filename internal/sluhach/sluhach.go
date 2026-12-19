// Package sluhach wires configuration, speech recognition, model management
// and the background service into the CLI command tree.
package sluhach

import (
	"io"

	"sluhach/internal/btprofile"
	"sluhach/internal/command"
	"sluhach/internal/config"
	"sluhach/internal/service"

	"sluhach/pkg/models"
	"sluhach/pkg/stt"

	"github.com/spf13/cobra"
)

// NewCommand builds the root CLI command using production dependencies.
// Output receives command results; nil keeps Cobra's default stdout.
func NewCommand(cfg *config.Config, output io.Writer) *cobra.Command {
	profiles := btprofile.New(btprofile.Options{
		Enabled:         cfg.Pactl.Enabled,
		Command:         cfg.Pactl.Command,
		SourcePrefix:    cfg.Pactl.SourcePrefix,
		CardPrefix:      cfg.Pactl.CardPrefix,
		DefaultSources:  cfg.Pactl.DefaultSources,
		HeadsetProfiles: cfg.Pactl.HeadsetProfiles,
	})
	root := command.New(command.Deps{
		Recognizer:   stt.NewWithBackend(cfg.ModelDir, cfg.Backend),
		Models:       models.New(cfg.ModelDir),
		Service:      service.New(cfg.Service.RuntimeDir),
		ModelDir:     cfg.ModelDir,
		ControlRoot:  cfg.Service.RuntimeDir,
		Model:        cfg.Model,
		Backend:      cfg.Backend,
		Input:        cfg.Input,
		Sources:      cfg.Sources,
		Language:     cfg.Language,
		Wait:         cfg.Wait,
		Typing:       cfg.Typing,
		ClipEnabled:  cfg.Clip.Enabled,
		IdleTimeout:  cfg.Service.IdleTimeout,
		PrepareInput: profiles.Prepare,
	})
	if output != nil {
		root.SetOut(output)
	}
	return root
}
