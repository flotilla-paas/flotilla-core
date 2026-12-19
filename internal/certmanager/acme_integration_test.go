package certmanager

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const pebbleTestImage = "ghcr.io/letsencrypt/pebble@sha256:0c81f05db371f436c97fb894bd6d2ab8fc9c8e2ce40f8bef8a8e15941bcd75ef"

func ignoreError(error) {}

func ignoreWrite(_ int, err error) { ignoreError(err) }

func writeTestCert(t *testing.T, dir, name string, certPEM, keyPEM []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".crt"), certPEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".key"), keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}

func testCAAndServerCert(t *testing.T, dir string) (*x509.CertPool, []byte, []byte) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ca key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Pebble Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("append ca cert")
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate server key: %v", err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, caCert, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	serverKeyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		t.Fatalf("marshal server key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: serverKeyDER})
	writeTestCert(t, dir, "localhost", certPEM, keyPEM)
	return pool, certPEM, keyPEM
}

func dnsResponse(query []byte) []byte {
	if len(query) < 12 {
		return nil
	}
	pos := 12
	for pos < len(query) && query[pos] != 0 {
		pos += int(query[pos]) + 1
	}
	if pos+5 > len(query) {
		return nil
	}
	qtype := int(query[pos+1])<<8 | int(query[pos+2])
	qend := pos + 5
	resp := make([]byte, 12, 128)
	copy(resp[0:2], query[0:2])
	resp[2] = 0x81
	resp[3] = 0x80
	resp[5] = 1
	resp = append(resp, query[12:qend]...)
	if qtype == 1 {
		resp[7] = 1
		resp = append(resp, 0xc0, 0x0c, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 127, 0, 0, 1)
	}
	return resp
}

func startTestDNS(t *testing.T) (string, func()) {
	t.Helper()
	var udpConn *net.UDPConn
	var tcpListener net.Listener
	var addr string
	for i := 0; i < 20; i++ {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatalf("listen udp dns: %v", err)
		}
		candidate := conn.LocalAddr().String()
		listener, err := net.Listen("tcp", candidate)
		if err != nil {
			ignoreError(conn.Close())
			continue
		}
		udpConn = conn
		tcpListener = listener
		addr = candidate
		break
	}
	if udpConn == nil || tcpListener == nil {
		t.Fatal("could not bind udp and tcp dns listeners on the same port")
	}
	stop := make(chan struct{})
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := udpConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if resp := dnsResponse(buf[:n]); resp != nil {
				ignoreWrite(udpConn.WriteToUDP(resp, from))
			}
		}
	}()
	go func() {
		for {
			conn, err := tcpListener.Accept()
			if err != nil {
				select {
				case <-stop:
					return
				default:
					return
				}
			}
			go func(c net.Conn) {
				defer func() { ignoreError(c.Close()) }()
				lenBuf := make([]byte, 2)
				if _, err := io.ReadFull(c, lenBuf); err != nil {
					return
				}
				length := int(lenBuf[0])<<8 | int(lenBuf[1])
				if length == 0 || length > 4096 {
					return
				}
				query := make([]byte, length)
				if _, err := io.ReadFull(c, query); err != nil {
					return
				}
				resp := dnsResponse(query)
				if resp == nil {
					return
				}
				out := append([]byte{byte(len(resp) >> 8), byte(len(resp))}, resp...)
				ignoreWrite(c.Write(out))
			}(conn)
		}
	}()
	return addr, func() {
		close(stop)
		ignoreError(udpConn.Close())
		ignoreError(tcpListener.Close())
	}
}

