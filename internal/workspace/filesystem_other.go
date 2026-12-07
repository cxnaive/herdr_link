//go:build !windows

package workspace

import "context"

func isVirtualFilesystemRoot(workspace string) bool { return false }

func rejectInvalidWorkspaceRoot(path string) bool { return false }

func clientDirectoryRoot(canonical string) string { return canonical }

func splitVirtualFilesystemPath(cleanPath string) (driveSeg, driveRoot, rel string, ok bool) {
	return "", "", "", false
}

func listVirtualFilesystemDrives(ctx context.Context, cursor string, limit int) (DirectoryPage, error) {
	return DirectoryPage{}, publicError("Workspace directory is unavailable")
}
