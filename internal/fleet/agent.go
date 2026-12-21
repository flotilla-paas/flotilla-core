package fleet

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/backend"
	"github.com/flotilla-paas/flotilla-core/internal/store"
	"github.com/flotilla-paas/flotilla-core/internal/version"
)

type AgentConfig struct {
	Endpoint    string       `json:"endpoint"`
	CACert      string       `json:"ca_cert"`
	CertPEM     string       `json:"cert_pem"`
	KeyPEM      string       `json:"key_pem"`
	NodeID      store.NodeID `json:"node_id"`
	Address     string       `json:"address,omitempty"`
	ProxyListen string       `json:"proxy_listen,omitempty"`
}

type EnrollOptions struct {
	Name        string
	Address     string
	ProxyListen string
}

func DefaultAgentConfigPath() string {
	if v := os.Getenv("FLOTILLA_AGENT_CONFIG"); v != "" {
		return v
	}
	return "/etc/flotilla-agent/config.json"
}

func LoadAgentConfig(path string) (*AgentConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg AgentConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse agent config: %w", err)
	}
	if cfg.Endpoint == "" || cfg.CACert == "" || cfg.CertPEM == "" || cfg.KeyPEM == "" || cfg.NodeID == "" {
		return nil, fmt.Errorf("agent config is incomplete; run flotilla-agent enroll")
	}
	return &cfg, nil
}

func SaveAgentConfig(path string, cfg *AgentConfig) error {
	dir := filepath.Dir(path)
	createdDir := false
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		createdDir = true
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if createdDir {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agent-config-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		ignoreErr(tmp.Close())
		ignoreErr(os.Remove(name))
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		ignoreErr(tmp.Close())
		ignoreErr(os.Remove(name))
		return err
	}
	if err := tmp.Close(); err != nil {
		ignoreErr(os.Remove(name))
		return err
	}
	return os.Rename(name, path)
}

func endpointHostPort(endpoint string) (string, string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("invalid control-plane endpoint %q", endpoint)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(host, port), host, nil
}

func proxyPortFromListen(listen string) int {
	port := proxyListenPort(listen)
	if port > 0 {
		return port
	}
	return 18080
}

func EnrollAgent(ctx context.Context, key string, opts EnrollOptions) (*AgentConfig, error) {
	endpoint, caPEM, token, err := decodeEnrollmentKey(key)
	if err != nil {
		return nil, err
	}
	addr, host, err := endpointHostPort(endpoint)
	if err != nil {
		return nil, err
	}
	pool, err := LoadAgentRootCAs(caPEM)
	if err != nil {
		return nil, err
	}
	address := opts.Address
	if address == "" {
		address = detectAdvertiseHost()
	}
	proxyListen := opts.ProxyListen
	if proxyListen == "" {
		proxyListen = net.JoinHostPort(address, "18080")
	}
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "worker"
	}
	name := opts.Name
	if name == "" {
		name = hostname
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config: &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    pool,
			ServerName: host,
			NextProtos: []string{"flotilla-agent"},
		},
	}
	conn, err := tlsDialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect control plane: %w", err)
	}
	defer func() { ignoreErr(conn.Close()) }()
	ignoreErr(conn.SetDeadline(time.Now().Add(20 * time.Second)))
	msg := WireMessage{
		Kind:         MessageEnroll,
		Token:        token,
		Name:         name,
		Hostname:     hostname,
		Address:      address,
		ProxyPort:    proxyPortFromListen(proxyListen),
		AgentVersion: version.String(),
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
	}
	if err := writeWire(conn, msg); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := readWire(reader)
	if err != nil {
		return nil, fmt.Errorf("read enroll response: %w", err)
	}
	if !resp.OK {
		return nil, fmt.Errorf("enrollment rejected: %s", resp.Error)
	}
	if resp.NodeID == "" || resp.ClientCert == "" || resp.ClientKey == "" {
		return nil, fmt.Errorf("enrollment response incomplete")
	}
	return &AgentConfig{
		Endpoint:    endpoint,
		CACert:      string(caPEM),
		CertPEM:     resp.ClientCert,
		KeyPEM:      resp.ClientKey,
		NodeID:      resp.NodeID,
		Address:     address,
		ProxyListen: proxyListen,
	}, nil
}

