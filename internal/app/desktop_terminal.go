package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/directterminal"
	"github.com/0cv/herdr-mobile-relay/internal/herdr"
	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

type desktopTerminalStream interface {
	Read() (directterminal.Frame, error)
	Input([]byte) error
	Resize(cols, rows int) error
	Scroll(lines int) error
	Close() error
}

type desktopTerminal struct {
	mu          sync.Mutex
	id          string
	target      protocol.TargetRef
	stream      desktopTerminalStream
	sequence    uint64
	cancel      context.CancelFunc
	closeReason atomic.Pointer[string]
}

func (dt *desktopTerminal) setCloseReason(reason string) {
	if reason == "" {
		return
	}
	dt.closeReason.CompareAndSwap(nil, &reason)
}

func (dt *desktopTerminal) getCloseReason() string {
	if p := dt.closeReason.Load(); p != nil {
		return *p
	}
	return ""
}

func (s *Server) dialDesktopTerminal(ctx context.Context, terminalID string, cols, rows int) (desktopTerminalStream, error) {
	if s.desktopTerminalDial != nil {
		return s.desktopTerminalDial(ctx, directterminal.SocketPath(s.cfg.SocketPath), terminalID, cols, rows)
	}
	return directterminal.Dial(ctx, directterminal.SocketPath(s.cfg.SocketPath), terminalID, cols, rows)
}

func (s *Server) evictConflictingDesktopTerminalsLocked(clientID string, target protocol.TargetRef) bool {
	evicted := false
	if prev, exists := s.desktopTerminals[clientID]; exists {
		delete(s.desktopTerminals, clientID)
		if sameTerminalBinding(prev.target, target) {
			evicted = true
		}
		prev.setCloseReason("已切换到新的终端连接。")
		prev.cancel()
		prev.stream.Close()
	}
	for otherID, other := range s.desktopTerminals {
		if otherID == clientID || !sameTerminalBinding(other.target, target) {
			continue
		}
		delete(s.desktopTerminals, otherID)
		other.setCloseReason("终端控制权已由其他设备接管。")
		other.cancel()
		other.stream.Close()
		evicted = true
	}
	return evicted
}

func (s *Server) openDesktopTerminalStream(ctx context.Context, terminalID string, cols, rows int, retryOnBusy bool) (desktopTerminalStream, *directterminal.Frame, error) {
	attempts := 1
	if retryOnBusy {
		attempts = 8
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			wait := time.NewTimer(40 * time.Millisecond)
			select {
			case <-ctx.Done():
				wait.Stop()
				return nil, nil, ctx.Err()
			case <-wait.C:
			}
		}
		stream, err := s.dialDesktopTerminal(ctx, terminalID, cols, rows)
		if err != nil {
			lastErr = err
			if !retryOnBusy || ctx.Err() != nil {
				return nil, nil, err
			}
			continue
		}
		stop := context.AfterFunc(ctx, func() { stream.Close() })
		frame, readErr := stream.Read()
		if !stop() {
			stream.Close()
			return nil, nil, ctx.Err()
		}
		if readErr == nil {
			return stream, &frame, nil
		}
		stream.Close()
		lastErr = readErr
		if !retryOnBusy || (!errors.Is(readErr, directterminal.ErrRejected) && !errors.Is(readErr, directterminal.ErrClosed)) || ctx.Err() != nil {
			return nil, nil, readErr
		}
	}
	return nil, nil, lastErr
}

func desktopTerminalAvailable(status herdr.ServerStatus) bool {
	return (runtime.GOOS == "linux" || runtime.GOOS == "darwin" || runtime.GOOS == "windows") && status.ServerProtocolKnown && status.ServerProtocol == directterminal.ProtocolVersion
}

func (s *Server) desktopTerminalCurrent(ctx context.Context, client *transport.ClientConn, in protocol.Inbound) bool {
	if ctx.Err() != nil {
		return false
	}
	action, _ := protocol.ClassifyAction("terminal_open")
	if s.authorizeDeviceAction(client, action, "") != nil || validateExactPaneTarget(s.state, in, true) != nil || in.Target == nil || s.herdrC == nil {
		return false
	}
	// This read validates the mutation guard itself; do not recursively run the
	// parent's dispatch guard when PaneGet sends its JSON query.
	check, cancel := context.WithTimeout(client.Context(), 2*time.Second)
	defer cancel()
	pane, err := s.herdrC.PaneGet(check, in.PaneID)
	return err == nil && ctx.Err() == nil && check.Err() == nil && pane != nil && pane.ID == in.PaneID && pane.TerminalID == in.Target.TerminalID && s.authorizeDeviceAction(client, action, "") == nil && validateExactPaneTarget(s.state, in, true) == nil
}

