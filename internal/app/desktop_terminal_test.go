package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/config"
	"github.com/0cv/herdr-mobile-relay/internal/coordinator"
	"github.com/0cv/herdr-mobile-relay/internal/directterminal"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
	"github.com/coder/websocket"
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

func TestAgentRenameUsesLiveTerminalTarget(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	state := coordinator.NewState(logger)
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-1",
		ServerSessionID: "primary",
		Agent:           "omp",
		SessionID:       "sess-1",
		BindingEpoch:    1,
		Cwd:             "/work/a",
		Status:          "working",
	}}, state.RevisionCounter())
	initial, _ := state.Agent("w1:p1")
	captured := protocol.TargetRef{
		ServerSessionID: "primary",
		PaneID:          initial.PaneID,
		TerminalID:      initial.TerminalID,
		Generation:      initial.Generation,
		AgentSessionID:  initial.SessionID,
		BindingEpoch:    initial.BindingEpoch,
	}

	// Simulate cwd, session, binding epoch, and generation updates on the same PTY.
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-1",
		ServerSessionID: "primary",
		Agent:           "omp",
		SessionID:       "sess-2",
		BindingEpoch:    5,
		Cwd:             "/work/b",
		Status:          "done",
	}}, state.RevisionCounter())

	renameIn := protocol.Inbound{Type: "agent_rename", PaneID: "w1:p1", Target: &captured}
	if !usesLiveTerminalTarget(renameIn) {
		t.Fatal("agent_rename should use live terminal target matching")
	}
	if err := validateTerminalStreamTarget(state, renameIn, true); err != nil {
		t.Fatalf("agent_rename rejected after session/epoch/cwd change on same PTY: %v", err)
	}

	// Replaced TerminalID must still be rejected.
	state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:p1",
		TerminalID:      "term-2",
		ServerSessionID: "primary",
		Agent:           "omp",
	}}, state.RevisionCounter())
	if err := validateTerminalStreamTarget(state, renameIn, true); err == nil {
		t.Fatal("agent_rename accepted after terminal replacement")
	}
}

type fakeDesktopStream struct {
	frames  chan directterminal.Frame
	readErr error
	closed  chan struct{}
	once    sync.Once
	onClose func()
}

func newFakeDesktopStream(initial *directterminal.Frame, readErr error, onClose func()) *fakeDesktopStream {
	s := &fakeDesktopStream{
		frames:  make(chan directterminal.Frame, 4),
		readErr: readErr,
		closed:  make(chan struct{}),
		onClose: onClose,
	}
	if initial != nil {
		s.frames <- *initial
	}
	return s
}

func (f *fakeDesktopStream) Read() (directterminal.Frame, error) {
	select {
	case frame := <-f.frames:
		return frame, nil
	case <-f.closed:
		if f.readErr != nil {
			return directterminal.Frame{}, f.readErr
		}
		return directterminal.Frame{}, io.EOF
	}
}

func (f *fakeDesktopStream) Input([]byte) error    { return nil }
func (f *fakeDesktopStream) Resize(int, int) error { return nil }
func (f *fakeDesktopStream) Scroll(int) error      { return nil }
func (f *fakeDesktopStream) Close() error {
	f.once.Do(func() {
		close(f.closed)
		if f.onClose != nil {
			f.onClose()
		}
	})
	return nil
}

