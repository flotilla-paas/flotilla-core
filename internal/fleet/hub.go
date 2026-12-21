package fleet

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

var ErrNodeOffline = errors.New("node offline")

type pendingCall struct {
	stream     bool
	chunks     chan []byte
	done       chan WireMessage
	readerDone chan struct{}
}

type session struct {
	nodeID    store.NodeID
	conn      net.Conn
	reader    *bufio.Reader
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[RequestID]*pendingCall
	closed    chan struct{}
	closeOnce sync.Once
}

func newSession(nodeID store.NodeID, conn net.Conn) *session {
	return &session{
		nodeID:  nodeID,
		conn:    conn,
		reader:  bufio.NewReaderSize(conn, 128*1024),
		pending: map[RequestID]*pendingCall{},
		closed:  make(chan struct{}),
	}
}

func (s *session) send(msg WireMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	select {
	case <-s.closed:
		return ErrNodeOffline
	default:
	}
	if _, err := s.conn.Write(append(raw, '\n')); err != nil {
		return err
	}
	return nil
}

func (s *session) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		if err := s.conn.Close(); err != nil {
			return
		}
	})
}

func (s *session) addPending(id RequestID, call *pendingCall) {
	s.pendingMu.Lock()
	s.pending[id] = call
	s.pendingMu.Unlock()
}

func (s *session) takePending(id RequestID) *pendingCall {
	s.pendingMu.Lock()
	call := s.pending[id]
	delete(s.pending, id)
	s.pendingMu.Unlock()
	return call
}

func (s *session) dropPending(id RequestID) {
	s.pendingMu.Lock()
	delete(s.pending, id)
	s.pendingMu.Unlock()
}

func (s *session) failPending(err error) {
	s.pendingMu.Lock()
	calls := make([]*pendingCall, 0, len(s.pending))
	for id, call := range s.pending {
		calls = append(calls, call)
		delete(s.pending, id)
	}
	s.pendingMu.Unlock()
	msg := WireMessage{Kind: MessageResponse, OK: false, Error: err.Error()}
	for _, call := range calls {
		select {
		case call.done <- msg:
		default:
		}
		if call.stream {
			close(call.chunks)
		}
	}
}

func (s *session) handleIncoming(msg WireMessage) {
	switch msg.Kind {
	case MessageChunk:
		data, err := base64.StdEncoding.DecodeString(msg.Data)
		if err != nil {
			return
		}
		s.pendingMu.Lock()
		call := s.pending[msg.RequestID]
		s.pendingMu.Unlock()
		if call == nil || !call.stream {
			return
		}
		select {
		case call.chunks <- data:
		case <-call.readerDone:
			return
		case <-s.closed:
		}
	case MessagePing:
		ignoreErr(s.send(WireMessage{Kind: MessagePong}))
	case MessagePong:
	case MessageResponse:
		call := s.takePending(msg.RequestID)
		if call == nil {
			return
		}
		select {
		case call.done <- msg:
		default:
		}
		if call.stream {
			close(call.chunks)
		}
	default:
	}
}

func (s *session) readLoop() error {
	for {
		ignoreErr(s.conn.SetReadDeadline(time.Now().Add(90 * time.Second)))
		msg, err := readWire(s.reader)
		if err != nil {
			return err
		}
		s.handleIncoming(msg)
	}
}

type Hub struct {
	st       store.Store
	logf     func(string, ...any)
	mu       sync.Mutex
	sessions map[store.NodeID]*session
}

func NewHub(st store.Store, logf func(string, ...any)) *Hub {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Hub{st: st, logf: logf, sessions: map[store.NodeID]*session{}}
}

type SessionInfo struct {
	Address      string
	ProxyPort    int
	AgentVersion string
	OS           string
	Arch         string
	LastSeen     time.Time
}

func (h *Hub) Register(s *session, info SessionInfo) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.mu.Lock()
	if err := h.st.SetNodeOnline(ctx, s.nodeID, info.Address, info.ProxyPort, info.AgentVersion, info.OS, info.Arch, info.LastSeen); err != nil {
		h.mu.Unlock()
		s.close()
		return
	}
	old := h.sessions[s.nodeID]
	h.sessions[s.nodeID] = s
	h.mu.Unlock()
	if old != nil && old != s {
		old.close()
	}
	go func() {
		if err := s.readLoop(); !errors.Is(err, net.ErrClosed) {
			h.logf("node %s session closed: %v", s.nodeID, err)
		}
		h.unregister(s)
	}()
}

func (h *Hub) unregister(s *session) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.mu.Lock()
	current := h.sessions[s.nodeID]
	if current == s {
		delete(h.sessions, s.nodeID)
		if err := h.st.SetNodeOffline(ctx, s.nodeID); err != nil && !errors.Is(err, store.ErrNotFound) {
			h.logf("mark node %s offline: %v", s.nodeID, err)
		}
	}
	h.mu.Unlock()
	s.close()
	s.failPending(ErrNodeOffline)
}

func (h *Hub) Disconnect(nodeID store.NodeID) {
	h.mu.Lock()
	s := h.sessions[nodeID]
	h.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (h *Hub) Online(nodeID store.NodeID) bool {
	h.mu.Lock()
	_, ok := h.sessions[nodeID]
	h.mu.Unlock()
	return ok
}

func (h *Hub) session(nodeID store.NodeID) (*session, error) {
	h.mu.Lock()
	s := h.sessions[nodeID]
	h.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("%w: %s", ErrNodeOffline, nodeID)
	}
	return s, nil
}

