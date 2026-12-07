package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cxnaive/herdr-desktop/internal/relay"
	"github.com/cxnaive/herdr-desktop/internal/vault"
)

func TestConversationBlockCacheReusesAndInvalidatesOnMutations(t *testing.T) {
	chat := &conversation{
		entries: []entry{
			{ID: "u1", Role: "user", Text: "检查构建状态"},
			{ID: "t1", Role: "assistant", Tools: []map[string]any{
				{"id": "call-1", "name": "exec_command", "input": `{"cmd":"go test ./..."}`, "output": "ok\n"},
			}},
			{ID: "a1", Role: "assistant", Text: "全部通过，附图 ![chart](plot.png)"},
		},
	}

	first := chat.cachedBlocks()
	gen1 := chat.blocksGen
	if len(first) != 3 || len(first[2].messageImages) != 1 || first[2].messageImages[0].source != "plot.png" {
		t.Fatalf("unexpected initial blocks: %+v", first)
	}

	// Repeated frames without entry mutations must hit the cache with zero rebuild.
	second := chat.cachedBlocks()
	if chat.blocksGen != gen1 || len(second) != len(first) || &second[0] != &first[0] {
		t.Fatalf("expected cached blocks reuse: gen %d -> %d", gen1, chat.blocksGen)
	}

	// Search and toolValue caches populate and reuse across frames.
	matched1 := chat.filteredBlocks(second, "go test")
	if len(matched1) != 1 || matched1[0].key != "tools:t1:tool:call-1" {
		t.Fatalf("unexpected search result: %+v", matched1)
	}
	matched2 := chat.filteredBlocks(second, "go test")
	if &matched2[0] != &matched1[0] {
		t.Fatal("expected filtered search cache reuse")
	}

	// In-place text mutation (e.g., streaming update) must invalidate the cache.
	chat.entries[2].Text += "\n新增说明"
	third := chat.cachedBlocks()
	if chat.blocksGen == gen1 || !strings.Contains(third[2].message.Text, "新增说明") {
		t.Fatalf("in-place text mutation did not invalidate block cache: gen=%d", chat.blocksGen)
	}
	if chat.searchCacheBlocks != nil {
		t.Fatal("search cache was not cleared on block rebuild")
	}

	// Replacing tools slice must also invalidate the cache.
	gen2 := chat.blocksGen
	chat.entries[1].Tools = []map[string]any{
		{"id": "call-2", "name": "read_file", "input": `{"path":"a.md"}`, "output": "done"},
	}
	fourth := chat.cachedBlocks()
	if chat.blocksGen == gen2 || fourth[1].key != "tools:t1:tool:call-2" {
		t.Fatalf("tool slice mutation did not invalidate block cache: gen=%d key=%q", chat.blocksGen, fourth[1].key)
	}
}

func TestFileBrowserPreviewTextCachesUntilDocumentChanges(t *testing.T) {
	doc1 := &relay.Document{Path: "docs/report.md", Kind: "text", Data: []byte(`查看 :codex-file-citation{path="/work/a.md" purpose="output"}`)}
	f := &fileBrowser{document: doc1}

	md1 := f.previewText(true)
	if !strings.Contains(md1, "[a.md](herdr-file://open?path=") {
		t.Fatalf("expected citation conversion, got %q", md1)
	}
	if md2 := f.previewText(true); md2 != md1 {
		t.Fatalf("cached markdown mismatch: %q vs %q", md2, md1)
	}

	doc2 := &relay.Document{Path: "docs/other.txt", Kind: "text", Data: []byte("plain text")}
	f.document = doc2
	if got := f.previewText(false); got != "plain text" {
		t.Fatalf("document replacement did not refresh preview cache: %q", got)
	}
}

func TestSaveHistoryBinarySearchKeepsMaximalOneMiBSuffix(t *testing.T) {
	v, err := vault.Open(filepath.Join(t.TempDir(), "state.enc"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &storage{vault: v}
	payload := strings.Repeat("x", 40*1024)
	entries := make([]entry, 60)
	for i := range entries {
		entries[i] = entry{ID: fmt.Sprintf("e-%03d", i), Role: "assistant", Text: payload}
	}
	if err := s.saveHistory("m:a", entries, "rev-1"); err != nil {
		t.Fatal(err)
	}
	saved := s.cachedHistory("m:a")
	if len(saved.Entries) == 0 || len(saved.Entries) >= len(entries) {
		t.Fatalf("expected trimmed suffix under 1 MiB, got %d of %d", len(saved.Entries), len(entries))
	}
	if saved.Bookmark.Anchor != "e-000" {
		t.Fatalf("anchor = %q, want earliest entry e-000", saved.Bookmark.Anchor)
	}
	b, _ := json.Marshal(saved.Entries)
	if len(b) > 1024*1024 {
		t.Fatalf("saved history exceeded 1 MiB: %d bytes", len(b))
	}
	// Adding back the immediately preceding entry must exceed 1 MiB (maximal suffix invariant).
	prevIdx := len(entries) - len(saved.Entries) - 1
	withPrev, _ := json.Marshal(entries[prevIdx:])
	if len(withPrev) <= 1024*1024 {
		t.Fatalf("trimmed too aggressively: including entry %d still fits (%d bytes)", prevIdx, len(withPrev))
	}
}