func RunAgent(ctx context.Context, cfg *AgentConfig, executor backend.Backend, logf func(string, ...any)) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		err := runAgentConn(ctx, cfg, executor, logf, func() { backoff = time.Second })
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logf("control plane connection: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

type uploadState struct {
	pr     *io.PipeReader
	pw     *io.PipeWriter
	mu     sync.Mutex
	cond   *sync.Cond
	queue  [][]byte
	ended  bool
	endErr error
}

func newUploadState() (*uploadState, *io.PipeReader) {
	pr, pw := io.Pipe()
	u := &uploadState{pr: pr, pw: pw}
	u.cond = sync.NewCond(&u.mu)
	go u.pump()
	return u, pr
}

func (u *uploadState) pump() {
	for {
		u.mu.Lock()
		for len(u.queue) == 0 && !u.ended {
			u.cond.Wait()
		}
		if len(u.queue) == 0 && u.ended {
			err := u.endErr
			u.mu.Unlock()
			ignoreErr(u.pw.CloseWithError(err))
			return
		}
		chunk := u.queue[0]
		u.queue = u.queue[1:]
		u.mu.Unlock()
		if _, err := u.pw.Write(chunk); err != nil {
			return
		}
	}
}

func (u *uploadState) push(data []byte) {
	u.mu.Lock()
	if !u.ended {
		u.queue = append(u.queue, append([]byte{}, data...))
	}
	u.mu.Unlock()
	u.cond.Signal()
}

func (u *uploadState) finish(err error) {
	u.mu.Lock()
	if !u.ended {
		u.ended = true
		u.endErr = err
	}
	u.mu.Unlock()
	u.cond.Broadcast()
}

func (u *uploadState) abort(err error) {
	u.finish(err)
	ignoreErr(u.pr.CloseWithError(err))
}

type agentConn struct {
	parent   context.Context
	conn     net.Conn
	reader   *bufio.Reader
	writeMu  sync.Mutex
	executor backend.Backend
	mu       sync.Mutex
	cancels  map[RequestID]context.CancelFunc
	closers  map[RequestID]io.Closer
	uploads  map[RequestID]*uploadState
	logf     func(string, ...any)
}

func runAgentConn(ctx context.Context, cfg *AgentConfig, executor backend.Backend, logf func(string, ...any), onConnected func()) error {
	addr, host, err := endpointHostPort(cfg.Endpoint)
	if err != nil {
		return err
	}
	pool, err := LoadAgentRootCAs([]byte(cfg.CACert))
	if err != nil {
		return err
	}
	cert, err := tls.X509KeyPair([]byte(cfg.CertPEM), []byte(cfg.KeyPEM))
	if err != nil {
		return fmt.Errorf("agent client certificate: %w", err)
	}
	tlsDialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 15 * time.Second},
		Config: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			RootCAs:      pool,
			Certificates: []tls.Certificate{cert},
			ServerName:   host,
			NextProtos:   []string{"flotilla-agent"},
		},
	}
	conn, err := tlsDialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("connect control plane: %w", err)
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			ignoreErr(conn.Close())
		case <-stopWatch:
		}
	}()
	defer close(stopWatch)
	ac := &agentConn{
		parent:   ctx,
		conn:     conn,
		reader:   bufio.NewReaderSize(conn, 128*1024),
		executor: executor,
		cancels:  map[RequestID]context.CancelFunc{},
		closers:  map[RequestID]io.Closer{},
		uploads:  map[RequestID]*uploadState{},
		logf:     logf,
	}
	defer func() {
		ignoreErr(conn.Close())
		ac.closeAll()
	}()
	ignoreErr(conn.SetDeadline(time.Now().Add(20 * time.Second)))
	hello := WireMessage{
		Kind:         MessageHello,
		NodeID:       cfg.NodeID,
		Address:      cfg.Address,
		ProxyPort:    proxyPortFromListen(cfg.ProxyListen),
		AgentVersion: version.String(),
		OS:           runtime.GOOS,
		Arch:         runtime.GOARCH,
	}
	if err := ac.send(hello); err != nil {
		return err
	}
	ack, err := readWire(ac.reader)
	if err != nil {
		return fmt.Errorf("read hello response: %w", err)
	}
	if !ack.OK {
		return fmt.Errorf("hello rejected: %s", ack.Error)
	}
	if onConnected != nil {
		onConnected()
	}
	stopHeartbeat := make(chan struct{})
	defer close(stopHeartbeat)
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopHeartbeat:
				return
			case <-ticker.C:
				if err := ac.send(WireMessage{Kind: MessagePing}); err != nil {
					ignoreErr(conn.Close())
					return
				}
			}
		}
	}()
	ignoreErr(conn.SetDeadline(time.Time{}))
	for {
		ignoreErr(conn.SetReadDeadline(time.Now().Add(90 * time.Second)))
		msg, err := readWire(ac.reader)
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			return err
		}
		switch msg.Kind {
		case MessageRequest:
			if msg.Method == MethodRestoreVolume {
				ac.startRestore(msg)
				continue
			}
			go ac.handleRequest(msg)
		case MessageCancel:
			ac.cancelRequest(msg.RequestID, errors.New("request cancelled"))
		case MessageChunk:
			ac.handleUploadChunk(msg)
		case MessageEnd:
			ac.handleUploadEnd(msg.RequestID)
		case MessagePing:
			ignoreErr(ac.send(WireMessage{Kind: MessagePong}))
		case MessagePong:
		default:
		}
	}
}

