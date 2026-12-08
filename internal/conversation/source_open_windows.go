//go:build windows

package conversation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// openConversationSource opens a conversation file or directory read-only on
// Windows with FILE_SHARE_DELETE enabled alongside FILE_SHARE_READ and
// FILE_SHARE_WRITE. Go's os.Open omits FILE_SHARE_DELETE on Windows, which
// causes concurrent atomic rewrites (such as OMP's writeLinesAtomic rename and
// its .bak fallback) to fail with EPERM/EBUSY while Relay polls the transcript.
func openConversationSource(path string) (*os.File, error) {
	target := windowsExtendedPath(path)
	ptr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	handle, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), path)
	if file == nil {
		_ = windows.CloseHandle(handle)
		return nil, &os.PathError{Op: "open", Path: path, Err: errors.New("conversation source could not be opened")}
	}
	return file, nil
}

func windowsExtendedPath(path string) string {
	if len(path) < 248 || strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return path
	}
	cleaned := filepath.Clean(path)
	if !filepath.IsAbs(cleaned) {
		return path
	}
	if strings.HasPrefix(cleaned, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(cleaned, `\\`)
	}
	return `\\?\` + cleaned
}
