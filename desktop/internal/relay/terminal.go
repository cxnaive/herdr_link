package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"time"
)

const (
	maxTerminalQueueItems = 2048
	maxTerminalQueueBytes = 4 * 1024 * 1024
)

type queuedTerminalEvent struct {
	msg  Message
	size int
}

// TerminalConn is the native terminal's transport. It never starts a local shell.
// Event delivery is bounded; an overloaded or interrupted stream fails closed.
type TerminalConn struct {
	session    *Session
	agent      Agent
	id         string
	mu         sync.Mutex
	stateMu    sync.Mutex
	sequence   uint64
	inflight   chan struct{}
	reader     *io.PipeReader
	writer     *io.PipeWriter
	qMu        sync.Mutex
	qCond      *sync.Cond
	queue      []queuedTerminalEvent
	queueBytes int
	qClosed    bool
	done       chan struct{}
	err        error
	once       sync.Once
	closeOnce  sync.Once
	geometry   func(int, int)
	consume    sync.Once
	life       context.Context
	cancel     context.CancelFunc
}

func NewTerminalConn(s *Session, a Agent) *TerminalConn {
	r, w := io.Pipe()
	life, cancel := context.WithCancel(context.Background())
	tc := &TerminalConn{
		session:  s,
		agent:    a,
		reader:   r,
		writer:   w,
		inflight: make(chan struct{}, 32),
		done:     make(chan struct{}),
		life:     life,
		cancel:   cancel,
	}
	tc.qCond = sync.NewCond(&tc.qMu)
	return tc
}

// UpdateAgent refreshes the cached Agent metadata (such as Generation,
// AgentSessionID, BindingEpoch, Cwd) while staying attached to the same PTY.
func (t *TerminalConn) UpdateAgent(a Agent) {
	t.stateMu.Lock()
	if t.agent.TerminalIdentity() == a.TerminalIdentity() {
		t.agent = a
	}
	t.stateMu.Unlock()
}

// Err returns the reason the terminal stream closed, if any.
func (t *TerminalConn) Err() error {
	t.stateMu.Lock()
	defer t.stateMu.Unlock()
	return t.err
}