func sameTerminalBinding(a, b protocol.TargetRef) bool {
	return a.ServerSessionID == b.ServerSessionID && a.PaneID == b.PaneID && a.TerminalID != "" && a.TerminalID == b.TerminalID
}

// desktopTerminalBindingCurrent checks that an already-attached direct terminal
// stream is still authorized and still refers to the same live PTY
// (server_session_id, pane_id, terminal_id). Agent session or binding changes
// inside the same PTY must not drop the user's terminal connection.
func (s *Server) desktopTerminalBindingCurrent(client *transport.ClientConn, target protocol.TargetRef) bool {
	action, _ := protocol.ClassifyAction("terminal_open")
	if s.authorizeDeviceAction(client, action, "") != nil {
		return false
	}
	agent, ok := s.state.Agent(target.PaneID)
	if !ok {
		return false
	}
	serverSessionID := agent.ServerSessionID
	if serverSessionID == "" {
		serverSessionID = "primary"
	}
	return target.ServerSessionID == serverSessionID && target.TerminalID != "" && target.TerminalID == agent.TerminalID
}

func (s *Server) handleDesktopTerminal(ctx context.Context, client *transport.ClientConn, in protocol.Inbound, admitted func()) {
	fail := func(message string) {
		s.sendCommandResult(client, in.RequestID, in.Type, false, "failed", message, in.PaneID, nil)
	}
	if in.Type == "terminal_close" {
		s.closeDesktopTerminal(client.ID(), in.StreamID)
		s.sendCommandResult(client, in.RequestID, in.Type, true, "completed", "", in.PaneID, nil)
		return
	}
	identity, authenticated := client.Identity()
	if !authenticated || identity.Role != "controller" {
		fail("原生终端需要已配对的控制者设备")
		return
	}
	if in.Type == "terminal_open" {
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
			fail("此 Relay 主机暂不支持原生终端桥接")
			return
		}
		s.desktopTerminalMu.Lock()
		defer s.desktopTerminalMu.Unlock()
		admitted()
		if s.desktopTerminals == nil {
			s.desktopTerminals = make(map[string]*desktopTerminal)
		}
		check, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if !s.desktopTerminalCurrent(check, client, in) {
			fail("终端身份已变化，请刷新后重试")
			return
		}
		evicted := s.evictConflictingDesktopTerminalsLocked(client.ID(), *in.Target)
		if len(s.desktopTerminals) >= 64 {
			fail("原生终端连接数已达上限")
			return
		}
		stream, firstFrame, err := s.openDesktopTerminalStream(check, in.Target.TerminalID, in.Columns, in.Rows, evicted)
		if err != nil {
			if errors.Is(err, directterminal.ErrRejected) || errors.Is(err, directterminal.ErrClosed) {
				fail("无法附加终端：终端当前由本机 Herdr 或其他控制者占用")
			} else {
				fail("无法附加终端：需要 Herdr 协议 22，且终端没有其他写入控制者")
			}
			return
		}
		if !s.desktopTerminalCurrent(check, client, in) {
			stream.Close()
			fail("终端在连接期间已变化")
			return
		}
		life, stop := context.WithCancel(client.Context())
		st := &desktopTerminal{id: rand.Text(), target: *in.Target, stream: stream, cancel: stop}
		s.desktopTerminals[client.ID()] = st
		s.sendCommandResult(client, in.RequestID, in.Type, true, "completed", "", in.PaneID, map[string]any{"stream_id": st.id})
		go s.readDesktopTerminal(life, client, in, st, firstFrame)
		return
	}
	s.desktopTerminalMu.Lock()
	st := s.desktopTerminals[client.ID()]
	if st != nil {
		st.mu.Lock()
	}
	s.desktopTerminalMu.Unlock()
	admitted()
	if st == nil {
		fail("终端连接已关闭")
		return
	}
	defer st.mu.Unlock()
	if in.StreamID != st.id || in.Target == nil || !sameTerminalBinding(*in.Target, st.target) {
		fail("终端连接身份不匹配")
		return
	}
	if !s.desktopTerminalBindingCurrent(client, st.target) {
		st.cancel()
		st.stream.Close()
		fail("终端身份或权限已变化")
		return
	}
	if in.TerminalSequence != st.sequence+1 {
		st.cancel()
		st.stream.Close()
		fail("终端输入序号不连续，连接已关闭")
		return
	}
	var err error
	switch in.Type {
	case "terminal_input":
		var data []byte
		if len(in.Data) > 45000 {
			err = errors.New("input too large")
		} else {
			data, err = base64.StdEncoding.DecodeString(in.Data)
		}
		if err == nil {
			err = st.stream.Input(data)
		}
	case "terminal_resize":
		err = st.stream.Resize(in.Columns, in.Rows)
	case "terminal_scroll":
		err = st.stream.Scroll(in.Lines)
	}
	if err != nil {
		st.cancel()
		st.stream.Close()
		fail("终端操作结果未确认，连接已关闭；不会自动重发")
		return
	}
	st.sequence++
	s.sendCommandResult(client, in.RequestID, in.Type, true, "completed", "", in.PaneID, nil)
}