func TestOpenDesktopTerminalStreamRetriesAfterEvictionAndPropagatesRejection(t *testing.T) {
	s := &Server{cfg: &config.Config{SocketPath: "/tmp/herdr.sock"}}
	var attempts atomic.Int32
	s.desktopTerminalDial = func(_ context.Context, _, terminal string, cols, rows int) (desktopTerminalStream, error) {
		n := attempts.Add(1)
		if n <= 2 {
			// Simulate Herdr briefly rejecting attach while processing previous socket EOF.
			st := newFakeDesktopStream(nil, directterminal.ErrRejected, nil)
			_ = st.Close()
			return st, nil
		}
		return newFakeDesktopStream(&directterminal.Frame{
			Data:     []byte("READY:" + terminal),
			Columns:  cols,
			Rows:     rows,
			Sequence: 1,
		}, nil, nil), nil
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Without retryOnBusy (occupied by external local Herdr TUI), fail immediately with ErrRejected.
	if _, _, err := s.openDesktopTerminalStream(ctx, "term-1", 100, 30, false); !errors.Is(err, directterminal.ErrRejected) {
		t.Fatalf("expected directterminal.ErrRejected, got %v", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("external rejection should not retry, attempts = %d", got)
	}

	// With retryOnBusy (after evicting another Relay client), retries until Herdr releases the slot.
	attempts.Store(0)
	stream, first, err := s.openDesktopTerminalStream(ctx, "term-1", 120, 40, true)
	if err != nil {
		t.Fatalf("expected retry takeover to succeed, got %v", err)
	}
	defer stream.Close()
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 dial attempts, got %d", attempts.Load())
	}
	if first == nil || string(first.Data) != "READY:term-1" || first.Columns != 120 || first.Rows != 40 {
		t.Fatalf("unexpected first frame: %+v", first)
	}
}

func TestDesktopTerminalTakeoverNotifiesPreviousClientAndPropagatesHerdrReason(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{
		cfg:              &config.Config{SocketPath: "/tmp/herdr.sock"},
		logger:           logger,
		state:            coordinator.NewState(logger),
		hub:              transport.NewHub(&config.Config{}, logger),
		desktopTerminals: make(map[string]*desktopTerminal),
	}
	s.state.CommitInventory([]*coordinator.AgentState{{
		PaneID:          "w1:pT",
		TerminalID:      "term-omp",
		ServerSessionID: "primary",
		Agent:           "omp",
		Cwd:             "/work/demo",
		Status:          "done",
	}}, s.state.RevisionCounter())
	agent, _ := s.state.Agent("w1:pT")
	target := protocol.TargetRef{
		ServerSessionID: "primary",
		PaneID:          agent.PaneID,
		TerminalID:      agent.TerminalID,
		Generation:      agent.Generation,
	}

	connected := make(chan *transport.ClientConn, 4)
	s.hub.SetOnConnect(func(c *transport.ClientConn) { connected <- c })
	httpServer := httptest.NewServer(http.HandlerFunc(s.hub.HandleWebSocket))
	defer httpServer.Close()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.hub.Shutdown(ctx)
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http")
	ws1, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws1.CloseNow()
	client1 := <-connected

	ws2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws2.CloseNow()
	client2 := <-connected

	readMsg := func(ws *websocket.Conn) map[string]any {
		t.Helper()
		_, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws.Read failed: %v", err)
		}
		var msg map[string]any
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("json.Unmarshal failed: %v", err)
		}
		return msg
	}

	// Attach client1 to w1:pT.
	stream1 := newFakeDesktopStream(nil, nil, nil)
	life1, stop1 := context.WithCancel(client1.Context())
	st1 := &desktopTerminal{id: "stream-1", target: target, stream: stream1, cancel: stop1}
	s.desktopTerminalMu.Lock()
	s.desktopTerminals[client1.ID()] = st1
	s.desktopTerminalMu.Unlock()
	go s.readDesktopTerminal(life1, client1, protocol.Inbound{PaneID: agent.PaneID, Target: &target}, st1, &directterminal.Frame{
		Data:     []byte("initial-screen"),
		Columns:  100,
		Rows:     30,
		Sequence: 1,
	})

	firstOut := readMsg(ws1)
	if firstOut["type"] != "terminal_output" || firstOut["stream_id"] != "stream-1" {
		t.Fatalf("unexpected first message for client1: %#v", firstOut)
	}
	decoded, err := base64.StdEncoding.DecodeString(firstOut["data"].(string))
	if err != nil || string(decoded) != "initial-screen" {
		t.Fatalf("decoded first frame = %q, err=%v", string(decoded), err)
	}

	// Client2 takes over the same terminal.
	s.desktopTerminalMu.Lock()
	evicted := s.evictConflictingDesktopTerminalsLocked(client2.ID(), target)
	s.desktopTerminalMu.Unlock()
	if !evicted {
		t.Fatal("expected client1 stream to be evicted on same-terminal takeover")
	}

	closed1 := readMsg(ws1)
	if closed1["type"] != "terminal_closed" || closed1["stream_id"] != "stream-1" || closed1["reason"] != "终端控制权已由其他设备接管。" {
		t.Fatalf("client1 did not receive takeover reason: %#v", closed1)
	}

	// If Herdr later closes client2's stream with ErrClosed, readDesktopTerminal preserves that exact reason.
	stream2 := newFakeDesktopStream(nil, directterminal.ErrClosed, nil)
	life2, stop2 := context.WithCancel(client2.Context())
	st2 := &desktopTerminal{id: "stream-2", target: target, stream: stream2, cancel: stop2}
	s.desktopTerminalMu.Lock()
	s.desktopTerminals[client2.ID()] = st2
	s.desktopTerminalMu.Unlock()
	go s.readDesktopTerminal(life2, client2, protocol.Inbound{PaneID: agent.PaneID, Target: &target}, st2, nil)
	_ = stream2.Close()

	closed2 := readMsg(ws2)
	if closed2["type"] != "terminal_closed" || closed2["stream_id"] != "stream-2" || closed2["reason"] != directterminal.ErrClosed.Error() {
		t.Fatalf("client2 did not receive Herdr close reason: %#v", closed2)
	}
}