func (t *TerminalConn) Open(ctx context.Context) error {
	if err := t.session.attachTerminal(t); err != nil {
		t.shutdown(err)
		return err
	}
	t.stateMu.Lock()
	m := t.agent.Request("terminal_open")
	t.stateMu.Unlock()
	m["columns"] = 100
	m["rows"] = 30
	reply, err := t.session.Request(ctx, m)
	if err != nil {
		t.shutdown(err)
		return err
	}
	id := Text(reply, "stream_id")
	t.stateMu.Lock()
	t.id = id
	t.stateMu.Unlock()
	if id == "" {
		t.shutdown(errors.New("无效终端连接"))
		return errors.New("无效终端连接")
	}
	select {
	case <-t.done:
		t.closeRemote(id)
		return io.ErrClosedPipe
	default:
	}
	return nil
}
func (t *TerminalConn) Start(geometry func(int, int)) {
	t.stateMu.Lock()
	t.geometry = geometry
	t.stateMu.Unlock()
	t.consume.Do(func() {
		go func() {
			select {
			case <-t.session.Done():
				t.shutdown(errors.New("Relay 连接中断"))
			case <-t.done:
			}
		}()
		go t.readEvents()
	})
}
func (t *TerminalConn) Accept(m Message) {
	size := len(Text(m, "data")) + 64
	t.qMu.Lock()
	if t.qClosed {
		t.qMu.Unlock()
		return
	}
	if len(t.queue) >= maxTerminalQueueItems || t.queueBytes+size > maxTerminalQueueBytes {
		t.qMu.Unlock()
		t.shutdown(errors.New("终端输出超过缓冲上限，请重新连接"))
		return
	}
	t.queue = append(t.queue, queuedTerminalEvent{msg: m, size: size})
	t.queueBytes += size
	t.qCond.Signal()
	t.qMu.Unlock()
}
func (t *TerminalConn) popEvents() ([]queuedTerminalEvent, bool) {
	t.qMu.Lock()
	defer t.qMu.Unlock()
	for len(t.queue) == 0 && !t.qClosed {
		t.qCond.Wait()
	}
	if len(t.queue) == 0 {
		return nil, false
	}
	batch := t.queue
	t.queue = nil
	t.queueBytes = 0
	return batch, true
}
func (t *TerminalConn) readEvents() {
	expected := int64(1)
	var coalesced bytes.Buffer
	flush := func() bool {
		if coalesced.Len() == 0 {
			return true
		}
		_, err := t.writer.Write(coalesced.Bytes())
		coalesced.Reset()
		if err != nil {
			t.shutdown(err)
			return false
		}
		return true
	}
	for {
		batch, ok := t.popEvents()
		if !ok {
			return
		}
		t.stateMu.Lock()
		id, geometry := t.id, t.geometry
		t.stateMu.Unlock()
		for _, item := range batch {
			m := item.msg
			if Text(m, "stream_id") != id {
				continue
			}
			if Text(m, "type") == "terminal_closed" {
				flush()
				reason := Text(m, "reason")
				if reason == "" {
					reason = "远程终端已断开"
				}
				t.shutdown(errors.New(reason))
				return
			}
			if Number(m, "sequence") != expected {
				t.shutdown(errors.New("终端帧不连续"))
				return
			}
			expected++
			data, err := base64.StdEncoding.DecodeString(Text(m, "data"))
			if err != nil || len(data) > 2*1024*1024 {
				t.shutdown(errors.New("无效终端数据"))
				return
			}
			cols, rows := int(Number(m, "columns")), int(Number(m, "rows"))
			if (cols != 0 || rows != 0) && (cols < 2 || cols > 512 || rows < 2 || rows > 256) {
				t.shutdown(errors.New("终端尺寸无效，请重新连接"))
				return
			}
			if cols > 0 && rows > 0 && geometry != nil {
				if !flush() {
					return
				}
				geometry(cols, rows)
			}
			coalesced.Write(data)
		}
		if !flush() {
			return
		}
	}
}
func (t *TerminalConn) Read(b []byte) (int, error) { return t.reader.Read(b) }
func (t *TerminalConn) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		n := min(len(b), 32768)
		if err := t.operation("terminal_input", Message{"data": base64.StdEncoding.EncodeToString(b[:n])}); err != nil {
			return total, err
		}
		total += n
		b = b[n:]
	}
	return total, nil
}
func (t *TerminalConn) Resize(cols, rows int) error {
	return t.operation("terminal_resize", Message{"columns": cols, "rows": rows})
}
func (t *TerminalConn) Scroll(lines int) error {
	return t.operation("terminal_scroll", Message{"lines": max(-1000, min(1000, lines))})
}
func (t *TerminalConn) operation(action string, fields Message) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-t.done:
		return io.ErrClosedPipe
	case t.inflight <- struct{}{}:
	}
	select {
	case <-t.done:
		<-t.inflight
		return io.ErrClosedPipe
	default:
	}
	t.stateMu.Lock()
	m := t.agent.Request(action)
	m["stream_id"] = t.id
	t.stateMu.Unlock()
	m["terminal_sequence"] = t.sequence + 1
	for k, v := range fields {
		m[k] = v
	}
	ctx, cancel := context.WithTimeout(t.life, 8*time.Second)
	wait, err := t.session.beginRequest(ctx, m)
	if err != nil {
		cancel()
		<-t.inflight
		t.shutdown(err)
		return err
	}
	t.sequence++
	go func() {
		defer cancel()
		defer func() { <-t.inflight }()
		if _, err := wait(); err != nil {
			t.shutdown(err)
		}
	}()
	return nil
}
func (t *TerminalConn) shutdown(err error) {
	t.once.Do(func() {
		t.stateMu.Lock()
		t.err = err
		id := t.id
		t.stateMu.Unlock()
		t.cancel()
		t.session.detachTerminal(t)
		close(t.done)
		t.qMu.Lock()
		t.qClosed = true
		t.queue = nil
		t.queueBytes = 0
		t.qCond.Broadcast()
		t.qMu.Unlock()
		t.reader.CloseWithError(err)
		t.writer.CloseWithError(err)
		if id != "" {
			t.closeRemote(id)
		}
	})
}
func (t *TerminalConn) Close() error {
	t.shutdown(io.EOF)
	return nil
}
func (t *TerminalConn) closeRemote(id string) {
	t.closeOnce.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			t.stateMu.Lock()
			m := t.agent.Request("terminal_close")
			t.stateMu.Unlock()
			m["stream_id"] = id
			_, _ = t.session.Request(ctx, m)
		}()
	})
}
