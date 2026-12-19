package router

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/flotilla-paas/flotilla-core/internal/certmanager"
	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type tlsFiles struct {
	certFile string
	keyFile  string
}

const (
	tuningFileName            = "flotilla-http.conf"
	serverNamesHashBucketSize = 256
)

type NginxManager struct {
	deployDir     string
	confDir       string
	publicSfx     string
	internalSfx   string
	platform      bool
	mu            sync.Mutex
	challengeDir  string
	certs         map[string]tlsFiles
	localTLSCert  string
	localTLSKey   string
	systemDomain  string
	systemAPI     string
	systemConsole string
}

func NewNginxManager(deployDir, confDir, publicSuffix, internalSuffix string, platform bool) (*NginxManager, error) {
	absDeploy, err := filepath.Abs(deployDir)
	if err != nil {
		return nil, err
	}
	absConf, err := filepath.Abs(confDir)
	if err != nil {
		return nil, err
	}
	n := &NginxManager{
		deployDir:   absDeploy,
		confDir:     absConf,
		publicSfx:   publicSuffix,
		internalSfx: internalSuffix,
		platform:    platform,
		certs:       map[string]tlsFiles{},
	}
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absDeploy, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absConf, 0o755); err != nil {
		return nil, err
	}
	if err := n.ensureMap(); err != nil {
		return nil, err
	}
	if err := n.ensureTuning(); err != nil {
		return nil, err
	}
	return n, nil
}

func (n *NginxManager) ensureTuning() error {
	file := filepath.Join(n.deployDir, tuningFileName)
	link := filepath.Join(n.confDir, tuningFileName)
	if n.hostConfigHasHashBucketSize() {
		if err := removeIfExists(link); err != nil {
			return err
		}
		return removeIfExists(file)
	}
	content := fmt.Sprintf("# Managed by Flotilla. Keep long managed hostnames valid in nginx.\nserver_names_hash_bucket_size %d;\n", serverNamesHashBucketSize)
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		return err
	}
	return n.symlink(file, tuningFileName)
}

func (n *NginxManager) hostConfigHasHashBucketSize() bool {
	out, err := exec.Command("nginx", "-T").CombinedOutput()
	if err == nil {
		return configOutputSetsHashBucket(out)
	}
	return scanHostNginxConfigForHashBucketSize()
}

func configOutputSetsHashBucket(output []byte) bool {
	skip := false
	for _, raw := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "# configuration file ") {
			skip = filepath.Base(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(line, "# configuration file ")), ":")) == tuningFileName
			continue
		}
		if skip {
			continue
		}
		if lineStartsNginxDirective(line, "server_names_hash_bucket_size") {
			return true
		}
	}
	return false
}

func scanHostNginxConfigForHashBucketSize() bool {
	paths := []string{"/etc/nginx/nginx.conf"}
	if out, err := exec.Command("nginx", "-V").CombinedOutput(); err == nil {
		for _, field := range strings.Fields(string(out)) {
			if strings.HasPrefix(field, "--conf-path=") {
				confPath := strings.TrimPrefix(field, "--conf-path=")
				if confPath != "" {
					paths = append([]string{confPath}, paths...)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if scanNginxConfigFile(path, seen, map[string]bool{}) {
			return true
		}
	}
	return false
}

func scanNginxConfigFile(path string, seen map[string]bool, skip map[string]bool) bool {
	if skip[path] || filepath.Base(path) == tuningFileName || seen[path] {
		return false
	}
	seen[path] = true
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if lineStartsNginxDirective(line, "server_names_hash_bucket_size") {
			return true
		}
		if strings.HasPrefix(line, "include ") {
			pattern := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "include "), ";"))
			if pattern == "" {
				continue
			}
			if !filepath.IsAbs(pattern) {
				pattern = filepath.Join(filepath.Dir(path), pattern)
			}
			matches, err := filepath.Glob(pattern)
			if err != nil {
				continue
			}
			for _, match := range matches {
				if scanNginxConfigFile(match, seen, skip) {
					return true
				}
			}
		}
	}
	return false
}

func lineStartsNginxDirective(line, directive string) bool {
	if !strings.HasPrefix(line, directive) {
		return false
	}
	if len(line) == len(directive) {
		return true
	}
	next := line[len(directive)]
	return next == ' ' || next == '\t' || next == ';'
}

