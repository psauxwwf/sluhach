// Package notify sends desktop notifications.
package notify

import (
	"fmt"

	"github.com/gen2brain/beeep"
)

const appName = "Sluhach"

// Notify sends a desktop notification with the given title and text. If icon
// is empty, a default recording icon is used.
func Notify(title, text string, icon ...string) error {
	if len(icon) == 0 {
		icon = append(icon, "media-record-symbolic")
	}
	beeep.AppName = appName
	if err := beeep.Notify(title, text, icon[0]); err != nil {
		return fmt.Errorf("send notification: %w", err)
	}
	return nil
}
