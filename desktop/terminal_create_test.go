package main

import (
	"testing"

	"github.com/cxnaive/herdr-desktop/internal/relay"
	"github.com/egoist/mygo/herdr-terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalCreatePayloadAndDialogUI(t *testing.T) {
	ws := relay.Workspace{ID: "robotics", ServerSessionID: "primary", Cwd: "/work/robotics", Label: "机器人研究"}
	msg, err := relay.TerminalCreatePayload(ws, "  构建终端  ")
	if err != nil {
		t.Fatalf("TerminalCreatePayload() error = %v", err)
	}
	if relay.Text(msg, "type") != "terminal_create" || relay.Text(msg, "workspace_id") != "robotics" || relay.Text(msg, "label") != "构建终端" {
		t.Fatalf("payload = %#v", msg)
	}
	if _, err := relay.TerminalCreatePayload(ws, "bad\nname"); err == nil {
		t.Fatal("control char label accepted")
	}
	badWS := ws
	badWS.ServerSessionID = "other"
	if _, err := relay.TerminalCreatePayload(badWS, ""); err == nil {
		t.Fatal("non-primary workspace accepted")
	}

	a, m, _ := managementFixture(t)
	m.capabilities = map[string]bool{"terminal_create_v1": true}
	tt := ui.NewTester(a.view, 1380, 900)
	if err := tt.Click("在 机器人研究 新建终端"); err != nil {
		t.Fatal(err)
	}
	if a.projectDialog == nil || a.projectDialog.kind != "terminal_create" || a.projectDialog.workspace.ID != "robotics" {
		t.Fatalf("projectDialog = %+v", a.projectDialog)
	}
	if !tt.HasText("新建终端") || !tt.HasText("终端名称（可选）") {
		t.Fatalf("terminal_create dialog missing expected text: %v", tt.Texts())
	}
}

func TestTerminalIdentitySurvivesAgentTransitionInAgentsEvent(t *testing.T) {
	a, m, _ := managementFixture(t)
	a.demo = false
	m.capabilities = map[string]bool{"desktop_terminal_v1": true}

	// Dummy non-nil *terminal.Terminal pointer won't be called unless closed; use nil-safe check via real state transition.
	// Use a fake TerminalConn without a live session so UpdateAgent is verified without needing ghostty-vt.dll.
	initial := m.agents[0]
	remote := relay.NewTerminalConn(&relay.Session{}, initial)
	m.remote = remote
	m.termIdentity = initial.TerminalIdentity()
	m.termState = "终端已连接"

	// Confirm TerminalIdentity stays equal across Agent/TerminalOnly/Generation/Session/BindingEpoch/Cwd changes.
	mutated := initial
	mutated.TerminalOnly = true
	mutated.Agent = ""
	mutated.Generation += 3
	mutated.AgentSessionID = ""
	mutated.BindingEpoch += 5
	mutated.Cwd = "/work/robotics/sub"
	if mutated.TerminalIdentity() != initial.TerminalIdentity() {
		t.Fatalf("TerminalIdentity changed on same PTY: %q vs %q", mutated.TerminalIdentity(), initial.TerminalIdentity())
	}
	if mutated.Identity() == initial.Identity() {
		t.Fatal("Identity should still differentiate agent/generation transitions")
	}

	// Replacing TerminalID changes TerminalIdentity.
	replaced := initial
	replaced.TerminalID = "term-replaced"
	if replaced.TerminalIdentity() == initial.TerminalIdentity() {
		t.Fatal("TerminalIdentity did not change when TerminalID changed")
	}

	// When agents event arrives with mutated metadata on the SAME PTY, m.remote stays attached.
	a.event(m, relay.Message{
		"type":   "agents",
		"agents": []relay.Agent{mutated},
	})
	if m.remote != remote || m.termState != "终端已连接" {
		t.Fatalf("terminal dropped on same PTY metadata update: remote=%v state=%q", m.remote, m.termState)
	}

	// When TerminalID genuinely changes, m.remote MUST be closed and detached.
	a.event(m, relay.Message{
		"type":   "agents",
		"agents": []relay.Agent{replaced},
	})
	if m.remote != nil || m.termState != "终端身份已变化，请重新连接" {
		t.Fatalf("terminal was not detached on TerminalID replacement: remote=%v state=%q", m.remote, m.termState)
	}

	// Ensure *terminal.Terminal reference stays imported/usable cleanly.
	var _ *terminal.Terminal
}

func TestDesktopReleasesTerminalOnConversationSwitchAndAgentChange(t *testing.T) {
	a, m, _ := managementFixture(t)
	a.demo = false
	m.session = nil
	second := m.agents[0]
	second.PaneID = "pane-2"
	second.TerminalID = "term-2"
	second.Name = "第二个 Agent"
	m.agents = append(m.agents, second)

	otherMachine := &machine{
		config: relay.Computer{ID: "m2", Name: "另一台电脑"},
		agents: []relay.Agent{{
			Target: relay.Target{ServerSessionID: "primary", PaneID: "pane-remote", TerminalID: "term-remote"},
			Name:   "远端 Agent",
			Agent:  "omp",
		}},
	}
	a.machines = append(a.machines, otherMachine)

	// 1. Leaving terminal mode for conversation mode releases the active terminal and resets auto-connect.
	a.mode = 1
	remote1 := relay.NewTerminalConn(&relay.Session{}, m.agents[0])
	m.remote = remote1
	m.termIdentity = m.agents[0].TerminalIdentity()
	m.termAutoAttempted = m.termIdentity
	m.termState = "终端已连接"

	a.setMode(0)
	if m.remote != nil || m.termIdentity != "" || m.termAutoAttempted != "" || m.termState != "" {
		t.Fatalf("setMode(0) did not release terminal: remote=%v id=%q auto=%q state=%q", m.remote, m.termIdentity, m.termAutoAttempted, m.termState)
	}

	// 2. Re-selecting the SAME agent keeps the active terminal attached.
	a.mode = 1
	remote2 := relay.NewTerminalConn(&relay.Session{}, m.agents[0])
	m.remote = remote2
	m.termIdentity = m.agents[0].TerminalIdentity()
	m.termAutoAttempted = m.termIdentity
	m.termState = "终端已连接"

	a.selectAgent(m, m.agents[0])
	if m.remote != remote2 || m.termIdentity != m.agents[0].TerminalIdentity() {
		t.Fatalf("selectAgent on same agent unexpectedly released terminal: remote=%v id=%q", m.remote, m.termIdentity)
	}

	// 3. Switching to a DIFFERENT agent on the same machine releases the previous terminal.
	a.selectAgent(m, second)
	if m.remote != nil || m.termIdentity != "" || m.termAutoAttempted != "" {
		t.Fatalf("selectAgent on different agent did not release terminal: remote=%v id=%q auto=%q", m.remote, m.termIdentity, m.termAutoAttempted)
	}

	// 4. Switching to an agent on ANOTHER machine releases the previous machine's terminal.
	remote3 := relay.NewTerminalConn(&relay.Session{}, second)
	m.remote = remote3
	m.termIdentity = second.TerminalIdentity()
	m.termAutoAttempted = m.termIdentity
	m.termState = "终端已连接"

	a.selectAgent(otherMachine, otherMachine.agents[0])
	if m.remote != nil || m.termIdentity != "" || m.termAutoAttempted != "" {
		t.Fatalf("selectAgent across machines did not release previous machine terminal: remote=%v id=%q auto=%q", m.remote, m.termIdentity, m.termAutoAttempted)
	}
}