func (n *NginxManager) ensureMap() error {
	mapFile := filepath.Join(n.deployDir, "flotilla-maps.conf")
	content := "# Managed by Flotilla. Shared map for WebSocket upgrades.\n" +
		"map $http_upgrade $connection_upgrade { default upgrade; '' close; }\n"
	if err := os.WriteFile(mapFile, []byte(content), 0o644); err != nil {
		return err
	}
	return n.symlink(mapFile, "flotilla-maps.conf")
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (n *NginxManager) symlink(src, name string) error {
	dst := filepath.Join(n.confDir, name)
	if err := removeIfExists(dst); err != nil {
		return fmt.Errorf("remove %s: %w", dst, err)
	}
	if err := os.Symlink(src, dst); err != nil {
		return fmt.Errorf("symlink %s: %w", dst, err)
	}
	return nil
}

func (n *NginxManager) serverName(hostname string) string {
	if n.platform && strings.HasSuffix(hostname, "."+n.publicSfx) {
		sub := strings.TrimSuffix(hostname, "."+n.publicSfx)
		if sub != "" {
			return sub + "." + n.internalSfx
		}
	}
	return hostname
}

func vhostFileName(sid store.ServiceID) string {
	return "flotilla-svc-" + string(sid) + ".conf"
}

func (n *NginxManager) SetChallengeDir(dir string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.challengeDir = dir
}

func (n *NginxManager) SetCertificate(hostname, certFile, keyFile string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.certs == nil {
		n.certs = map[string]tlsFiles{}
	}
	if certFile == "" || keyFile == "" {
		delete(n.certs, strings.ToLower(hostname))
		return
	}
	n.certs[strings.ToLower(hostname)] = tlsFiles{certFile: certFile, keyFile: keyFile}
}

func (n *NginxManager) SetLocalTLS(certFile, keyFile string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.localTLSCert = certFile
	n.localTLSKey = keyFile
}

func (n *NginxManager) CertificateConfigured(hostname string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	_, ok := n.tlsFor(hostname)
	return ok
}

func (n *NginxManager) tlsFor(hostname string) (tlsFiles, bool) {
	h := strings.ToLower(hostname)
	if t, ok := n.certs[h]; ok {
		return t, true
	}
	if n.localTLSCert != "" && n.localTLSKey != "" && (strings.HasSuffix(h, ".test") || h == "test") {
		if _, _, err := certmanager.ValidateCertificateFiles(h, n.localTLSCert, n.localTLSKey); err == nil {
			return tlsFiles{certFile: n.localTLSCert, keyFile: n.localTLSKey}, true
		}
	}
	return tlsFiles{}, false
}

func (n *NginxManager) writeChallengeLocation(b *strings.Builder) {
	if n.challengeDir == "" {
		return
	}
	b.WriteString("    location ^~ /.well-known/acme-challenge/ {\n")
	fmt.Fprintf(b, "        root %s;\n", n.challengeDir)
	b.WriteString("        default_type text/plain;\n")
	b.WriteString("    }\n")
}

func (n *NginxManager) writeProxyHeaders(b *strings.Builder, hostHeader, protoHeader string, websocket bool) {
	fmt.Fprintf(b, "        proxy_set_header Host %s;\n", hostHeader)
	b.WriteString("        proxy_set_header X-Real-IP $remote_addr;\n")
	b.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
	fmt.Fprintf(b, "        proxy_set_header X-Forwarded-Proto %s;\n", protoHeader)
	if websocket {
		b.WriteString("        proxy_http_version 1.1;\n")
		b.WriteString("        proxy_set_header Upgrade $http_upgrade;\n")
		b.WriteString("        proxy_set_header Connection $connection_upgrade;\n")
	}
}

func (n *NginxManager) writeProxyLocation(b *strings.Builder, up, hostname string) {
	b.WriteString("    location / {\n")
	fmt.Fprintf(b, "        proxy_pass http://%s;\n", up)
	hostHeader := "$host"
	protoHeader := "$scheme"
	if n.platform {
		protoHeader = "$http_x_forwarded_proto"
		if strings.HasSuffix(hostname, "."+n.publicSfx) {
			hostHeader = "$http_x_original_host"
		}
	}
	n.writeProxyHeaders(b, hostHeader, protoHeader, true)
	b.WriteString("        proxy_read_timeout 300s;\n")
	b.WriteString("        proxy_send_timeout 300s;\n")
	b.WriteString("    }\n")
}

func (n *NginxManager) writeRedirectServer(b *strings.Builder, serverName string) {
	b.WriteString("server {\n")
	b.WriteString("    listen 80;\n")
	fmt.Fprintf(b, "    server_name %s;\n", serverName)
	n.writeChallengeLocation(b)
	b.WriteString("    location / {\n")
	b.WriteString("        return 301 https://$host$request_uri;\n")
	b.WriteString("    }\n")
	b.WriteString("}\n\n")
}

func (n *NginxManager) renderVhost(sid store.ServiceID, hostnames, upstreams []string) string {
	var b strings.Builder
	up := "flotilla_" + sanitize(string(sid))
	fmt.Fprintf(&b, "# Managed by Flotilla. Service %s. DO NOT EDIT.\n", sid)
	fmt.Fprintf(&b, "upstream %s {\n", up)
	for _, u := range upstreams {
		fmt.Fprintf(&b, "    server %s max_fails=2 fail_timeout=5s;\n", u)
	}
	b.WriteString("}\n\n")
	for _, h := range hostnames {
		sn := n.serverName(h)
		tlsCfg, hasTLS := n.tlsFor(h)
		if hasTLS {
			n.writeRedirectServer(&b, sn)
			b.WriteString("server {\n")
			b.WriteString("    listen 443 ssl;\n")
			fmt.Fprintf(&b, "    server_name %s;\n", sn)
			fmt.Fprintf(&b, "    ssl_certificate %s;\n", tlsCfg.certFile)
			fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", tlsCfg.keyFile)
			n.writeProxyLocation(&b, up, h)
			b.WriteString("}\n\n")
			continue
		}
		b.WriteString("server {\n")
		b.WriteString("    listen 80;\n")
		fmt.Fprintf(&b, "    server_name %s;\n", sn)
		n.writeChallengeLocation(&b)
		n.writeProxyLocation(&b, up, h)
		b.WriteString("}\n\n")
	}
	return b.String()
}

func (n *NginxManager) renderSystemVhosts(domain, apiUpstream, consoleUpstream string) string {
	domain = strings.TrimSpace(strings.ToLower(domain))
	apiHost := "api." + domain
	consoleHost := "console." + domain
	apiSN := n.serverName(apiHost)
	consoleSN := n.serverName(consoleHost)
	var b strings.Builder
	b.WriteString("# Managed by Flotilla. System routes. DO NOT EDIT.\n")
	b.WriteString("upstream flotilla_system_api {\n")
	fmt.Fprintf(&b, "    server %s max_fails=2 fail_timeout=5s;\n", apiUpstream)
	b.WriteString("}\n\n")
	b.WriteString("upstream flotilla_system_console {\n")
	fmt.Fprintf(&b, "    server %s max_fails=2 fail_timeout=5s;\n", consoleUpstream)
	b.WriteString("}\n\n")

	writeAPIServer := func(port string, tlsCfg *tlsFiles) {
		b.WriteString("server {\n")
		if port == "443" {
			b.WriteString("    listen 443 ssl;\n")
			fmt.Fprintf(&b, "    ssl_certificate %s;\n", tlsCfg.certFile)
			fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", tlsCfg.keyFile)
		} else {
			b.WriteString("    listen 80;\n")
		}
		fmt.Fprintf(&b, "    server_name %s;\n", apiSN)
		b.WriteString("    proxy_read_timeout 300s;\n")
		b.WriteString("    proxy_send_timeout 300s;\n")
		if port == "80" {
			n.writeChallengeLocation(&b)
		}
		b.WriteString("    location = /login {\n")
		b.WriteString("        proxy_pass http://flotilla_system_api;\n")
		n.writeProxyHeaders(&b, "$host", "$scheme", false)
		b.WriteString("    }\n")
		b.WriteString("    location / {\n")
		b.WriteString("        proxy_pass http://flotilla_system_api;\n")
		n.writeProxyHeaders(&b, "$host", "$scheme", true)
		b.WriteString("    }\n")
		b.WriteString("}\n\n")
	}
	writeConsoleServer := func(port string, tlsCfg *tlsFiles) {
		b.WriteString("server {\n")
		if port == "443" {
			b.WriteString("    listen 443 ssl;\n")
			fmt.Fprintf(&b, "    ssl_certificate %s;\n", tlsCfg.certFile)
			fmt.Fprintf(&b, "    ssl_certificate_key %s;\n", tlsCfg.keyFile)
		} else {
			b.WriteString("    listen 80;\n")
		}
		fmt.Fprintf(&b, "    server_name %s;\n", consoleSN)
		b.WriteString("    proxy_read_timeout 300s;\n")
		b.WriteString("    proxy_send_timeout 300s;\n")
		if port == "80" {
			n.writeChallengeLocation(&b)
		}
		b.WriteString("    location = /_flotilla_console_auth {\n")
		b.WriteString("        internal;\n")
		b.WriteString("        proxy_pass http://flotilla_system_api/auth/console/verify;\n")
		b.WriteString("        proxy_pass_request_body off;\n")
		b.WriteString("        proxy_set_header Content-Length \"\";\n")
		b.WriteString("        proxy_set_header X-Original-URI $request_uri;\n")
		b.WriteString("    }\n")
		b.WriteString("    location = /auth/console/complete {\n")
		b.WriteString("        proxy_pass http://flotilla_system_api;\n")
		n.writeProxyHeaders(&b, "$host", "$scheme", false)
		b.WriteString("    }\n")
		b.WriteString("    location = /auth/console/verify {\n")
		b.WriteString("        proxy_pass http://flotilla_system_api;\n")
		n.writeProxyHeaders(&b, "$host", "$scheme", false)
		b.WriteString("    }\n")
		b.WriteString("    location / {\n")
		b.WriteString("        auth_request /_flotilla_console_auth;\n")
		b.WriteString("        error_page 401 403 = @console_unauthorized;\n")
		b.WriteString("        proxy_pass http://flotilla_system_console;\n")
		n.writeProxyHeaders(&b, "$host", "$scheme", true)
		b.WriteString("    }\n")
		b.WriteString("    location @console_unauthorized {\n")
		b.WriteString("        return 444;\n")
		b.WriteString("    }\n")
		b.WriteString("}\n\n")
	}

	for _, pair := range []struct {
		host  string
		write func(string, *tlsFiles)
	}{
		{apiHost, writeAPIServer},
		{consoleHost, writeConsoleServer},
	} {
		if tlsCfg, ok := n.tlsFor(pair.host); ok {
			sn := apiSN
			if pair.host != apiHost {
				sn = consoleSN
			}
			n.writeRedirectServer(&b, sn)
			pair.write("443", &tlsCfg)
		} else {
			pair.write("80", nil)
		}
	}
	return b.String()
}

func (n *NginxManager) RenderSystemVhosts(domain, apiUpstream, consoleUpstream string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.renderSystemVhosts(domain, apiUpstream, consoleUpstream)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		if rmErr := os.Remove(tmp); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("%w (cleanup: %v)", err, rmErr)
		}
		return err
	}
	return nil
}

