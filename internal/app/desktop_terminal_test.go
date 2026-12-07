package app

import (
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
)

func TestTerminalCreateCapabilityAndProtocolAction(t *testing.T) {
	action, ok := protocol.ClassifyAction("terminal_create")
	if !ok {
		t.Fatal("terminal_create missing from action catalog")
	}
	if action.Class != protocol.ActionMutating || !action.Coordinated || !action.Audited || !action.RequiresProtocol {
		t.Fatalf("unexpected terminal_create metadata: %+v", action)
	}
	if !slices.Contains(protocol.Capabilities, "terminal_create_v1") {
		t.Fatal("terminal_create_v1 missing from protocol.Capabilities")
	}
}

func TestActiveDesktopTerminalBindingSurvivesAgentAndSessionTransitions(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	state := coordinator.NewState(logger)
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-1",
		ServerSessionID: "primary",
		TerminalOnly:    true,
		Cwd:             "/work/a",
		Status:          "idle",
	}}, state.RevisionCounter())

	initial, _ := state.Agent("w1:p1")
	openTarget := protocol.TargetRef{
		ServerSessionID: "primary",
		PaneID:          initial.PaneID,
		TerminalID:      initial.TerminalID,
		Generation:      initial.Generation,
		AgentSessionID:  initial.SessionID,
		BindingEpoch:    initial.BindingEpoch,
	}

	// Opening with exact target succeeds.
	if err := validateExactPaneTarget(state, protocol.Inbound{
		Type:   "terminal_open",
		PaneID: "w1:p1",
		Target: &openTarget,
	}, true); err != nil {
		t.Fatalf("initial terminal_open target rejected: %v", err)
	}

	// Simulate starting an agent in the SAME PTY, changing cwd, session ID, and binding epoch.
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-1",
		ServerSessionID: "primary",
		TerminalOnly:    false,
		Agent:           "codex",
		SessionID:       "session-42",
		BindingEpoch:    99,
		Cwd:             "/work/b",
		Status:          "working",
	}}, state.RevisionCounter())

	// Strict terminal_open with the old target must still fail (cannot open on stale snapshot).
	if err := validateExactPaneTarget(state, protocol.Inbound{
		Type:   "terminal_open",
		PaneID: "w1:p1",
		Target: &openTarget,
	}, true); err == nil {
		t.Fatal("stale terminal_open target was accepted")
	}

	// Active stream operations (with stream_id) targeting the same live PTY must continue seamlessly.
	for _, op := range []string{"terminal_input", "terminal_resize", "terminal_scroll"} {
		in := protocol.Inbound{
			Type:     op,
			PaneID:   "w1:p1",
			StreamID: "stream-abc",
			Target:   &openTarget,
		}
		if !isActiveDesktopTerminalStreamOp(in) {
			t.Fatalf("%s with stream_id not classified as active stream op", op)
		}
		if err := validateTerminalStreamTarget(state, in, true); err != nil {
			t.Fatalf("%s on same live PTY rejected after agent transition: %v", op, err)
		}
	}

	// Without stream_id, terminal_input is NOT treated as an active stream op.
	if isActiveDesktopTerminalStreamOp(protocol.Inbound{Type: "terminal_input", PaneID: "w1:p1", Target: &openTarget}) {
		t.Fatal("terminal_input without stream_id classified as active stream op")
	}

	// If the pane is replaced with a DIFFERENT terminal_id, active stream ops must be rejected immediately.
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-2",
		ServerSessionID: "primary",
		TerminalOnly:    true,
		Cwd:             "/work/b",
		Status:          "idle",
	}}, state.RevisionCounter())
	if err := validateTerminalStreamTarget(state, protocol.Inbound{
		Type:     "terminal_input",
		PaneID:   "w1:p1",
		StreamID: "stream-abc",
		Target:   &openTarget,
	}, true); err == nil {
		t.Fatal("active stream op accepted after terminal_id replacement")
	}

	// If the pane disappears completely, active stream ops must be rejected.
	state.CommitInventory(nil, state.RevisionCounter())
	if err := validateTerminalStreamTarget(state, protocol.Inbound{
		Type:     "terminal_input",
		PaneID:   "w1:p1",
		StreamID: "stream-abc",
		Target:   &openTarget,
	}, true); err == nil {
		t.Fatal("active stream op accepted after pane removal")
	}
}
