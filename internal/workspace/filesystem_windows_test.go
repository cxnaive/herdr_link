//go:build windows

package workspace

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func windowsVirtualPath(t *testing.T, nativePath string) string {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(nativePath)
	if err != nil {
		t.Fatal(err)
	}
	slashed := filepath.ToSlash(canonical)
	if len(slashed) < 2 || slashed[1] != ':' {
		t.Fatalf("unexpected Windows path %q", slashed)
	}
	return slashed
}

func TestWindowsVirtualFilesystemReadsDrivePathsAndPreservesClientPath(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "cloud-provenance-schema-v1.md")
	content := []byte("# Cloud Provenance Schema\n\n中文内容验证\n")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatal(err)
	}

	virtualPath := windowsVirtualPath(t, filePath)
	lowerDrivePath := strings.ToLower(virtualPath[:1]) + virtualPath[1:]

	for _, candidate := range []string{virtualPath, lowerDrivePath} {
		meta, err := ReadDownloadChunk("/", candidate, "", "", true)
		if err != nil {
			t.Fatalf("ReadDownloadChunk metadata(%q): %v", candidate, err)
		}
		if meta.Path != candidate || !meta.PreviewAvailable || meta.Kind != "text" || meta.Size != int64(len(content)) {
			t.Fatalf("metadata(%q) = %+v", candidate, meta)
		}

		chunk, err := ReadDownloadChunk("/", candidate, "", meta.DownloadRevision, false)
		if err != nil {
			t.Fatalf("ReadDownloadChunk data(%q): %v", candidate, err)
		}
		rawDownload, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil || chunk.Path != candidate || !bytes.Equal(rawDownload, content) {
			t.Fatalf("download(%q) mismatch: path=%q err=%v", candidate, chunk.Path, err)
		}

		doc, err := ReadDocumentFile("/", candidate)
		if err != nil {
			t.Fatalf("ReadDocumentFile(%q): %v", candidate, err)
		}
		rawDoc, err := base64.StdEncoding.DecodeString(doc.Data)
		if err != nil || doc.Path != candidate || doc.Kind != "text" || !bytes.Equal(rawDoc, content) {
			t.Fatalf("document(%q) mismatch: %+v err=%v", candidate, doc, err)
		}

		preview, err := ReadFile("/", candidate)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", candidate, err)
		}
		if preview.Path != candidate || preview.Kind != "text" || preview.Text != string(content) {
			t.Fatalf("ReadFile(%q) = %+v", candidate, preview)
		}
	}
}

func TestWindowsDirectoryListingRootFormatAndVirtualDrives(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "docs", "note.md"), "# note\n")

	workspacePage, err := ListDirectory(t.Context(), dir, "", "", 50)
	if err != nil {
		t.Fatalf("workspace ListDirectory: %v", err)
	}
	if !strings.HasPrefix(workspacePage.Root, "/") || workspacePage.Path != "" {
		t.Fatalf("workspace directory root must be slash-prefixed for clients: %+v", workspacePage)
	}

	drivesPage, err := ListDirectory(t.Context(), "/", "", "", 50)
	if err != nil {
		t.Fatalf("virtual root ListDirectory: %v", err)
	}
	if drivesPage.Root != "/" || drivesPage.Path != "" || drivesPage.Revision == "" || len(drivesPage.Entries) == 0 {
		t.Fatalf("unexpected drives page: %+v", drivesPage)
	}

	virtualDir := windowsVirtualPath(t, dir)
	expectedDrive := strings.ToUpper(virtualDir[:2])
	foundDrive := false
	for _, entry := range drivesPage.Entries {
		if entry.Kind != "directory" || entry.Path != entry.Name || len(entry.Name) != 2 || entry.Name[1] != ':' {
			t.Fatalf("unexpected drive entry: %+v", entry)
		}
		if entry.Name == expectedDrive {
			foundDrive = true
		}
	}
	if !foundDrive {
		t.Fatalf("expected drive %s in %+v", expectedDrive, drivesPage.Entries)
	}

	if drivesPage.Total > 1 {
		first, err := ListDirectory(t.Context(), "/", "", "", 1)
		if err != nil || len(first.Entries) != 1 || first.NextCursor == "" {
			t.Fatalf("first drive page: %+v %v", first, err)
		}
		second, err := ListDirectory(t.Context(), "/", "", first.NextCursor, 1)
		if err != nil || len(second.Entries) != 1 || second.Entries[0].Path == first.Entries[0].Path {
			t.Fatalf("second drive page: %+v %v", second, err)
		}
	}

	driveRootPage, err := ListDirectory(t.Context(), "/", expectedDrive, "", 20)
	if err != nil {
		t.Fatalf("ListDirectory(%q): %v", expectedDrive, err)
	}
	if driveRootPage.Root != "/" || driveRootPage.Path != expectedDrive {
		t.Fatalf("unexpected drive root metadata: %+v", driveRootPage)
	}
	for _, entry := range driveRootPage.Entries {
		if entry.Path != expectedDrive+"/"+entry.Name {
			t.Fatalf("drive root child path = %q, want %q", entry.Path, expectedDrive+"/"+entry.Name)
		}
	}

	nestedPage, err := ListDirectory(t.Context(), "/", virtualDir+"/docs", "", 20)
	if err != nil {
		t.Fatalf("nested virtual ListDirectory: %v", err)
	}
	if nestedPage.Root != "/" || nestedPage.Path != virtualDir+"/docs" || len(nestedPage.Entries) != 1 || nestedPage.Entries[0].Path != virtualDir+"/docs/note.md" {
		t.Fatalf("unexpected nested virtual page: %+v", nestedPage)
	}
}

