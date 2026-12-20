package fleet

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/store"
)

type proxyRoute struct {
	upstreams []string
	next      atomic.Uint64
}

type LocalProxy struct {
	mu       sync.RWMutex
	routes   map[string]*proxyRoute
	services map[store.ServiceID][]string
	listener net.Listener
	server   *http.Server
	logf     func(string, ...any)
}

func NewLocalProxy(listen string, logf func(string, ...any)) (*LocalProxy, error) {
	if listen == "" {
		listen = "0.0.0.0:18080"
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	p := &LocalProxy{
		routes:   map[string]*proxyRoute{},
		services: map[store.ServiceID][]string{},
		listener: ln,
		logf:     logf,
	}
	p.server = &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	return p, nil
}

func (p *LocalProxy) Port() int {
	if addr, ok := p.listener.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	return 0
}

func (p *LocalProxy) Start() {
	go func() {
		if err := p.server.Serve(p.listener); err != nil && err != http.ErrServerClosed {
			p.logf("agent proxy: %v", err)
		}
	}()
}

func (p *LocalProxy) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ignoreErr(p.server.Shutdown(ctx))
}

func (p *LocalProxy) UpdateService(sid store.ServiceID, hostnames []string, upstreams []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, host := range p.services[sid] {
		delete(p.routes, host)
	}
	hosts := make([]string, 0, len(hostnames))
	for _, h := range hostnames {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		hosts = append(hosts, h)
		if len(upstreams) > 0 {
			p.routes[h] = &proxyRoute{upstreams: append([]string{}, upstreams...)}
		}
	}
	p.services[sid] = hosts
	return nil
}

func (p *LocalProxy) RemoveService(sid store.ServiceID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, host := range p.services[sid] {
		delete(p.routes, host)
	}
	delete(p.services, sid)
	return nil
}

func (p *LocalProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(strings.TrimSpace(r.Host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	p.mu.RLock()
	route := p.routes[host]
	p.mu.RUnlock()
	if route == nil || len(route.upstreams) == 0 {
		http.Error(w, "service route unavailable", http.StatusBadGateway)
		return
	}
	upstream := route.upstreams[route.next.Add(1)%uint64(len(route.upstreams))]
	origHost := r.Host
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = upstream
			pr.Out.Host = origHost
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

func proxyListenPort(listen string) int {
	_, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return 0
	}
	return port
}
