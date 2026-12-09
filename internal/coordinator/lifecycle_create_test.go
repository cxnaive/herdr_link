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
	"github.com/0cv/herdr-mobile-relay/internal/profiles"
)

func TestLifecycleStartsAgentInNestedWorkspaceCreateRootPane(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "codex", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := filepath.Join(dir, "home")
	cwd := filepath.Join(home, "project")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatalf("create project directory: %v", err)
	}
	record := filepath.Join(dir, "invocations.log")
	bin := writeScript(t, dir, "herdr", "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> \""+record+"\"\n"+
		"case \"$1 $2\" in\n"+
		"  'pane list') printf '%s\\n' '{\"result\":{\"panes\":[]}}' ;;\n"+
		"  'workspace list') printf '%s\\n' '{\"result\":{\"workspaces\":[]}}' ;;\n"+
		"  'workspace create') printf '%s\\n' '{\"result\":{\"type\":\"workspace_created\",\"workspace\":{\"workspace_id\":\"workspace-new\",\"label\":\"project\"},\"tab\":{\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-new\",\"label\":\"project\"},\"root_pane\":{\"pane_id\":\"pane-new\",\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-new\"}}}' ;;\n"+
		"  'tab rename') printf '%s\\n' '{\"result\":{\"tab_id\":\"tab-new\"}}' ;;\n"+
		"  'agent start') printf '%s\\n' '{\"result\":{\"type\":\"agent_started\",\"agent\":{\"pane_id\":\"pane-new\",\"agent\":\"codex\",\"name\":\"project-codex\"}}}' ;;\n"+
		"  *) exit 2 ;;\n"+
		"esac\n")

	resolver := profiles.NewResolver(filepath.Join(dir, "config"), nil)
	socketPath := filepath.Join(testSocketDir(t), "herdr.sock")
	startInventorySocket(t, socketPath, nil, herdr.Pane{ID: "pane-new", TerminalID: "terminal-new", TabID: "tab-new", WorkspaceID: "workspace-new"})
	lifecycle := &Lifecycle{
		herdr:    herdr.NewClient(bin, socketPath),
		profiles: resolver,
		home:     home,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	result, err := lifecycle.Start(ctx, profiles.Profile{ID: "codex", Kind: "codex"}, StartRequest{
		ProfileID: "codex",
		Name:      "project-codex",
		Cwd:       cwd,
	})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if result.PaneID != "pane-new" {
		t.Fatalf("Start() pane_id = %q, want pane-new", result.PaneID)
	}

	invocations, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read invocations: %v", err)
	}
	if !strings.Contains(string(invocations), "agent start project-codex --kind codex --pane pane-new") {
		t.Fatalf("agent was not started in created root pane:\n%s", invocations)
	}
}

