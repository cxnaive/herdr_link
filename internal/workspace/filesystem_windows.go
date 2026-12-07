//go:build windows

package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows"
)

func isVirtualFilesystemRoot(workspace string) bool {
	return strings.TrimSpace(workspace) == "/"
}

func rejectInvalidWorkspaceRoot(path string) bool {
	return path == "/" || path == `\`
}

func clientDirectoryRoot(canonical string) string {
	slashed := filepath.ToSlash(canonical)
	if strings.HasPrefix(slashed, "/") {
		return slashed
	}
	return "/" + slashed
}

func splitVirtualFilesystemPath(cleanPath string) (driveSeg, driveRoot, rel string, ok bool) {
	seg, rest, hasSlash := strings.Cut(cleanPath, "/")
	if len(seg) != 2 || seg[1] != ':' {
		return "", "", "", false
	}
	c := seg[0]
	if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
		return "", "", "", false
	}
	driveRoot = strings.ToUpper(seg[:1]) + `:\`
	if !hasSlash {
		return seg, driveRoot, "", true
	}
	return seg, driveRoot, rest, true
}

func listVirtualFilesystemDrives(ctx context.Context, cursor string, limit int) (DirectoryPage, error) {
	if err := ctx.Err(); err != nil {
		return DirectoryPage{}, publicError("Directory read cancelled; please retry")
	}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return DirectoryPage{}, publicError("Workspace directory could not be read")
	}
	drives := make([]TreeEntry, 0, 8)
	skipped := 0
	for i := 0; i < 26; i++ {
		if err := ctx.Err(); err != nil {
			return DirectoryPage{}, publicError("Directory read cancelled; please retry")
		}
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		name := fmt.Sprintf("%c:", 'A'+i)
		rootPath := name + `\`
		rootPtr, ptrErr := windows.UTF16PtrFromString(rootPath)
		if ptrErr != nil {
			skipped++
			continue
		}
		driveType := windows.GetDriveType(rootPtr)
		if driveType == windows.DRIVE_UNKNOWN || driveType == windows.DRIVE_NO_ROOT_DIR {
			skipped++
			continue
		}
		info, statErr := os.Stat(rootPath)
		if statErr != nil || !info.IsDir() {
			skipped++
			continue
		}
		drives = append(drives, TreeEntry{
			Path: name,
			Name: name,
			Kind: "directory",
			Size: 0,
		})
	}
	sort.Slice(drives, func(i, j int) bool { return directoryLess(drives[i], drives[j]) })

	var revInput strings.Builder
	revInput.WriteString("windows-drives")
	for _, entry := range drives {
		revInput.WriteByte(0)
		revInput.WriteString(entry.Name)
	}
	revision := fmt.Sprintf("%x", sha256.Sum256([]byte(revInput.String())))

	var afterEntry TreeEntry
	if cursor != "" {
		raw, decErr := base64.RawURLEncoding.DecodeString(cursor)
		var value directoryCursor
		if decErr != nil || json.Unmarshal(raw, &value) != nil || value.Revision != revision || value.Name == "" || strings.ContainsAny(value.Name, "/\\\x00") || (value.Kind != "file" && value.Kind != "directory") {
			return DirectoryPage{}, publicError("Directory changed or cursor expired; refresh this directory")
		}
		afterEntry = TreeEntry{Name: value.Name, Kind: value.Kind}
	}

	page := DirectoryPage{
		Root:     "/",
		Path:     "",
		Entries:  []TreeEntry{},
		Revision: revision,
		Total:    len(drives),
		Skipped:  skipped,
	}
	remaining := make([]TreeEntry, 0, len(drives))
	for _, item := range drives {
		if cursor != "" && !directoryLess(afterEntry, item) {
			continue
		}
		remaining = append(remaining, item)
	}
	encodedBytes := 0
	for _, item := range remaining {
		encoded, _ := json.Marshal(item)
		if len(page.Entries) >= limit || encodedBytes+len(encoded) > 192*1024 {
			break
		}
		page.Entries = append(page.Entries, item)
		encodedBytes += len(encoded)
	}
	if len(page.Entries) < len(remaining) && len(page.Entries) > 0 {
		last := page.Entries[len(page.Entries)-1]
		raw, _ := json.Marshal(directoryCursor{Revision: revision, Name: last.Name, Kind: last.Kind})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}
