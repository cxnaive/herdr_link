package coordinator

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/herdr"
)

func writeCrossPlatformHerdrStub(t *testing.T, dir, argsLog, jsonLine string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, "herdr.cmd")
		body := "@echo off\r\n" +
			"echo %*>>\"" + argsLog + "\"\r\n" +
			"echo " + jsonLine + "\r\n"
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatalf("write windows stub: %v", err)
		}
		return p
	}
	p := filepath.Join(dir, "herdr")
	body := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"" + argsLog + "\"\n" +
		"printf '%s\\n' '" + jsonLine + "'\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write unix stub: %v", err)
	}
	return p
}

func TestHandleTerminalCreateCreatesPlainTabAndValidatesInputs(t *testing.T) {
	dir := t.TempDir()
	workDir := filepath.Join(dir, "project")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(dir, "args.log")
	jsonResp := `{"result":{"type":"tab_created","workspace":{"workspace_id":"ws-1"},"tab":{"tab_id":"ws-1:t9","workspace_id":"ws-1","label":"终端"},"root_pane":{"pane_id":"ws-1:p9","tab_id":"ws-1:t9","workspace_id":"ws-1"}}}`
	bin := writeCrossPlatformHerdrStub(t, dir, argsLog, jsonResp)

	state := NewState(testLogger())
	state.CommitWorkspaces([]herdr.Workspace{{ID: "ws-1", Label: "Project", Cwd: workDir}})
	woken := 0
	dispatcher := NewDispatcher(herdr.NewClient(bin, filepath.Join(dir, "missing.sock")), state, nil, testLogger())
	dispatcher.SetWakePoll(func() { woken++ })
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = dispatcher.Close(ctx)
	})

	// Reject unknown workspace and control characters before invoking herdr.
	if res := dispatcher.HandleTerminalCreate(context.Background(), "req-bad-ws", "ws-missing", workDir, ""); res.OK {
		t.Fatalf("missing workspace succeeded: %+v", res)
	}
	if res := dispatcher.HandleTerminalCreate(context.Background(), "req-bad-label", "ws-1", workDir, "bad\nlabel"); res.OK {
		t.Fatalf("control char label succeeded: %+v", res)
	}
	if _, err := os.Stat(argsLog); err == nil {
		t.Fatal("invalid terminal_create invoked herdr")
	}

	// Empty label falls back to "终端", empty cwd falls back to workspace.Cwd.
	res := dispatcher.HandleTerminalCreate(context.Background(), "req-ok-1", "ws-1", "", "")
	if !res.OK || res.PaneID != "ws-1:p9" || res.Action != "terminal_create" {
		t.Fatalf("HandleTerminalCreate() = %+v", res)
	}
	data, ok := res.Data.(map[string]any)
	if !ok || data["pane_id"] != "ws-1:p9" || data["tab_id"] != "ws-1:t9" || data["workspace_id"] != "ws-1" || data["label"] != "终端" {
		t.Fatalf("result data = %#v", res.Data)
	}
	if woken == 0 {
		t.Fatal("poller was not woken after terminal_create")
	}

	// Custom label is forwarded verbatim.
	res2 := dispatcher.HandleTerminalCreate(context.Background(), "req-ok-2", "ws-1", workDir, "build-shell")
	if !res2.OK || res2.PaneID != "ws-1:p9" {
		t.Fatalf("HandleTerminalCreate(custom) = %+v", res2)
	}
	logged, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "tab create") || !strings.Contains(string(logged), "build-shell") {
		t.Fatalf("logged herdr args = %q", string(logged))
	}
}