func (n *NginxManager) validateCandidate(path string) error {
	unlock := certmanager.ReadLockCertificateFiles()
	defer unlock()
	wrapper := filepath.Join(n.deployDir, "flotilla-nginx-test.conf")
	mapFile := filepath.Join(n.deployDir, "flotilla-maps.conf")
	content := fmt.Sprintf("events {}\nhttp {\n server_names_hash_bucket_size %d;\n include %q;\n include %q;\n}\n", serverNamesHashBucketSize, mapFile, path)
	if err := os.WriteFile(wrapper, []byte(content), 0o644); err != nil {
		return err
	}
	out, err := exec.Command("nginx", "-t", "-c", wrapper).CombinedOutput()
	if rmErr := os.Remove(wrapper); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		if err != nil {
			return fmt.Errorf("nginx -t failed: %s (cleanup: %v)", strings.TrimSpace(string(out)), rmErr)
		}
		return fmt.Errorf("cleanup nginx test config: %w", rmErr)
	}
	if err != nil {
		return fmt.Errorf("nginx -t failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (n *NginxManager) restoreFile(path string, old []byte, hadOld bool, name string) error {
	if hadOld {
		if err := writeFileAtomic(path, old); err != nil {
			return err
		}
		return n.symlink(path, name)
	}
	if err := removeIfExists(filepath.Join(n.confDir, name)); err != nil {
		return err
	}
	return removeIfExists(path)
}

func (n *NginxManager) updateManagedLocked(name string, content []byte) error {
	file := filepath.Join(n.deployDir, name)
	candidate := file + ".candidate"
	if err := os.WriteFile(candidate, content, 0o644); err != nil {
		return err
	}
	if err := n.validateCandidate(candidate); err != nil {
		if rmErr := os.Remove(candidate); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("%w (cleanup: %v)", err, rmErr)
		}
		return err
	}
	if err := removeIfExists(candidate); err != nil {
		return err
	}
	old, readErr := os.ReadFile(file)
	hadOld := readErr == nil
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	if err := writeFileAtomic(file, content); err != nil {
		return err
	}
	if err := n.symlink(file, name); err != nil {
		restoreErr := n.restoreFile(file, old, hadOld, name)
		if restoreErr != nil {
			return fmt.Errorf("%w (restore: %v)", err, restoreErr)
		}
		return err
	}
	if err := n.testAndReload(); err != nil {
		restoreErr := n.restoreFile(file, old, hadOld, name)
		if restoreErr != nil {
			return fmt.Errorf("%w (restore: %v)", err, restoreErr)
		}
		if reloadErr := n.testAndReload(); reloadErr != nil {
			return fmt.Errorf("%w (restore reload: %v)", err, reloadErr)
		}
		return err
	}
	return nil
}

