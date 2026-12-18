//go:build !windows

package aimode

import "errors"

// clickAt is only meaningful on Windows, where Google's file chooser is a
// native dialog.
func clickAt(x, y int) error {
	return errors.New("native file dialog clicks require Windows")
}