func TestWindowsFilesystemBoundariesStayFailClosed(t *testing.T) {
	workspaceDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.md")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideVirtual := windowsVirtualPath(t, outsideFile)
	outsideDrive := outsideVirtual[:2]

	// Workspace-scoped reads must never switch to a drive path.
	if _, err := ReadDocumentFile(workspaceDir, outsideVirtual); err == nil {
		t.Fatalf("workspace-scoped ReadDocumentFile accepted drive path %q", outsideVirtual)
	}
	if _, err := ReadDownloadChunk(workspaceDir, outsideVirtual, "", "", true); err == nil {
		t.Fatalf("workspace-scoped ReadDownloadChunk accepted drive path %q", outsideVirtual)
	}
	if _, err := ReadFile(workspaceDir, outsideVirtual); err == nil {
		t.Fatalf("workspace-scoped ReadFile accepted drive path %q", outsideVirtual)
	}
	if _, err := ListDirectory(t.Context(), workspaceDir, outsideDrive, "", 10); err == nil {
		t.Fatalf("workspace-scoped ListDirectory accepted drive root %q", outsideDrive)
	}

	// Workspace-only operations must reject the virtual root "/".
	if _, err := TreeFor("/"); err == nil {
		t.Fatal("TreeFor(\"/\") unexpectedly succeeded on Windows")
	}
	if _, err := GitStatusFor(t.Context(), "/"); err == nil {
		t.Fatal("GitStatusFor(\"/\") unexpectedly succeeded on Windows")
	}

	// Virtual filesystem root must reject traversal, UNC/device paths, ADS, and malformed drive prefixes.
	unsafe := []string{
		"",
		".",
		outsideDrive,
		outsideDrive + "/",
		"Users/missing.txt",
		outsideDrive + "Users/missing.txt",
		"1:/missing.txt",
		"../secret.md",
		outsideDrive + "/../" + outsideVirtual,
		"//localhost/c$/Windows/win.ini",
		`\\?\` + outsideFile,
		outsideDrive + "/CON",
		outsideVirtual + ":stream",
	}
	for _, candidate := range unsafe {
		if _, err := ReadDocumentFile("/", candidate); err == nil {
			t.Errorf("virtual ReadDocumentFile(%q) unexpectedly succeeded", candidate)
		}
		if _, err := ReadDownloadChunk("/", candidate, "", "", true); err == nil {
			t.Errorf("virtual ReadDownloadChunk(%q) unexpectedly succeeded", candidate)
		}
		if _, err := ReadFile("/", candidate); err == nil {
			t.Errorf("virtual ReadFile(%q) unexpectedly succeeded", candidate)
		}
	}

	// Missing file on an existing drive should still report standard not-found error.
	missingPath := windowsVirtualPath(t, outsideDir) + "/definitely-missing-file.md"
	_, err := ReadDocumentFile("/", missingPath)
	if err == nil || err.Error() != "Workspace file was not found" {
		t.Fatalf("missing virtual file error = %v, want %q", err, "Workspace file was not found")
	}
}
