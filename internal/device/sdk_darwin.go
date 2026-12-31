package device

import "golang.org/x/sys/unix"

func publishNewDirectory(src, dest string) error {
	return unix.RenamexNp(src, dest, unix.RENAME_EXCL)
}

func cloneAPK(fd uintptr, dest string) bool {
	return unix.Fclonefileat(int(fd), unix.AT_FDCWD, dest, 0) == nil
}
