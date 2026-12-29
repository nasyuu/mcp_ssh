//go:build windows

package files

import (
	"math"
	"syscall"
	"unsafe"
)

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	procGetDiskFreeSpaceExW = kernel32.NewProc("GetDiskFreeSpaceExW")
)

// freeBytes returns the space available to the caller on the volume holding p.
func freeBytes(p string) (int64, bool) {
	ptr, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return 0, false
	}
	var available, total, totalFree uint64
	ok, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ok == 0 {
		return 0, false
	}
	if available > math.MaxInt64 {
		return math.MaxInt64, true
	}
	return int64(available), true
}
