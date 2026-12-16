package router

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// NginxManager generates per-service vhosts into the project deploy dir and
// symlinks them into the nginx conf.d dir, then validates and reloads nginx.
type NginxManager struct {
	deployDir    string
	confDir      string
	publicSfx    string
	internalSfx  string
	mu           sync.Mutex
}

// NewNginxManager constructs a manager and ensures the shared map file exists.
func NewNginxManager(deployDir, confDir, publicSuffix, internalSuffix string) (*NginxManager, error) {
	n := &NginxManager{
		deployDir:   deployDir,
		confDir:     confDir,
		publicSfx:   publicSuffix,
		internalSfx: internalSuffix,
	}
	if err := os.MkdirAll(deployDir, 0o755); err != nil {
		return nil, err
	}
	if err := n.ensureMap(); err != nil {
		return nil, err
	}
	return n, nil
}

// ensureMap writes the shared $connection_upgrade map (required for WebSocket).
func (n *NginxManager) ensureMap() error {
	mapFile := filepath.Join(n.deployDir, "flotilla-maps.conf")
	content := "# Managed by Flotilla. Shared map for WebSocket upgrades.\n" +
		"map $http_upgrade $connection_upgrade { default upgrade; '' close; }\n"
	if err := os.WriteFile(mapFile, []byte(content), 0o644); err != nil {
		return err
	}
	return n.symlink(mapFile, "flotilla-maps.conf")
}

func (n *NginxManager) symlink(src, name string) error {
	dst := filepath.Join(n.confDir, name)
	_ = os.Remove(dst)
	if err := os.Symlink(src, dst); err != nil {
		return fmt.Errorf("symlink %s: %w", dst, err)
	}
	return nil
}

// serverName derives the nginx server_name for a public hostname per the
// native-hostname convention (first label + internal suffix); custom domains
// keep their full name.
func (n *NginxManager) serverName(hostname string) string {
	if strings.HasSuffix(hostname, "."+n.publicSfx) {
		label := strings.SplitN(hostname, ".", 2)[0]
		return label + "." + n.internalSfx
	}
	return hostname
}

func vhostFileName(serviceID string) string {
	return "flotilla-svc-" + serviceID + ".conf"
}

// UpdateService (re)writes the vhost for a service with the given upstream
// addresses (ip:port) and hostnames, then validates and reloads nginx.
// The upstream swap is atomic from nginx's perspective (reload is graceful).
func (n *NginxManager) UpdateService(serviceID string, hostnames []string, upstreams []string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(upstreams) == 0 || len(hostnames) == 0 {
		// Nothing to route; remove any existing vhost.
		return n.removeLocked(serviceID)
	}

	var b strings.Builder
	up := "flotilla_" + sanitize(serviceID)
	fmt.Fprintf(&b, "# Managed by Flotilla. Service %s. DO NOT EDIT.\n", serviceID)
	fmt.Fprintf(&b, "upstream %s {\n", up)
	for _, u := range upstreams {
		fmt.Fprintf(&b, "    server %s max_fails=2 fail_timeout=5s;\n", u)
	}
	b.WriteString("}\n\n")

	for _, h := range hostnames {
		sn := n.serverName(h)
		isCustom := !strings.HasSuffix(h, "."+n.publicSfx)
		b.WriteString("server {\n")
		b.WriteString("    listen 80;\n")
		fmt.Fprintf(&b, "    server_name %s;\n", sn)
		b.WriteString("    location / {\n")
		fmt.Fprintf(&b, "        proxy_pass http://%s;\n", up)
		if isCustom {
			b.WriteString("        proxy_set_header Host $host;\n")
		} else {
			b.WriteString("        proxy_set_header Host $http_x_original_host;\n")
		}
		b.WriteString("        proxy_set_header X-Real-IP $remote_addr;\n")
		b.WriteString("        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n")
		b.WriteString("        proxy_set_header X-Forwarded-Proto $http_x_forwarded_proto;\n")
		b.WriteString("        proxy_http_version 1.1;\n")
		b.WriteString("        proxy_set_header Upgrade $http_upgrade;\n")
		b.WriteString("        proxy_set_header Connection $connection_upgrade;\n")
		b.WriteString("        proxy_read_timeout 300s;\n")
		b.WriteString("    }\n")
		b.WriteString("}\n\n")
	}

	file := filepath.Join(n.deployDir, vhostFileName(serviceID))
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if err := n.symlink(file, vhostFileName(serviceID)); err != nil {
		return err
	}
	return n.testAndReload()
}

// RemoveService removes a service's vhost and reloads nginx.
func (n *NginxManager) RemoveService(serviceID string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.removeLocked(serviceID)
}

func (n *NginxManager) removeLocked(serviceID string) error {
	name := vhostFileName(serviceID)
	_ = os.Remove(filepath.Join(n.confDir, name))
	_ = os.Remove(filepath.Join(n.deployDir, name))
	return n.testAndReload()
}

func (n *NginxManager) testAndReload() error {
	if out, err := exec.Command("nginx", "-t").CombinedOutput(); err != nil {
		return fmt.Errorf("nginx -t failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("systemctl", "reload", "nginx").CombinedOutput(); err != nil {
		// Fallback to signal-based reload if systemctl is unavailable.
		if out2, err2 := exec.Command("nginx", "-s", "reload").CombinedOutput(); err2 != nil {
			return fmt.Errorf("nginx reload failed: %s / %s", strings.TrimSpace(string(out)), strings.TrimSpace(string(out2)))
		}
	}
	return nil
}

func sanitize(s string) string {
	return strings.NewReplacer("-", "_", ".", "_").Replace(s)
}