func TestPebbleACMEHTTP01Integration(t *testing.T) {
	if os.Getenv("FLOTILLA_DOCKER_TESTS") != "1" {
		t.Skip("set FLOTILLA_DOCKER_TESTS=1 to run Docker integration tests")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker is required: %v", err)
	}
	dir := t.TempDir()
	pool, _, _ := testCAAndServerCert(t, dir)
	oldTransport := http.DefaultTransport
	http.DefaultTransport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}
	defer func() { http.DefaultTransport = oldTransport }()

	host := "acme.flotilla.test"
	blockedHost := "blocked.flotilla.test"
	dnsAddr, stopDNS := startTestDNS(t)
	defer stopDNS()

	challengeDir := filepath.Join(dir, "challenges")
	if err := os.MkdirAll(challengeDir, 0o755); err != nil {
		t.Fatalf("mkdir challenges: %v", err)
	}
	listener, err := net.Listen("tcp", ":5002")
	if err != nil {
		t.Fatalf("listen :5002: %v", err)
	}
	server := &http.Server{Handler: http.FileServer(http.Dir(challengeDir)), ReadHeaderTimeout: 5 * time.Second}
	go func() { ignoreError(server.Serve(listener)) }()
	defer func() { ignoreError(server.Close()) }()

	config := `{"pebble":{"listenAddress":"0.0.0.0:14000","managementListenAddress":"0.0.0.0:15000","certificate":"/pebble/localhost.crt","privateKey":"/pebble/localhost.key","httpPort":5002,"tlsPort":5001,"externalAccountBindingRequired":false,"domainBlocklist":["blocked.flotilla.test"],"retryAfter":{"authz":1,"order":1},"keyAlgorithm":"ecdsa","profiles":{"default":{"description":"test","validityPeriod":3600}}}}`
	if err := os.WriteFile(filepath.Join(dir, "pebble.json"), []byte(config), 0o600); err != nil {
		t.Fatalf("write pebble config: %v", err)
	}
	name := fmt.Sprintf("flotilla-pebble-%d", time.Now().UnixNano())
	cmd := exec.Command("docker", "run", "-d", "--rm", "--name", name, "--network", "host", "-e", "PEBBLE_VA_NOSLEEP=1", "-v", dir+":/pebble:ro", pebbleTestImage, "-config", "/pebble/pebble.json", "-dnsserver", dnsAddr)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("start pebble: %v: %s", err, string(out))
	}
	defer func() { ignoreError(exec.Command("docker", "rm", "-f", name).Run()) }()

	client := &http.Client{Timeout: 2 * time.Second}
	ready := false
	for i := 0; i < 60; i++ {
		resp, err := client.Get("https://localhost:14000/dir")
		if err == nil {
			ignoreError(resp.Body.Close())
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !ready {
		logs, logsErr := exec.Command("docker", "logs", name).CombinedOutput()
		ignoreError(logsErr)
		t.Fatalf("pebble did not become ready: %s", string(logs))
	}

	mgr, err := New(Config{Dir: filepath.Join(dir, "certs"), ChallengeDir: challengeDir, Email: "ops@example.com", DirectoryURL: "https://localhost:14000/dir"})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	issued, err := mgr.Obtain(ctx, host)
	if err != nil {
		t.Fatalf("obtain from pebble: %v", err)
	}
	if issued.NotAfter.Before(time.Now()) || !mgr.RenewalDue(issued.NotAfter) {
		t.Fatalf("unexpected certificate validity: %+v", issued)
	}
	if _, err := mgr.Load(host); err != nil {
		t.Fatalf("load issued cert: %v", err)
	}
	if _, err := mgr.Obtain(ctx, blockedHost); err == nil {
		t.Fatal("expected blocked host issuance failure")
	}
	if err := exec.Command("docker", "rm", "-f", name).Run(); err != nil {
		t.Fatalf("stop pebble: %v", err)
	}
	if _, err := mgr.Obtain(ctx, "offline.flotilla.test"); err == nil {
		t.Fatal("expected issuance failure with pebble stopped")
	}
	if _, err := mgr.Load(host); err != nil {
		t.Fatalf("existing certificate lost after failed renewal: %v", err)
	}
}