func (n *NginxManager) UpdateService(sid store.ServiceID, hostnames []string, upstreams []string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(upstreams) == 0 || len(hostnames) == 0 {
		return n.removeLocked(sid)
	}
	return n.updateManagedLocked(vhostFileName(sid), []byte(n.renderVhost(sid, hostnames, upstreams)))
}

func (n *NginxManager) UpdateSystemRoutes(domain, apiUpstream, consoleUpstream string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if strings.TrimSpace(domain) == "" || strings.TrimSpace(apiUpstream) == "" || strings.TrimSpace(consoleUpstream) == "" {
		return errors.New("system route configuration is incomplete")
	}
	n.systemDomain = strings.TrimSpace(strings.ToLower(domain))
	n.systemAPI = strings.TrimSpace(apiUpstream)
	n.systemConsole = strings.TrimSpace(consoleUpstream)
	return n.updateManagedLocked("flotilla-system.conf", []byte(n.renderSystemVhosts(n.systemDomain, n.systemAPI, n.systemConsole)))
}

func (n *NginxManager) RefreshSystemRoutes() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.systemDomain == "" || n.systemAPI == "" || n.systemConsole == "" {
		return nil
	}
	return n.updateManagedLocked("flotilla-system.conf", []byte(n.renderSystemVhosts(n.systemDomain, n.systemAPI, n.systemConsole)))
}

