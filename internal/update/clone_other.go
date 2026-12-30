//go:build !darwin

package update

func cloneRuntimeTree(src, dst string) bool { return false }
