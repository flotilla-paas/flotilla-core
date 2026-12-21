package fleet

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type ControlPlaneConfig struct {
	Listen    string
	Advertise string
	DataDir   string
	Logf      func(string, ...any)
}

type ControlPlane struct {
	st       store.Store
	hub      *Hub
	ca       *CA
	server   *tls.Config
	listener net.Listener
	endpoint string
	host     string
	port     int
	logf     func(string, ...any)
	closeMu  sync.Once
}

func NewControlPlane(st store.Store, cfg ControlPlaneConfig) (*ControlPlane, error) {
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = "0.0.0.0:9443"
	}
	listenHost, listenPort, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("invalid agent listen address %q: %w", cfg.Listen, err)
	}
	port, err := strconv.Atoi(listenPort)
	if err != nil || port < 0 || port > 65535 {
		return nil, fmt.Errorf("invalid agent listen port %q", listenPort)
	}
	caCertPath := filepath.Join(cfg.DataDir, "agent-ca.crt")
	caKeyPath := filepath.Join(cfg.DataDir, "agent-ca.key")
	serverCertPath := filepath.Join(cfg.DataDir, "agent-server.crt")
	serverKeyPath := filepath.Join(cfg.DataDir, "agent-server.key")
	ca, err := LoadOrCreateCA(caCertPath, caKeyPath)
	if err != nil {
		return nil, err
	}
	advertiseHost, advertisePort, err := parseAdvertise(cfg.Advertise, listenHost, port)
	if err != nil {
		return nil, err
	}
	certPEM, keyPEM, err := EnsureServerCert(ca, serverCertPath, serverKeyPath, advertiseHost)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("load agent server keypair: %w", err)
	}
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen agent port: %w", err)
	}
	if advertisePort == 0 {
		if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
			advertisePort = tcpAddr.Port
		}
	}

	if advertiseHost == "" {
		advertiseHost = detectAdvertiseHost()
	}
	endpoint := "https://" + net.JoinHostPort(advertiseHost, strconv.Itoa(advertisePort))
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    ca.Pool(),
		ClientAuth:   tls.VerifyClientCertIfGiven,
		NextProtos:   []string{"flotilla-agent"},
	}
	cp := &ControlPlane{
		st:       st,
		hub:      NewHub(st, cfg.Logf),
		ca:       ca,
		server:   tlsCfg,
		listener: listener,
		endpoint: endpoint,
		host:     advertiseHost,
		port:     advertisePort,
		logf:     cfg.Logf,
	}
	cp.markWorkersOffline(context.Background())
	return cp, nil
}

func parseAdvertise(raw, listenHost string, listenPort int) (string, int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		host := listenHost
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = detectAdvertiseHost()
		}
		return host, listenPort, nil
	}
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	raw = strings.TrimSuffix(raw, "/")
	if host, portStr, err := net.SplitHostPort(raw); err == nil {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", 0, fmt.Errorf("invalid agent advertise port %q", portStr)
		}
		if host == "" {
			host = detectAdvertiseHost()
		}
		return host, port, nil
	}
	if port := listenPort; port > 0 {
		return raw, port, nil
	}
	return raw, 0, nil
}

func detectAdvertiseHost() string {
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLinkLocalUnicast() {
				return v4.String()
			}
		}
	}
	return "127.0.0.1"
}

func (cp *ControlPlane) Endpoint() string { return cp.endpoint }
func (cp *ControlPlane) Hub() *Hub        { return cp.hub }
func (cp *ControlPlane) Port() int        { return cp.port }

func (cp *ControlPlane) markWorkersOffline(ctx context.Context) {
	nodes, err := cp.st.ListNodes(ctx)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if n.IsLocal || n.Status == store.NodeStatusOffline {
			continue
		}
		if err := cp.st.SetNodeOffline(ctx, n.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			cp.logf("mark node %s offline: %v", n.ID, err)
		}
	}
}

func (cp *ControlPlane) Start(ctx context.Context) {
	go func() {
		<-ctx.Done()
		ignoreErr(cp.listener.Close())
	}()
	for {
		conn, err := cp.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			cp.logf("agent accept: %v", err)
			continue
		}
		go cp.handleConn(tls.Server(conn, cp.server))
	}
}