func (n *NginxManager) RemoveService(sid store.ServiceID) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.removeLocked(sid)
}

func (n *NginxManager) removeLocked(sid store.ServiceID) error {
	name := vhostFileName(sid)
	file := filepath.Join(n.deployDir, name)
	old, readErr := os.ReadFile(file)
	hadOld := readErr == nil
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	link := filepath.Join(n.confDir, name)
	_, linkErr := os.Lstat(link)
	if linkErr != nil && !errors.Is(linkErr, os.ErrNotExist) {
		return linkErr
	}
	if !hadOld && linkErr != nil {
		return nil
	}
	if linkErr == nil {
		if err := removeIfExists(link); err != nil {
			return err
		}
	}
	if err := removeIfExists(file); err != nil {
		return err
	}
	if err := n.testAndReload(); err != nil {
		restoreErr := n.restoreFile(file, old, hadOld, name)
		if restoreErr != nil {
			return fmt.Errorf("%w (restore: %v)", err, restoreErr)
		}
		if reloadErr := n.testAndReload(); reloadErr != nil {
			return fmt.Errorf("%w (restore reload: %v)", err, reloadErr)
		}
		return err
	}
	return nil
}

func (n *NginxManager) testAndReload() error {
	unlock := certmanager.ReadLockCertificateFiles()
	defer unlock()
	if out, err := exec.Command("nginx", "-t").CombinedOutput(); err != nil {
		return fmt.Errorf("nginx -t failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("systemctl", "reload", "nginx").CombinedOutput(); err != nil {
		if out2, err2 := exec.Command("nginx", "-s", "reload").CombinedOutput(); err2 != nil {
			return fmt.Errorf("nginx reload failed: %s / %s", strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
		}
	}
	return nil
}

func sanitize(s string) string {
	return strings.NewReplacer("-", "_", ".", "_").Replace(s)
}