func (h *Hub) Call(ctx context.Context, nodeID store.NodeID, method string, params any, result any) error {
	s, err := h.session(nodeID)
	if err != nil {
		return err
	}
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := newRequestID()
	call := &pendingCall{done: make(chan WireMessage, 1)}
	s.addPending(id, call)
	defer s.dropPending(id)
	if err := s.send(WireMessage{Kind: MessageRequest, RequestID: id, Method: method, Params: paramsRaw}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		ignoreErr(s.send(WireMessage{Kind: MessageCancel, RequestID: id}))
		return ctx.Err()
	case <-s.closed:
		return ErrNodeOffline
	case resp := <-call.done:
		if !resp.OK {
			if resp.Error == "" {
				return errors.New("agent request failed")
			}
			return errors.New(resp.Error)
		}
		if result != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return fmt.Errorf("decode agent response: %w", err)
			}
		}
		return nil
	}
}

type streamReader struct {
	ctx       context.Context
	session   *session
	requestID RequestID
	call      *pendingCall
	buf       []byte
	closeOnce sync.Once
	closed    chan struct{}
}

func (r *streamReader) Read(p []byte) (int, error) {
	if len(r.buf) > 0 {
		n := copy(p, r.buf)
		r.buf = r.buf[n:]
		return n, nil
	}
	for {
		select {
		case <-r.closed:
			return 0, io.EOF
		case <-r.ctx.Done():
			ignoreErr(r.Close())
			return 0, r.ctx.Err()
		case <-r.session.closed:
			return 0, ErrNodeOffline
		case chunk, ok := <-r.call.chunks:
			if !ok {
				select {
				case resp := <-r.call.done:
					if !resp.OK {
						if resp.Error == "" {
							return 0, errors.New("agent stream failed")
						}
						return 0, errors.New(resp.Error)
					}
					return 0, io.EOF
				default:
					return 0, io.EOF
				}
			}
			if len(chunk) == 0 {
				continue
			}
			r.buf = chunk
			n := copy(p, r.buf)
			r.buf = r.buf[n:]
			return n, nil
		}
	}
}

func (r *streamReader) Close() error {
	r.closeOnce.Do(func() {
		close(r.closed)
		close(r.call.readerDone)
		r.session.dropPending(r.requestID)
		ignoreErr(r.session.send(WireMessage{Kind: MessageCancel, RequestID: r.requestID}))
	})
	return nil
}

func (h *Hub) CallStream(ctx context.Context, nodeID store.NodeID, method string, params any) (io.ReadCloser, error) {
	s, err := h.session(nodeID)
	if err != nil {
		return nil, err
	}
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	id := newRequestID()
	call := &pendingCall{stream: true, chunks: make(chan []byte, 128), done: make(chan WireMessage, 1), readerDone: make(chan struct{})}
	s.addPending(id, call)
	if err := s.send(WireMessage{Kind: MessageRequest, RequestID: id, Method: method, Params: paramsRaw}); err != nil {
		s.dropPending(id)
		return nil, err
	}
	return &streamReader{ctx: ctx, session: s, requestID: id, call: call, closed: make(chan struct{})}, nil
}

func responseError(resp WireMessage, fallback string) error {
	if resp.OK {
		return nil
	}
	if resp.Error == "" {
		return errors.New(fallback)
	}
	return errors.New(resp.Error)
}

func (h *Hub) Upload(ctx context.Context, nodeID store.NodeID, method string, params any, src io.Reader) error {
	s, err := h.session(nodeID)
	if err != nil {
		return err
	}
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	id := newRequestID()
	call := &pendingCall{done: make(chan WireMessage, 1)}
	s.addPending(id, call)
	defer s.dropPending(id)
	if err := s.send(WireMessage{Kind: MessageRequest, RequestID: id, Method: method, Params: paramsRaw}); err != nil {
		return err
	}
	checkEarly := func() (bool, error) {
		select {
		case resp := <-call.done:
			return true, responseError(resp, "agent upload failed")
		default:
			return false, nil
		}
	}
	reader := bufio.NewReaderSize(src, 32*1024)
	buf := make([]byte, 32*1024)
	for {
		select {
		case <-ctx.Done():
			ignoreErr(s.send(WireMessage{Kind: MessageCancel, RequestID: id}))
			return ctx.Err()
		default:
		}
		if done, err := checkEarly(); done {
			return err
		}
		n, readErr := reader.Read(buf)
		if n > 0 {
			if err := s.send(WireMessage{Kind: MessageChunk, RequestID: id, Data: base64.StdEncoding.EncodeToString(buf[:n])}); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			ignoreErr(s.send(WireMessage{Kind: MessageCancel, RequestID: id}))
			return readErr
		}
	}
	if err := s.send(WireMessage{Kind: MessageEnd, RequestID: id}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		ignoreErr(s.send(WireMessage{Kind: MessageCancel, RequestID: id}))
		return ctx.Err()
	case <-s.closed:
		return ErrNodeOffline
	case resp := <-call.done:
		return responseError(resp, "agent upload failed")
	}
}

var _ backend.Backend = (*FleetBackend)(nil)
