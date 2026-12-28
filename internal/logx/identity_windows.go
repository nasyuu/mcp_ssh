//go:build windows

package logx

import (
	"fmt"
	"os"
	"syscall"
)

// fileIdentity returns "<volume-serial>:<file-index-high>:<file-index-low>",
// the Windows counterpart of the Unix "dev:inode" pair, obtained the same way
// os.SameFile obtains it. Only when the file index cannot be queried does it
// fall back to "size:<size>:<unix-mtime-nanos>", which also changes on every
// append and therefore makes rotation detection unreliable.
func fileIdentity(path string, fi os.FileInfo) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return sizeMtimeIdentity(fi)
	}
	attrs := uint32(syscall.FILE_FLAG_BACKUP_SEMANTICS | syscall.FILE_FLAG_OPEN_REPARSE_POINT)
	h, err := syscall.CreateFile(p, 0, 0, nil, syscall.OPEN_EXISTING, attrs, 0)
	if err != nil {
		return sizeMtimeIdentity(fi)
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return sizeMtimeIdentity(fi)
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
}

func sizeMtimeIdentity(fi os.FileInfo) string {
	return fmt.Sprintf("size:%d:%d", fi.Size(), fi.ModTime().UnixNano())
}