func TestValidateStartAndDeriveHerdrAgentHandleAcceptNaturalNames(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(dir, "codex.cmd"), []byte("@echo off\r\nexit /b 0\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		writeScript(t, dir, "codex", "#!/bin/sh\nexit 0\n")
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cwd := filepath.Join(dir, "project")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	resolver := profiles.NewResolver(filepath.Join(dir, "config"), nil)
	lifecycle := &Lifecycle{profiles: resolver, home: dir}

	for _, name := range []string{"project-codex", "EMHI_data", "论文调研", " 2026 数据整理 ", "My Agent (v2)"} {
		_, validated, err := lifecycle.ValidateStart(StartRequest{
			ProfileID: "codex",
			Name:      name,
			Cwd:       cwd,
		})
		if err != nil {
			t.Fatalf("ValidateStart(%q) error = %v", name, err)
		}
		if validated.Name != strings.TrimSpace(name) {
			t.Fatalf("ValidateStart(%q).Name = %q, want trimmed", name, validated.Name)
		}
	}
	for _, bad := range []string{"", "   ", "bad\nname", "bad\x1bname", strings.Repeat("名", 129)} {
		if _, _, err := lifecycle.ValidateStart(StartRequest{
			ProfileID: "codex",
			Name:      bad,
			Cwd:       cwd,
		}); err == nil {
			t.Fatalf("ValidateStart(%q) unexpectedly succeeded", bad)
		}
	}

	// Valid unused ASCII handle is preserved verbatim.
	if got := deriveHerdrAgentHandle("project-codex", "codex", nil); got != "project-codex" {
		t.Fatalf("deriveHerdrAgentHandle(project-codex) = %q", got)
	}
	// Uppercase, spaces, leading digits, Chinese, and collisions all map to unique valid handles.
	panes := []herdr.Pane{{Name: "emhi_data"}, {Name: "emhi_data-2"}}
	for _, tc := range []struct {
		name string
		want string
	}{
		{"EMHI_data", "emhi_data-3"},
		{"2026 数据整理", "codex-2026"},
	} {
		got := deriveHerdrAgentHandle(tc.name, "codex", panes)
		if got != tc.want || !agentNamePattern.MatchString(got) {
			t.Fatalf("deriveHerdrAgentHandle(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, name := range []string{"论文调研", strings.Repeat("A", 60), "!!!"} {
		got := deriveHerdrAgentHandle(name, "codex", panes)
		if !agentNamePattern.MatchString(got) {
			t.Fatalf("deriveHerdrAgentHandle(%q) = %q did not match Herdr handle pattern", name, got)
		}
		panes = append(panes, herdr.Pane{Name: got})
		next := deriveHerdrAgentHandle(name, "codex", panes)
		if next == got || !agentNamePattern.MatchString(next) {
			t.Fatalf("collision retry for %q produced invalid/duplicate handle %q", name, next)
		}
	}
}

func TestLifecycleStartsAgentInExplicitWorkspace(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "codex", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	home := filepath.Join(dir, "home")
	cwd := filepath.Join(dir, "mounted-project")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "invocations.log")
	bin := writeScript(t, dir, "herdr", "#!/bin/sh\n"+
		"printf '%s\\n' \"$*\" >> \""+record+"\"\n"+
		"case \"$1 $2\" in\n"+
		"  'pane list') printf '%s\\n' '{\"result\":{\"panes\":[]}}' ;;\n"+
		"  'workspace list') printf '%s\\n' '{\"result\":{\"workspaces\":[{\"workspace_id\":\"workspace-existing\",\"label\":\"Project\"}]}}' ;;\n"+
		"  'tab create') printf '%s\\n' '{\"result\":{\"type\":\"tab_created\",\"tab\":{\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-existing\"},\"root_pane\":{\"pane_id\":\"pane-new\",\"tab_id\":\"tab-new\",\"workspace_id\":\"workspace-existing\"}}}' ;;\n"+
		"  'agent start') printf '%s\\n' '{\"result\":{\"type\":\"agent_started\",\"agent\":{\"pane_id\":\"pane-new\",\"agent\":\"codex\",\"name\":\"project-codex\"}}}' ;;\n"+
		"  *) exit 2 ;;\n"+
		"esac\n")
	socketPath := filepath.Join(testSocketDir(t), "herdr.sock")
	startInventorySocket(t, socketPath, []any{
		map[string]any{"workspace_id": "workspace-existing", "label": "Project"},
	}, herdr.Pane{ID: "pane-new", TerminalID: "terminal-new", TabID: "tab-new", WorkspaceID: "workspace-existing", Cwd: cwd})
	lifecycle := &Lifecycle{
		herdr:    herdr.NewClient(bin, socketPath),
		profiles: profiles.NewResolver(filepath.Join(dir, "config"), nil),
		home:     home,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A valid but different project must fail before any tab is created.
	other := t.TempDir()
	if _, err := lifecycle.Start(ctx, profiles.Profile{ID: "codex", Kind: "codex"}, StartRequest{ProfileID: "codex", WorkspaceID: "workspace-existing", Name: "wrong-project", Cwd: other}); err == nil {
		t.Fatal("accepted a stale workspace/cwd pair")
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("unexpected Herdr invocation before workspace validation: %v", err)
	}
	result, err := lifecycle.Start(ctx, profiles.Profile{ID: "codex", Kind: "codex"}, StartRequest{
		ProfileID:   "codex",
		WorkspaceID: "workspace-existing",
		Name:        "project-codex",
		Cwd:         cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.WorkspaceID != "workspace-existing" || result.PaneID != "pane-new" {
		t.Fatalf("result = %+v", result)
	}
	invocations, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(invocations), "tab create --workspace workspace-existing --cwd "+cwd) {
		t.Fatalf("explicit workspace was not used:\n%s", invocations)
	}
	if strings.Contains(string(invocations), "workspace create") {
		t.Fatalf("unexpected workspace create:\n%s", invocations)
	}
}
