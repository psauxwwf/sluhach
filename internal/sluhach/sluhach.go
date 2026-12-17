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
func NewCommand(cfg *config.Config, serviceRoot string, output io.Writer) *cobra.Command {
	profiles := btprofile.New()
	root := command.New(command.Deps{
		Recognizer:   stt.NewWithBackend(cfg.ModelDir, cfg.Backend),
		Models:       models.New(cfg.ModelDir),
		Service:      service.New(serviceRoot),
		ModelDir:     cfg.ModelDir,
		ControlRoot:  serviceRoot,
		Backend:      cfg.Backend,
		Input:        cfg.Input,
		Language:     cfg.Language,
		PrepareInput: profiles.Prepare,
	})
	if output != nil {
		root.SetOut(output)
	}
	return root
}
