package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDroppedVideoAndUnknownFilesKeepOriginalBytes(t *testing.T) {
	data := bytes.Repeat([]byte{0, 0xff, 42, 1}, 3*1024*1024/4)
	for _, name := range []string{"训练录像.mp4", "weights.safetensors", "no-extension"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		files, err := readUploadFiles([]string{path})
		if err != nil || len(files) != 1 || files[0].Name != name || !bytes.Equal(files[0].Data, data) || files[0].MediaType == "" {
			t.Fatal("opaque file was rejected or altered", name, err)
		}
	}
}

func TestSanitizeUploadNamePreservesExtensionWithin128Bytes(t *testing.T) {
	longChinese := strings.Repeat("截图测试名称", 15) + ".png" // 274 UTF-8 bytes
	got := sanitizeUploadName(longChinese, "image/png")
	if len(got) > 128 || !utf8.ValidString(got) || !strings.HasSuffix(got, ".png") {
		t.Fatalf("bad sanitized name: len=%d valid=%v name=%q", len(got), utf8.ValidString(got), got)
	}
	if extAdded := sanitizeUploadName("1000012345", "image/jpeg"); extAdded != "1000012345.jpg" {
		t.Fatalf("missing extension not added: %q", extAdded)
	}
	if safe := sanitizeUploadName("  ../bad/name\n.jpg  ", "image/jpeg"); strings.ContainsAny(safe, "/\\\n") || safe == "" {
		t.Fatalf("unsafe characters remained: %q", safe)
	}
}
