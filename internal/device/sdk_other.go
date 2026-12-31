//go:build !darwin

package device

import "os"

// Only used by the offline package tests outside macOS.
func publishNewDirectory(src, dest string) error {
	return os.Rename(src, dest)
}

func cloneAPK(fd uintptr, dest string) bool { return false }