func (a *agentConn) send(msg WireMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_, err = a.conn.Write(append(raw, '\n'))
	return err
}

func (a *agentConn) sendResponse(id RequestID, result any, err error) {
	msg := WireMessage{Kind: MessageResponse, RequestID: id}
	if err != nil {
		msg.OK = false
		msg.Error = err.Error()
	} else {
		msg.OK = true
		if result != nil {
			raw, merr := json.Marshal(result)
			if merr != nil {
				msg.OK = false
				msg.Error = merr.Error()
			} else {
				msg.Result = raw
			}
		}
	}
	ignoreErr(a.send(msg))
}

func (a *agentConn) sendChunk(id RequestID, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	return a.send(WireMessage{Kind: MessageChunk, RequestID: id, Data: base64.StdEncoding.EncodeToString(data)})
}

func (a *agentConn) closeAll() {
	a.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.cancels))
	for _, c := range a.cancels {
		cancels = append(cancels, c)
	}
	closers := make([]io.Closer, 0, len(a.closers))
	for _, c := range a.closers {
		closers = append(closers, c)
	}
	uploads := make([]*uploadState, 0, len(a.uploads))
	for _, u := range a.uploads {
		uploads = append(uploads, u)
	}
	a.cancels = map[RequestID]context.CancelFunc{}
	a.closers = map[RequestID]io.Closer{}
	a.uploads = map[RequestID]*uploadState{}
	a.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	for _, c := range closers {
		ignoreErr(c.Close())
	}
	for _, u := range uploads {
		u.abort(ErrNodeOffline)
	}
}

func (a *agentConn) cancelRequest(id RequestID, err error) {
	a.mu.Lock()
	cancel := a.cancels[id]
	closer := a.closers[id]
	delete(a.cancels, id)
	delete(a.closers, id)
	upload := a.uploads[id]
	delete(a.uploads, id)
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if closer != nil {
		ignoreErr(closer.Close())
	}
	if upload != nil {
		upload.abort(err)
	}
}

