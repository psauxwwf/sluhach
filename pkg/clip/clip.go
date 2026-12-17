// Package clip copies text to the system clipboard.
package clip

import (
	"fmt"

	"github.com/atotto/clipboard"
)

// Clip writes s to the system clipboard.
func Clip(s string) error {
	if err := clipboard.WriteAll(s); err != nil {
		return fmt.Errorf("copy to clipboard: %w", err)
	}
	return nil
}