func (cp *ControlPlane) Close() {
	cp.closeMu.Do(func() {
		if err := cp.listener.Close(); err != nil {
			return
		}
	})
}

func (cp *ControlPlane) NewEnrollmentKey(ctx context.Context, ttl time.Duration) (string, *store.NodeEnrollmentKey, error) {
	if ttl <= 0 {
		ttl = time.Hour
	}
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", nil, err
	}
	token := "enr_" + hex.EncodeToString(tokenBytes)
	sum := sha256.Sum256([]byte(token))
	now := time.Now().UTC()
	prefix := token
	if len(prefix) > 10 {
		prefix = prefix[:10]
	}
	rec := &store.NodeEnrollmentKey{
		ID:        store.NodeEnrollmentKeyID(newID("nek")),
		TokenHash: hex.EncodeToString(sum[:]),
		Prefix:    prefix,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	if err := cp.st.CreateNodeEnrollmentKey(ctx, rec); err != nil {
		return "", nil, err
	}
	key, err := encodeEnrollmentKey(cp.endpoint, cp.ca.CertPEM(), token)
	if err != nil {
		ignoreErr(cp.st.DeleteNodeEnrollmentKey(ctx, rec.ID))
		return "", nil, err
	}
	return key, rec, nil
}

func (cp *ControlPlane) EnrollmentCommand(key string) string {
	return "flotilla-agent enroll " + key
}

func (cp *ControlPlane) handleConn(tlsConn *tls.Conn) {
	ignoreErr(tlsConn.SetDeadline(time.Now().Add(20 * time.Second)))
	if err := tlsConn.Handshake(); err != nil {
		ignoreErr(tlsConn.Close())
		return
	}
	reader := bufio.NewReaderSize(tlsConn, 64*1024)
	msg, err := readWire(reader)
	if err != nil {
		ignoreErr(tlsConn.Close())
		return
	}
	switch msg.Kind {
	case MessageEnroll:
		cp.handleEnroll(tlsConn, reader, msg)
	case MessageHello:
		cp.handleHello(tlsConn, reader, msg)
	default:
		ignoreErr(tlsConn.Close())
	}
}

func (cp *ControlPlane) handleEnroll(conn *tls.Conn, reader *bufio.Reader, msg WireMessage) {
	defer func() { ignoreErr(conn.Close()) }()
	sum := sha256.Sum256([]byte(strings.TrimSpace(msg.Token)))
	key, err := cp.st.ConsumeNodeEnrollmentKey(context.Background(), hex.EncodeToString(sum[:]), time.Now().UTC())
	if err != nil {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageEnrolled, OK: false, Error: "invalid or expired enrollment key"}))
		return
	}
	if !validNodeAddress(msg.Address) || msg.ProxyPort < 1 || msg.ProxyPort > 65535 {
		rejectEnrollment(conn)
		return
	}
	nodeID := store.NodeID(newID("nod"))
	name := strings.TrimSpace(msg.Name)
	if name == "" {
		name = strings.TrimSpace(msg.Hostname)
	}
	if name == "" {
		name = "node-" + strings.TrimPrefix(string(nodeID), "nod_")[:8]
	}
	if len(name) > 100 || len(msg.OS) > 32 || len(msg.Arch) > 32 || len(msg.AgentVersion) > 64 {
		rejectEnrollment(conn)
		return
	}
	now := time.Now().UTC()
	node := &store.Node{
		ID:           nodeID,
		Name:         name,
		Status:       store.NodeStatusOffline,
		Address:      strings.TrimSpace(msg.Address),
		ProxyPort:    msg.ProxyPort,
		AgentVersion: msg.AgentVersion,
		OS:           msg.OS,
		Arch:         msg.Arch,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := cp.st.CreateNode(context.Background(), node); err != nil {
		ignoreErr(cp.st.DeleteNodeEnrollmentKey(context.Background(), key.ID))
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageEnrolled, OK: false, Error: "create node failed"}))
		return
	}
	certPEM, keyPEM, err := cp.ca.SignClientCert(nodeID)
	if err != nil {
		ignoreErr(cp.st.DeleteNode(context.Background(), nodeID))
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageEnrolled, OK: false, Error: "issue node credential failed"}))
		return
	}
	if err := writeWire(conn, WireMessage{
		Kind:       MessageEnrolled,
		OK:         true,
		NodeID:     nodeID,
		ClientCert: string(certPEM),
		ClientKey:  string(keyPEM),
	}); err != nil {
		ignoreErr(cp.st.DeleteNode(context.Background(), nodeID))
		return
	}
	cp.logf("enrolled node %s (%s)", nodeID, name)
}

