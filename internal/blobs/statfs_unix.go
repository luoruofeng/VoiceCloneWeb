//go:build darwin || linux

package blobs

import "syscall"

type syscallStatfs struct {
	buf syscall.Statfs_t
}

func statfs(path string, s *syscallStatfs) error {
	return syscall.Statfs(path, &s.buf)
}

func (s *syscallStatfs) freeBytes() uint64 {
	return uint64(s.buf.Bavail) * uint64(s.buf.Bsize)
}
