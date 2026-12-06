//go:build unix

package sysinfo

import "golang.org/x/sys/unix"

func systemStatfs(path string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize) //nolint:gosec // block size is never negative
	return st.Bavail * bsize, st.Blocks * bsize, nil
}
