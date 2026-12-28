//go:build !darwin && !linux

package update

import (
	"os"
)

// MaaMac is released only for Darwin.  Keep other targets buildable for static
// analysis; their repair path uses a recoverable three-rename exchange.
func exchangeDirectories(left, right string) error {
	backup := right + ".maamac-swap"
	if err := os.Rename(right, backup); err != nil {
		return err
	}
	if err := os.Rename(left, right); err != nil {
		_ = os.Rename(backup, right)
		return err
	}
	if err := os.Rename(backup, left); err != nil {
		_ = os.Rename(right, left)
		_ = os.Rename(backup, right)
		return err
	}
	return nil
}
