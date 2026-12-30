package update

import "golang.org/x/sys/unix"

func cloneRuntimeTree(src, dst string) bool {
	return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) == nil
}
