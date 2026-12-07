//go:build windows

package workspace

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsFileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func downloadRevisionPlatformIdentity(file *os.File, info os.FileInfo) string {
	if file == nil {
		return ""
	}
	handle := windows.Handle(file.Fd())
	var parts string
	var byHandle windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &byHandle); err == nil {
		parts += fmt.Sprintf(":Vol=%d:IdxH=%d:IdxL=%d", byHandle.VolumeSerialNumber, byHandle.FileIndexHigh, byHandle.FileIndexLow)
	}
	var basic windowsFileBasicInfo
	if err := windows.GetFileInformationByHandleEx(
		handle,
		windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)),
		uint32(unsafe.Sizeof(basic)),
	); err == nil {
		parts += fmt.Sprintf(":Change=%d:Attr=%d", basic.ChangeTime, basic.FileAttributes)
	}
	return parts
}
