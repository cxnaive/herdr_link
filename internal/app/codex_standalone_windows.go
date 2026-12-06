package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	codexWindowsProcessHandleInformation = 51
	codexWindowsFileInternalInformation  = 6
	codexWindowsFileTypeDisk             = 1
	codexWindowsMaxProcessHandles        = 65536
	codexWindowsMaxHandleBufferBytes     = 16 * 1024 * 1024
)

type codexWindowsProcessHandleEntry struct {
	HandleValue      uintptr
	HandleCount      uintptr
	PointerCount     uintptr
	GrantedAccess    uint32
	ObjectTypeIndex  uint32
	HandleAttributes uint32
	Reserved         uint32
}

var codexWindowsFileObjectType atomic.Uint32

// Query open-file owners and test read exclusion without taking, releasing,
// deleting or writing a Codex lock. File existence alone never binds a thread.
func codexProcessWriters(pid int, root string) (map[string]string, error) {
	if pid <= 0 || pid == os.Getpid() || !filepath.IsAbs(root) {
		return nil, errCodexProcessStart
	}
	birth, err := codexProcessStart(pid)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(root), "thread-writer-locks")
	dir, err = codexWindowsLockDirectory(dir)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	fileType, haveType := codexWindowsDiscoverFileObjectType(windows.Handle(f.Fd()))
	entries, err := f.ReadDir(4097)
	f.Close()
	if err != nil || len(entries) > 4096 {
		return nil, errCodexProcessStart
	}
	var openFiles map[uint64]struct{}
	haveOpenFiles := false
	if haveType {
		openFiles, haveOpenFiles = codexWindowsOpenDiskFiles(pid, birth, fileType)
	}
	type lockCandidate struct {
		id   string
		path string
	}
	candidates := make([]lockCandidate, 0, len(entries))
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".lock")
		if !strings.HasSuffix(entry.Name(), ".lock") || !codexBindingID.MatchString(id) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if haveOpenFiles {
			fileIndex, exists, err := codexWindowsPathFileIndex(path)
			if err != nil {
				return nil, err
			}
			if !exists {
				continue
			}
			if _, ok := openFiles[fileIndex]; !ok {
				continue
			}
		}
		candidates = append(candidates, lockCandidate{id: strings.ToLower(id), path: path})
	}
	if len(candidates) > 64 && haveOpenFiles {
		return nil, errCodexProcessStart
	}
	result := map[string]string{}
	if haveOpenFiles && len(candidates) > 1 {
		type candidateResult struct {
			id       string
			identity string
			owned    bool
			err      error
		}
		outcomes := make([]candidateResult, len(candidates))
		slots := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, c := range candidates {
			wg.Add(1)
			go func(idx int, cand lockCandidate) {
				defer wg.Done()
				slots <- struct{}{}
				defer func() { <-slots }()
				identity, owned, e := codexWindowsWriterCandidate(cand.path, pid)
				outcomes[idx] = candidateResult{id: cand.id, identity: identity, owned: owned, err: e}
			}(i, c)
		}
		wg.Wait()
		for _, out := range outcomes {
			if out.err != nil {
				return nil, out.err
			}
			if out.owned {
				result[out.id] = out.identity
			}
			if len(result) > 64 {
				return nil, errCodexProcessStart
			}
		}
	} else {
		for _, c := range candidates {
			var identity string
			var owned bool
			var e error
			if haveOpenFiles {
				identity, owned, e = codexWindowsWriterCandidate(c.path, pid)
			} else {
				identity, owned, e = codexWindowsWriter(c.path, pid)
			}
			if e != nil {
				return nil, e
			}
			if owned {
				result[c.id] = identity
			}
			if len(result) > 64 {
				return nil, errCodexProcessStart
			}
		}
	}
	after, e := codexProcessStart(pid)
	if e != nil || after != birth {
		return nil, errCodexProcessStart
	}
	return result, nil
}