func (s *Server) closeDesktopTerminal(clientID, streamID string) {
	s.desktopTerminalMu.Lock()
	st := s.desktopTerminals[clientID]
	if st != nil && (streamID == "" || st.id == streamID) {
		delete(s.desktopTerminals, clientID)
	} else {
		st = nil
	}
	s.desktopTerminalMu.Unlock()
	if st != nil {
		st.cancel()
		st.stream.Close()
	}
}
func (s *Server) readDesktopTerminal(ctx context.Context, client *transport.ClientConn, in protocol.Inbound, st *desktopTerminal, firstFrame *directterminal.Frame) {
	defer s.closeDesktopTerminal(client.ID(), st.id)
	go func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				st.stream.Close()
				return
			case <-tick.C:
				if !s.desktopTerminalBindingCurrent(client, st.target) {
					st.stream.Close()
					return
				}
				if s.herdrC != nil {
					check, cancel := context.WithTimeout(ctx, 2*time.Second)
					pane, err := s.herdrC.PaneGet(check, st.target.PaneID)
					cancel()
					if err == nil && pane != nil && (pane.ID != st.target.PaneID || pane.TerminalID != st.target.TerminalID) {
						st.stream.Close()
						return
					}
				}
			}
		}
	}()
	sequence := uint64(0)
	pending := firstFrame
	for {
		var (
			frame directterminal.Frame
			err   error
		)
		if pending != nil {
			frame = *pending
			pending = nil
		} else {
			frame, err = st.stream.Read()
		}
		if err != nil {
			reason := st.getCloseReason()
			if reason == "" {
				if !s.desktopTerminalBindingCurrent(client, st.target) {
					reason = "终端身份或权限已变化，连接已关闭。"
				} else if errors.Is(err, directterminal.ErrRejected) || errors.Is(err, directterminal.ErrClosed) {
					reason = err.Error()
				} else {
					reason = "终端已断开；远端 Agent 继续运行。"
				}
			}
			s.hub.Send(client, map[string]any{"type": "terminal_closed", "stream_id": st.id, "reason": reason})
			return
		}
		if !s.desktopTerminalBindingCurrent(client, st.target) {
			s.hub.Send(client, map[string]any{"type": "terminal_closed", "stream_id": st.id, "reason": "终端身份或权限已变化，连接已关闭。"})
			return
		}
		sequence++
		sendCtx, cancelSend := context.WithTimeout(ctx, 15*time.Second)
		sent := s.hub.SendBackpressured(sendCtx, client, map[string]any{"type": "terminal_output", "stream_id": st.id, "sequence": sequence, "columns": frame.Columns, "rows": frame.Rows, "data": base64.StdEncoding.EncodeToString(frame.Data)})
		cancelSend()
		if !sent {
			if client.Context().Err() == nil {
				reason := st.getCloseReason()
				if reason == "" {
					reason = "终端输出阻塞超时，请重新连接。"
				}
				s.hub.Send(client, map[string]any{"type": "terminal_closed", "stream_id": st.id, "reason": reason})
			}
			return
		}
	}
}
