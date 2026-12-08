//go:build windows

package conversation

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenConversationSourceAllowsWindowsAtomicRewriteWhileOpen(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "session.jsonl")
	tmp := filepath.Join(dir, ".session.jsonl.tmp")
	bak := filepath.Join(dir, "session.jsonl.1.bak")

	initial := "{\"type\":\"message\",\"message\":{\"role\":\"user\",\"content\":\"first\"}}\n"
	updated := initial + "{\"type\":\"message\",\"message\":{\"role\":\"assistant\",\"content\":\"second\"}}\n"
	if err := os.WriteFile(target, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	opened, err := openConversationSource(target)
	if err != nil {
		t.Fatalf("openConversationSource(target) error = %v", err)
	}
	defer opened.Close()

	beforeInfo, err := opened.Stat()
	if err != nil {
		t.Fatalf("opened.Stat() error = %v", err)
	}
	if !beforeInfo.Mode().IsRegular() {
		t.Fatalf("expected regular file mode, got %v", beforeInfo.Mode())
	}

	// Simulate OMP's Windows writeLinesAtomic fallback while Relay holds the
	// file open: move live file to .bak, rename .tmp into place, unlink .bak.
	if err := os.WriteFile(tmp, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, bak); err != nil {
		t.Fatalf("rename target -> bak blocked while open: %v", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		t.Fatalf("rename tmp -> target failed after moving target: %v", err)
	}
	if err := os.Remove(bak); err != nil {
		t.Fatalf("remove bak blocked while open: %v", err)
	}

	// Existing reader handle remains readable for the original snapshot.
	oldContent, err := io.ReadAll(opened)
	if err != nil {
		t.Fatalf("read from opened handle failed: %v", err)
	}
	if string(oldContent) != initial {
		t.Fatalf("old handle content = %q, want %q", string(oldContent), initial)
	}
	if err := opened.Close(); err != nil {
		t.Fatalf("opened.Close() error = %v", err)
	}

	// Re-opening sees the atomically replaced file and distinct identity.
	reopened, err := openConversationSource(target)
	if err != nil {
		t.Fatalf("reopen target error = %v", err)
	}
	defer reopened.Close()
	afterInfo, err := reopened.Stat()
	if err != nil {
		t.Fatalf("reopened.Stat() error = %v", err)
	}
	if os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("expected replaced file to have a new Windows file identity")
	}
	newContent, err := io.ReadAll(reopened)
	if err != nil {
		t.Fatalf("read reopened content error = %v", err)
	}
	if string(newContent) != updated {
		t.Fatalf("reopened content = %q, want %q", string(newContent), updated)
	}
}

func TestOpenConversationSourceSupportsDirectoryAndNotExist(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := openConversationSource(filepath.Join(dir, "missing.jsonl")); !os.IsNotExist(err) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected not-exist error, got %v", err)
	}

	df, err := openConversationSource(dir)
	if err != nil {
		t.Fatalf("openConversationSource(dir) error = %v", err)
	}
	defer df.Close()
	opened, err := df.Stat()
	if err != nil || !opened.IsDir() {
		t.Fatalf("directory stat failed: info=%v err=%v", opened, err)
	}
	current, err := os.Stat(dir)
	if err != nil || !os.SameFile(opened, current) {
		t.Fatalf("os.SameFile(opened, current) = false (err=%v)", err)
	}
	entries, err := df.ReadDir(10)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sub" {
		t.Fatalf("ReadDir() = %v, err=%v", entries, err)
	}
}
