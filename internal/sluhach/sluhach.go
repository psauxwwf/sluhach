// Package sluhach wires configuration, speech recognition and model
// management into the CLI command tree.
package sluhach

import (
	"io"

	"sluhach/internal/btprofile"
	"sluhach/internal/command"
	"sluhach/internal/config"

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
		Recognizer:   stt.New(cfg.ModelDir),
		Models:       models.New(cfg.ModelDir),
		Model:        cfg.Model,
		Input:        cfg.Input,
		Sources:      cfg.Sources,
		Language:     cfg.Language,
		Wait:         cfg.Wait,
		ClipEnabled:  cfg.Clip.Enabled,
		PrepareInput: profiles.Prepare,
	})
	if output != nil {
		root.SetOut(output)
	}
	return root
}
