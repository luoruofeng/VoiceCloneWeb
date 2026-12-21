//go:build windows

package blobs

import (
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
)

type syscallStatfs struct {
	free uint64
}

func statfs(path string, s *syscallStatfs) error {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var freeAvail, total, totalFree uint64
	r1, _, e1 := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return e1
		}
		return syscall.EINVAL
	}
	s.free = freeAvail
	return nil
}

func (s *syscallStatfs) freeBytes() uint64 {
	return s.free
}
