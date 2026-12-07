package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/cxnaive/herdr-desktop/internal/relay"
	"github.com/egoist/mygo/ui"
)

func TestFileReferenceUsesGrantedRootAndDocumentBase(t *testing.T) {
	for _, row := range []struct {
		base, raw, want string
		granted         bool
	}{
		{"", "/var/reports/a.md", "var/reports/a.md", true},
		{"", "notes.md", "home/user/project/notes.md", true},
		{"var/reports/a.md", "../images/chart.png", "var/images/chart.png", true},
		{"", "file:///etc/config.json", "etc/config.json", true},
		{"", "/", "", true},
		{"reports/a.md", "../notes.md", "notes.md", false},
	} {
		got, _, err := fileReference("/home/user/project", row.base, row.raw, row.granted)
		if err != nil || got != row.want {
			t.Fatal(row, got, err)
		}
	}
	for _, raw := range []string{"/etc/config.json", "../private", "%2e%2e/private", "file:///etc/config"} {
		if _, _, err := fileReference("/home/user/project", "", raw, false); err == nil {
			t.Fatal("workspace escaped", raw)
		}
	}
	for _, raw := range []string{"file://host/etc/config", "//host/share", "bad%5cpath", "/etc/%00secret", "https://example.com/a"} {
		if _, _, err := fileReference("/home/user/project", "", raw, true); err == nil {
			t.Fatal("unsafe remote path accepted", raw)
		}
	}
}

