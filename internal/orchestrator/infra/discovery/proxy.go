package discovery

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"
)

// proxyDialTimeout bounds each connection that the proxy opens to a target.
const proxyDialTimeout = 10 * time.Second

// FilterProxy is a forward HTTP proxy on loopback that only lets connections
// reach hosts whose every address passes the allow check. It handles plain
// HTTP requests and CONNECT tunnels (HTTPS and WebSocket), dials only the
// addresses it checked, and records each host it permitted. Chromium sends
// all of its traffic through it, so it is the enforcement point of the
// private-address rule.
//
// A refused CONNECT gets 403, or 502 when the host does not resolve. A
// refused plain HTTP request gets its connection aborted without a response,
// so that the browser reports a network error instead of rendering a proxy
// page as the site.
type FilterProxy struct {
	// guard checks hosts and returns the addresses to dial.
	guard *requestGuard

	// hosts holds the hosts that were permitted.
	hosts *hostSet

	// listener accepts the connections of the browser.
	listener net.Listener

	// server serves the proxy requests.
	server *http.Server

	// transport forwards plain HTTP requests.
	transport *http.Transport

	// forward relays plain HTTP requests through transport.
	forward *httputil.ReverseProxy

	// served is closed when the serve loop returns.
	served chan struct{}

	// mu guards closed and tunnels.
	mu sync.Mutex

	// closed is set by Close; no handler starts after it.
	closed bool

	// tunnels holds the connections of open CONNECT tunnels.
	tunnels map[net.Conn]struct{}

	// handlers counts the running handlers.
	handlers sync.WaitGroup
}

// StartFilterProxy starts a filter proxy on 127.0.0.1 with a random port. A
// host is permitted only when resolve returns at least one address and allow
// accepts all of them. Call Close to stop it.
func StartFilterProxy(
	allow func(netip.Addr) bool,
	resolve func(ctx context.Context, host string) ([]netip.Addr, error),
) (*FilterProxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}

	p := &FilterProxy{
		guard:    newRequestGuard(allow, resolve),
		hosts:    &hostSet{seen: make(map[string]struct{})},
		listener: listener,
		served:   make(chan struct{}),
		tunnels:  make(map[net.Conn]struct{}),
	}

	p.transport = &http.Transport{
		// Never chain to a proxy taken from the environment.
		Proxy:              nil,
		DialContext:        p.dialChecked,
		DisableCompression: true,
		IdleConnTimeout:    30 * time.Second,
	}
	p.forward = &httputil.ReverseProxy{
		// The outgoing request keeps the absolute URL of the proxy request.
		Rewrite:      func(*httputil.ProxyRequest) {},
		Transport:    p.transport,
		ErrorHandler: abortRequest,
	}
	p.server = &http.Server{
		Handler:           p,
		ReadHeaderTimeout: proxyDialTimeout,
	}

	go func() {
		defer close(p.served)
		_ = p.server.Serve(listener)
	}()

	return p, nil
}

// Addr returns the host:port the proxy listens on.
func (p *FilterProxy) Addr() string {
	return p.listener.Addr().String()
}

// Hosts returns the hosts that the proxy permitted, sorted.
func (p *FilterProxy) Hosts() []string {
	return p.hosts.sorted()
}

// Close stops the proxy. It closes the listener, every client and upstream
// connection, and waits until every handler has returned.
func (p *FilterProxy) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	for conn := range p.tunnels {
		_ = conn.Close()
	}
	p.mu.Unlock()

	_ = p.server.Close()
	p.transport.CloseIdleConnections()
	p.handlers.Wait()
	p.transport.CloseIdleConnections()
	<-p.served
}

func (p *FilterProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.enter() {
		abortRequest(w, r, net.ErrClosed)
		return
	}
	defer p.handlers.Done()

	if r.Method == http.MethodConnect {
		p.serveConnect(w, r)
		return
	}

	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "only absolute http URLs are proxied", http.StatusBadRequest)
		return
	}

	host := r.URL.Hostname()
	if _, err := p.guard.check(r.Context(), host); err != nil {
		abortRequest(w, r, err)
		return
	}

	p.hosts.add(host)
	p.forward.ServeHTTP(w, r)
}

// serveConnect opens a tunnel to the checked address of the target of a
// CONNECT request, and relays bytes both ways until either side closes.
func (p *FilterProxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		http.Error(w, "CONNECT target must be host:port", http.StatusBadRequest)
		return
	}

	switch _, err := p.guard.check(r.Context(), host); {
	case errors.Is(err, errUnresolved):
		http.Error(w, "host could not be resolved", http.StatusBadGateway)
		return
	case err != nil:
		http.Error(w, "destination not allowed", http.StatusForbidden)
		return
	}

	p.hosts.add(host)

	upstream, err := p.dialChecked(r.Context(), "tcp", r.Host)
	if err != nil {
		http.Error(w, "could not reach host", http.StatusBadGateway)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "tunnels are not supported", http.StatusInternalServerError)
		return
	}

	client, buffered, err := hijacker.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}

	if !p.track(client, upstream) {
		return
	}
	defer p.untrack(client, upstream)

	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	// When either direction ends, both connections close, which ends the
	// other direction.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(upstream, buffered)
		_ = upstream.Close()
		_ = client.Close()
	}()

	_, _ = io.Copy(client, upstream)
	_ = upstream.Close()
	_ = client.Close()
	<-done
}

// dialChecked connects to address, a host:port pair, through the addresses
// that the guard checked for the host. It never dials an address that the
// guard did not return, so a DNS answer that changes after the check cannot
// redirect the connection.
func (p *FilterProxy) dialChecked(ctx context.Context, network, address string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, err
	}

	addrs, err := p.guard.check(ctx, host)
	if err != nil {
		return nil, err
	}

	dialer := &net.Dialer{Timeout: proxyDialTimeout}
	var lastErr error
	for _, addr := range addrs {
		conn, err := dialer.DialContext(ctx, network, netip.AddrPortFrom(addr, uint16(port)).String())
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}

	return nil, lastErr
}

// enter registers a running handler. It returns false once Close started.
func (p *FilterProxy) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return false
	}

	p.handlers.Add(1)

	return true
}

// track registers the connections of a tunnel so that Close can end it. It
// closes them and returns false when Close already started.
func (p *FilterProxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		for _, conn := range conns {
			_ = conn.Close()
		}

		return false
	}

	for _, conn := range conns {
		p.tunnels[conn] = struct{}{}
	}

	return true
}

// untrack removes the connections of a finished tunnel.
func (p *FilterProxy) untrack(conns ...net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, conn := range conns {
		delete(p.tunnels, conn)
	}
}

// abortRequest ends a plain HTTP proxy request without a response. The
// server recovers the http.ErrAbortHandler panic and closes the connection.
func abortRequest(http.ResponseWriter, *http.Request, error) {
	panic(http.ErrAbortHandler)
}

// hostSet is a set of hosts that is safe for concurrent use.
type hostSet struct {
	// mu guards seen.
	mu sync.Mutex

	// seen holds the recorded hosts.
	seen map[string]struct{}
}

// add records host.
func (s *hostSet) add(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seen[host] = struct{}{}
}

// sorted returns the recorded hosts in ascending order.
func (s *hostSet) sorted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	hosts := make([]string, 0, len(s.seen))
	for host := range s.seen {
		hosts = append(hosts, host)
	}

	slices.Sort(hosts)

	return hosts
}