func rejectEnrollment(conn *tls.Conn) {
	ignoreErr(writeWire(conn, WireMessage{Kind: MessageEnrolled, OK: false, Error: "invalid node enrollment data"}))
}

func validNodeAddress(raw string) bool {
	address := strings.TrimSpace(raw)
	if address == "" || len(address) > 255 {
		return false
	}
	if net.ParseIP(address) != nil {
		return true
	}
	if strings.ContainsAny(address, " /\\:\t\r\n") {
		return false
	}
	for i := 0; i < len(address); i++ {
		c := address[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func (cp *ControlPlane) handleHello(conn *tls.Conn, reader *bufio.Reader, msg WireMessage) {
	state := conn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageHelloAck, OK: false, Error: "client certificate required"}))
		ignoreErr(conn.Close())
		return
	}
	peerNode := store.NodeID(state.PeerCertificates[0].Subject.CommonName)
	if peerNode == "" || peerNode != msg.NodeID {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageHelloAck, OK: false, Error: "node identity mismatch"}))
		ignoreErr(conn.Close())
		return
	}
	node, err := cp.st.GetNode(context.Background(), peerNode)
	if err != nil || node.IsLocal {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageHelloAck, OK: false, Error: "node not registered"}))
		ignoreErr(conn.Close())
		return
	}
	if !validNodeAddress(msg.Address) || msg.ProxyPort < 1 || msg.ProxyPort > 65535 {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageHelloAck, OK: false, Error: "invalid node address"}))
		ignoreErr(conn.Close())
		return
	}
	if len(msg.OS) > 32 || len(msg.Arch) > 32 || len(msg.AgentVersion) > 64 {
		ignoreErr(writeWire(conn, WireMessage{Kind: MessageHelloAck, OK: false, Error: "invalid node metadata"}))
		ignoreErr(conn.Close())
		return
	}
	now := time.Now().UTC()
	ignoreErr(conn.SetDeadline(time.Time{}))
	sess := newSession(peerNode, conn)
	sess.reader = reader
	if err := sess.send(WireMessage{Kind: MessageHelloAck, OK: true, NodeID: peerNode}); err != nil {
		ignoreErr(conn.Close())
		return
	}
	cp.hub.Register(sess, SessionInfo{
		Address:      strings.TrimSpace(msg.Address),
		ProxyPort:    msg.ProxyPort,
		AgentVersion: msg.AgentVersion,
		OS:           msg.OS,
		Arch:         msg.Arch,
		LastSeen:     now,
	})
	cp.logf("node %s connected at %s:%d", node.ID, msg.Address, msg.ProxyPort)
}

func writeWire(conn net.Conn, msg WireMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = conn.Write(append(raw, '\n'))
	return err
}

func newID(prefix string) string {
	b := make([]byte, 8)
	ignoreRead(rand.Read(b))
	return prefix + "_" + hex.EncodeToString(b)
}

func DecodeEnrollmentKey(key string) (string, []byte, string, error) {
	return decodeEnrollmentKey(key)
}

func LoadAgentRootCAs(caPEM []byte) (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("invalid CA certificate")
	}
	return pool, nil
}

func EnsureCAForClient(caPEM []byte) error {
	_, err := LoadAgentRootCAs(caPEM)
	return err
}

func HostFromEndpoint(endpoint string) string {
	raw := strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://")
	raw = strings.TrimSuffix(raw, "/")
	host, _, err := net.SplitHostPort(raw)
	if err == nil {
		return host
	}
	return raw
}

func EnvOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