func TestWindowsRemoteFileReferencesAndHomeDirectory(t *testing.T) {
	cwd := `D:\platform\`
	for _, row := range []struct {
		base, raw, want string
		granted         bool
	}{
		{"", "README.md", "README.md", false},
		{"", "file:///D:/platform/src/main.go", "src/main.go", false},
		{"", "file:///d:/platform/src/main.go", "src/main.go", false},
		{"", `D:\platform\src\main.go`, "src/main.go", false},
		{"docs/readme.md", "../README.md", "README.md", false},
		{"", "file:///C:/Users/PC-Process/.gemini/antigravity-cli/brain/id/cloud-provenance-schema-v1.md", "C:/Users/PC-Process/.gemini/antigravity-cli/brain/id/cloud-provenance-schema-v1.md", true},
		{"", `c:\Users\PC-Process\notes.md`, "C:/Users/PC-Process/notes.md", true},
		{"", "README.md", "D:/platform/README.md", true},
		{"C:/Users/PC-Process/docs/a.md", "../images/plot.png", "C:/Users/PC-Process/images/plot.png", true},
		{"", `C:\`, "C:", true},
		{"", "/", "", true},
	} {
		got, _, err := fileReference(cwd, row.base, row.raw, row.granted)
		if err != nil || got != row.want {
			t.Fatalf("fileReference(%q, %q, %q, %v) = %q, %v; want %q", cwd, row.base, row.raw, row.granted, got, err, row.want)
		}
	}
	for _, raw := range []string{"file:///C:/Users/secret.md", `C:\Users\secret.md`, `D:\other\secret.md`, "../secret.md", `\\host\share\a.md`, `\\?\C:\a.md`, "D:relative.md", "bad%5cpath"} {
		if _, _, err := fileReference(cwd, "", raw, false); err == nil {
			t.Fatalf("windows workspace escaped: %q", raw)
		}
	}
	for _, raw := range []string{`\\host\share\a.md`, `\\?\C:\a.md`, "file:///C:/Users/a.md:stream", "C:/Users/a.md:stream", "bad%5cpath", "D:relative.md"} {
		if _, _, err := fileReference(cwd, "", raw, true); err == nil {
			t.Fatalf("unsafe windows path accepted: %q", raw)
		}
	}
	m := &machine{filesystemRead: true}
	if got := fileHome(m, relay.Agent{Cwd: cwd}); got != "D:/platform" {
		t.Fatalf("fileHome = %q, want D:/platform", got)
	}
	if got := displayRemotePath(cwd, "C:/Users/PC-Process/a.md", true); got != "C:/Users/PC-Process/a.md" {
		t.Fatalf("displayRemotePath(fs) = %q", got)
	}
	if got := displayRemotePath(cwd, "src", false); got != "D:/platform/src" {
		t.Fatalf("displayRemotePath(ws) = %q", got)
	}
	converted := citationMarkdown(`结果 :codex-file-citation{path="D:\\platform\\src\\main.go" purpose="source"}`)
	if !bytes.Contains([]byte(converted), []byte("[main.go](herdr-file://open?path=")) {
		t.Fatalf("windows citation label = %q", converted)
	}
}
func TestPermissionChangeClearsAllPreviewsAndCancelsTransfers(t *testing.T) {
	a, m, chat := managementFixture(t)
	m.capabilities = map[string]bool{"filesystem_read_opt_in_v1": true}
	a.applyFileAccess(m, true, false)
	reader := a.fileReader(m)
	readCtx, readCancel := context.WithCancel(reader.Context)
	downloadCtx, downloadCancel := context.WithCancel(reader.Context)
	f := filesFor(chat)
	f.fileEpoch = m.fileEpoch
	f.filesystem = true
	f.cancel = readCancel
	f.cancelDownload = downloadCancel
	f.previewPath = "etc/private.md"
	f.document = &relay.Document{Data: []byte("private")}
	chat.images = map[string]*conversationImage{"x": {data: []byte("private")}}
	a.imagePreview = chat.images["x"]
	a.applyFileAccess(m, false, false)
	if readCtx.Err() == nil || downloadCtx.Err() == nil || reader.Context.Err() == nil || chat.files != nil || chat.images != nil || chat.md != nil || a.imagePreview != nil {
		t.Fatal("revoked readers or preview survived")
	}
	if a.fileRequestCurrent(m, chat, f, m.epoch, f.operation) {
		t.Fatal("late result still current")
	}
	if a.fileReader(m).Filesystem {
		t.Fatal("new reads retained full scope")
	}
	m.config.Auth.Role = "reader"
	a.applyFileAccess(m, true, false)
	if m.filesystemRead {
		t.Fatal("reader granted full access")
	}
	m.config.Auth.Role = "controller"
	m.capabilities = nil
	a.applyFileAccess(m, true, false)
	if m.filesystemRead {
		t.Fatal("unsupported grant accepted")
	}
}

type scopedImageRequester func(context.Context, relay.Message) (relay.Message, error)

func (f scopedImageRequester) Request(c context.Context, m relay.Message) (relay.Message, error) {
	return f(c, m)
}
func TestOutsideWorkspaceMarkdownImagesUseSameReadScope(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	called := false
	r := relay.FileReader{Context: t.Context(), Filesystem: true, Requester: scopedImageRequester(func(_ context.Context, m relay.Message) (relay.Message, error) {
		called = true
		if m["file_scope"] != "filesystem" || m["path"] != "var/images/plot.png" {
			t.Fatal(m)
		}
		return relay.Message{"path": "var/images/plot.png", "kind": "image", "media_type": "image/png", "size": len(data), "offset": 0, "read_only": true, "sha256": fmt.Sprintf("%x", sha256.Sum256(data)), "data": base64.StdEncoding.EncodeToString(data)}, nil
	})}
	_, bitmap, err := readImage(t.Context(), r, relay.Agent{Cwd: "/work"}, "var/reports/report.md", "../images/plot.png", true)
	if err != nil || bitmap == nil || !called {
		t.Fatal(err)
	}
}
func TestPermissionDialogDoesNotGrantOnOpenOrDismiss(t *testing.T) {
	a, m, _ := managementFixture(t)
	m.capabilities = map[string]bool{"filesystem_read_opt_in_v1": true}
	a.fileAccessDialog = &fileAccessDialog{machine: m, epoch: m.epoch, known: true}
	tt := ui.NewTester(a.view, 1280, 840)
	if output := os.Getenv("HERDR_ACCESS_SCREENSHOT"); output != "" {
		f, err := os.Create(output)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	if !tt.HasText("允许只读访问") || m.filesystemRead {
		t.Fatal("grant was implicit")
	}
	if err := tt.Click("关闭权限窗口"); err != nil {
		t.Fatal(err)
	}
	if m.filesystemRead || a.fileAccessDialog != nil {
		t.Fatal("dismissal changed permission")
	}
	m.config.Auth.Role = "reader"
	d := &fileAccessDialog{machine: m, epoch: m.epoch, known: true}
	a.setFileAccess(d)
	if d.busy || m.filesystemRead {
		t.Fatal("reader dispatched permission mutation")
	}
}