func codexWindowsQueryProcessHandles(h windows.Handle) ([]codexWindowsProcessHandleEntry, error) {
	if !codexProcessProofSupported() {
		return nil, errCodexProcessStart
	}
	size := uint32(64 * 1024)
	for attempt := 0; attempt < 4; attempt++ {
		buf := make([]byte, size)
		var retLen uint32
		err := windows.NtQueryInformationProcess(h, codexWindowsProcessHandleInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)), &retLen)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			next := size * 2
			if retLen+4096 > next {
				next = retLen + 4096
			}
			if next > codexWindowsMaxHandleBufferBytes {
				return nil, errCodexProcessStart
			}
			size = next
			continue
		}
		if err != nil {
			return nil, err
		}
		header := 2 * unsafe.Sizeof(uintptr(0))
		if uintptr(len(buf)) < header {
			return nil, errCodexProcessStart
		}
		count := *(*uintptr)(unsafe.Pointer(&buf[0]))
		entrySize := unsafe.Sizeof(codexWindowsProcessHandleEntry{})
		if count > codexWindowsMaxProcessHandles || header+count*entrySize > uintptr(len(buf)) {
			return nil, errCodexProcessStart
		}
		if count == 0 {
			return nil, nil
		}
		entries := unsafe.Slice((*codexWindowsProcessHandleEntry)(unsafe.Pointer(&buf[header])), int(count))
		return slices.Clone(entries), nil
	}
	return nil, errCodexProcessStart
}

func codexWindowsDiscoverFileObjectType(dirHandle windows.Handle) (uint32, bool) {
	if cached := codexWindowsFileObjectType.Load(); cached != 0 {
		return cached, true
	}
	entries, err := codexWindowsQueryProcessHandles(windows.CurrentProcess())
	if err != nil {
		return 0, false
	}
	target := uintptr(dirHandle)
	for _, entry := range entries {
		if entry.HandleValue == target && entry.ObjectTypeIndex != 0 {
			codexWindowsFileObjectType.Store(entry.ObjectTypeIndex)
			return entry.ObjectTypeIndex, true
		}
	}
	return 0, false
}

// Enumerate only pid's own open disk file indices via per-process
// ProcessHandleInformation (instead of scanning the system handle table once
// per lock file). Duplicating with zero access and querying
// FileInternalInformation (class 6) requires no read/write rights on pid's
// handles and succeeds for every NTFS disk file. If any handle cannot be
// inspected safely, return ok=false so the caller falls back to full per-file
// inspection without missing a writer.
func codexWindowsOpenDiskFiles(pid int, expectedBirth string, fileType uint32) (map[uint64]struct{}, bool) {
	if !codexProcessProofSupported() {
		return nil, false
	}
	hProc, birth, err := codexWindowsHandleWithRights(pid, windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_DUP_HANDLE)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(hProc)
	if birth != expectedBirth {
		return nil, false
	}
	entries, err := codexWindowsQueryProcessHandles(hProc)
	if err != nil {
		return nil, false
	}
	cur := windows.CurrentProcess()
	files := make(map[uint64]struct{}, 16)
	for _, entry := range entries {
		if entry.ObjectTypeIndex != fileType {
			continue
		}
		var dup windows.Handle
		err := windows.DuplicateHandle(hProc, windows.Handle(entry.HandleValue), cur, &dup, 0, false, 0)
		if err != nil {
			if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
				continue
			}
			return nil, false
		}
		ft, ftErr := windows.GetFileType(dup)
		if ftErr == nil && ft == codexWindowsFileTypeDisk {
			var indexNumber uint64
			var ios windows.IO_STATUS_BLOCK
			if windows.NtQueryInformationFile(dup, &ios, (*byte)(unsafe.Pointer(&indexNumber)), uint32(unsafe.Sizeof(indexNumber)), codexWindowsFileInternalInformation) != nil {
				windows.CloseHandle(dup)
				return nil, false
			}
			files[indexNumber] = struct{}{}
		}
		windows.CloseHandle(dup)
	}
	return files, true
}

func codexWindowsPathFileIndex(path string) (uint64, bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, false, errCodexProcessStart
	}
	return uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow), true, nil
}