func (a *agentConn) handleRequest(msg WireMessage) {
	ctx, cancel := context.WithCancel(a.parent)
	a.mu.Lock()
	a.cancels[msg.RequestID] = cancel
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		delete(a.cancels, msg.RequestID)
		delete(a.closers, msg.RequestID)
		a.mu.Unlock()
	}()
	switch msg.Method {
	case MethodReconcile:
		var intent backend.Intent
		if err := json.Unmarshal(msg.Params, &intent); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		state, err := a.executor.Reconcile(ctx, intent)
		a.sendResponse(msg.RequestID, state, err)
	case MethodScale:
		var intent backend.Intent
		if err := json.Unmarshal(msg.Params, &intent); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		a.sendResponse(msg.RequestID, nil, a.executor.Scale(ctx, intent))
	case MethodLogs:
		var req LogRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		opts := backend.LogOptions{Follow: req.Follow, Tail: req.Tail, Since: req.Since}
		rc, err := openExecutorLogs(ctx, a.executor, req.ServiceID, opts)
		if err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		a.mu.Lock()
		a.closers[msg.RequestID] = rc
		a.mu.Unlock()
		defer func() { ignoreErr(rc.Close()) }()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := rc.Read(buf)
			if n > 0 {
				if serr := a.sendChunk(msg.RequestID, buf[:n]); serr != nil {
					a.sendResponse(msg.RequestID, nil, serr)
					return
				}
			}
			if errors.Is(rerr, io.EOF) {
				a.sendResponse(msg.RequestID, nil, nil)
				return
			}
			if rerr != nil {
				if ctx.Err() != nil {
					a.sendResponse(msg.RequestID, nil, ctx.Err())
					return
				}
				if errors.Is(rerr, context.Canceled) {
					a.sendResponse(msg.RequestID, nil, rerr)
					return
				}
				a.sendResponse(msg.RequestID, nil, rerr)
				return
			}
			select {
			case <-ctx.Done():
				a.sendResponse(msg.RequestID, nil, ctx.Err())
				return
			default:
			}
		}
	case MethodMetrics:
		var req ServiceRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		st, err := a.executor.Metrics(ctx, req.ServiceID)
		a.sendResponse(msg.RequestID, st, err)
	case MethodDestroy:
		var req ServiceRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		a.sendResponse(msg.RequestID, nil, a.executor.Destroy(ctx, req.ServiceID))
	case MethodRemoveNetwork:
		var req NetworkRequest
		if err := json.Unmarshal(msg.Params, &req); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		a.sendResponse(msg.RequestID, nil, a.executor.RemoveNetwork(ctx, req.Name))
	case MethodArchiveVolume:
		var spec backend.VolumeSpec
		if err := json.Unmarshal(msg.Params, &spec); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		pr, pw := io.Pipe()
		go func() {
			err := a.executor.ArchiveVolume(ctx, spec, pw)
			ignoreErr(pw.CloseWithError(err))
		}()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := pr.Read(buf)
			if n > 0 {
				if serr := a.sendChunk(msg.RequestID, buf[:n]); serr != nil {
					ignoreErr(pr.Close())
					a.sendResponse(msg.RequestID, nil, serr)
					return
				}
			}
			if errors.Is(rerr, io.EOF) {
				a.sendResponse(msg.RequestID, nil, nil)
				return
			}
			if rerr != nil {
				a.sendResponse(msg.RequestID, nil, rerr)
				return
			}
		}
	case MethodDeleteVolume:
		var spec backend.VolumeSpec
		if err := json.Unmarshal(msg.Params, &spec); err != nil {
			a.sendResponse(msg.RequestID, nil, err)
			return
		}
		a.sendResponse(msg.RequestID, nil, a.executor.DeleteVolume(ctx, spec))
	default:
		a.sendResponse(msg.RequestID, nil, fmt.Errorf("unknown agent method %q", msg.Method))
	}
}

func openExecutorLogs(ctx context.Context, executor backend.Backend, sid store.ServiceID, opts backend.LogOptions) (io.ReadCloser, error) {
	if lb, ok := executor.(backend.LogOptionsBackend); ok {
		return lb.LogsOptions(ctx, sid, opts)
	}
	return executor.Logs(ctx, sid, opts.Follow)
}

func (a *agentConn) startRestore(msg WireMessage) {
	var spec backend.VolumeSpec
	if err := json.Unmarshal(msg.Params, &spec); err != nil {
		a.sendResponse(msg.RequestID, nil, err)
		return
	}
	ctx, cancel := context.WithCancel(a.parent)
	up, pr := newUploadState()
	a.mu.Lock()
	a.cancels[msg.RequestID] = cancel
	a.uploads[msg.RequestID] = up
	a.mu.Unlock()
	go func() {
		defer cancel()
		err := a.executor.RestoreVolume(ctx, spec, pr)
		ignoreErr(pr.CloseWithError(err))
		up.finish(err)
		a.mu.Lock()
		delete(a.uploads, msg.RequestID)
		delete(a.cancels, msg.RequestID)
		a.mu.Unlock()
		a.sendResponse(msg.RequestID, nil, err)
	}()
}

func (a *agentConn) handleUploadChunk(msg WireMessage) {
	data, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		return
	}
	a.mu.Lock()
	up := a.uploads[msg.RequestID]
	a.mu.Unlock()
	if up != nil {
		up.push(data)
	}
}

func (a *agentConn) handleUploadEnd(id RequestID) {
	a.mu.Lock()
	up := a.uploads[id]
	a.mu.Unlock()
	if up != nil {
		up.finish(nil)
	}
}