// EvalSymlinks also expands 8.3 names and normalizes case on Windows.
// Check reparse points explicitly instead of treating spelling as identity.
func codexWindowsLockDirectory(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errCodexProcessStart
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	for path := filepath.Clean(dir); ; path = filepath.Dir(path) {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return "", err
		}
		attrs, err := windows.GetFileAttributes(name)
		if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return "", errCodexProcessStart
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	original, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	resolved, err := os.Stat(canonical)
	if err != nil || !os.SameFile(original, resolved) {
		return "", errCodexProcessStart
	}
	return canonical, nil
}

func codexFileUsers(h windows.Handle) ([]uint64, error) {
	// This NT structure requires pointer alignment even on amd64.
	words := make([]uint64, 1025)
	var ios windows.IO_STATUS_BLOCK
	if err := windows.NtQueryInformationFile(h, &ios, (*byte)(unsafe.Pointer(&words[0])), uint32(len(words)*8), 47); err != nil {
		return nil, err
	}
	n := words[0]
	if n > 1024 || ios.Information < uintptr((n+1)*8) {
		return nil, errCodexProcessStart
	}
	users := slices.Clone(words[1 : n+1])
	// Concurrent Relay requests can open additional read-only inspection handles.
	// They cannot own the lock and must not change the external-owner snapshot.
	users = slices.DeleteFunc(users, func(pid uint64) bool { return pid == uint64(os.Getpid()) })
	slices.Sort(users)
	return slices.Compact(users), nil
}

func codexHasExclusiveWholeFileLock(f *os.File) bool {
	// Codex holds a whole-file exclusive lock, including bytes past EOF. Shared
	// locks, unlocked handles and a lock on just the first byte are insufficient.
	var probe [1]byte
	for _, offset := range []int64{0, 4096, 1 << 62} {
		if _, err := f.ReadAt(probe[:], offset); !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return false
		}
	}
	return true
}

// codexWindowsWriterCandidate verifies a lock file already matched against pid's
// open handle table. Checking the exclusive whole-file lock before and after a
// single FileProcessIdsUsingFileInformation query rejects unlocked/shared/partial
// handles immediately and halves expensive global kernel handle-table scans.
func codexWindowsWriterCandidate(path string, pid int) (string, bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return "", false, errCodexProcessStart
	}
	opened, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	named, err := os.Lstat(path)
	if err != nil || !named.Mode().IsRegular() || !os.SameFile(opened, named) {
		return "", false, errCodexProcessStart
	}
	if !codexHasExclusiveWholeFileLock(f) {
		return "", false, errCodexProcessStart
	}
	users, err := codexFileUsers(h)
	if err != nil {
		return "", false, err
	}
	if !slices.Contains(users, uint64(pid)) {
		return "", false, nil
	}
	// Another process with an open handle makes lock ownership ambiguous.
	for _, user := range users {
		if user != uint64(pid) {
			return "", false, errCodexProcessStart
		}
	}
	if !codexHasExclusiveWholeFileLock(f) {
		return "", false, errCodexProcessStart
	}
	named, err = os.Lstat(path)
	if err != nil || !os.SameFile(opened, named) {
		return "", false, errCodexProcessStart
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), true, nil
}

func codexWindowsWriter(path string, pid int) (string, bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	users, err := codexFileUsers(h)
	if err != nil {
		return "", false, err
	}
	if !slices.Contains(users, uint64(pid)) {
		return "", false, nil
	}
	// Another process with an open handle makes lock ownership ambiguous.
	for _, user := range users {
		if user != uint64(pid) {
			return "", false, errCodexProcessStart
		}
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return "", false, errCodexProcessStart
	}
	opened, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	named, err := os.Lstat(path)
	if err != nil || !named.Mode().IsRegular() || !os.SameFile(opened, named) {
		return "", false, errCodexProcessStart
	}
	if !codexHasExclusiveWholeFileLock(f) {
		return "", false, errCodexProcessStart
	}
	after, err := codexFileUsers(h)
	if err != nil || !slices.Equal(after, users) {
		return "", false, errCodexProcessStart
	}
	named, err = os.Lstat(path)
	if err != nil || !os.SameFile(opened, named) {
		return "", false, errCodexProcessStart
	}
	return fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow), true, nil
}
