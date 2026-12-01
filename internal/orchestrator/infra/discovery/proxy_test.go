package discovery_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/infra/discovery"
)

// permittedHost is a name that only the test resolver knows. A request that
// reaches the target proves that the proxy dialed the address it checked.
const permittedHost = "permitted.test"

// ioTimeout bounds every raw read and write of the proxy tests.
const ioTimeout = 5 * time.Second

func TestFilterProxy_Connect_WithPrivateTarget_Refuses(t *testing.T) {
	// Arrange
	target, conns, _ := startCountingServer(t)
	proxy := arrangeFilterProxyTest(t, discovery.PublicAddress, resolveToLoopback)

	// Act
	_, _, status := sendConnect(t, proxy.Addr(), target.Listener.Addr().String())

	// Assert
	if status != http.StatusForbidden {
		t.Errorf("CONNECT status = %d, want %d", status, http.StatusForbidden)
	}

	if n := conns.Load(); n != 0 {
		t.Errorf("target accepted %d connections, want 0", n)
	}

	if hosts := proxy.Hosts(); len(hosts) != 0 {
		t.Errorf("Hosts() = %v, want none", hosts)
	}
}

func TestFilterProxy_Connect_WithUnresolvableHost_Refuses(t *testing.T) {
	// Arrange
	failing := func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("no such host")
	}
	proxy := arrangeFilterProxyTest(t, allowAll, failing)

	// Act
	_, _, status := sendConnect(t, proxy.Addr(), "unresolvable.test:443")

	// Assert
	if status != http.StatusBadGateway {
		t.Errorf("CONNECT status = %d, want %d", status, http.StatusBadGateway)
	}

	if hosts := proxy.Hosts(); len(hosts) != 0 {
		t.Errorf("Hosts() = %v, want none", hosts)
	}
}

func TestFilterProxy_Connect_WithPermittedHost_TunnelsToCheckedIP(t *testing.T) {
	// Arrange
	target, conns, _ := startCountingServer(t)
	proxy := arrangeFilterProxyTest(t, onlyLoopbackV4, resolveToLoopback)
	targetAddr := net.JoinHostPort(permittedHost, serverPort(t, target))

	// Act
	conn, reader, status := sendConnect(t, proxy.Addr(), targetAddr)
	if status != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want %d", status, http.StatusOK)
	}

	_, err := fmt.Fprintf(conn, "GET /tunnel HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", targetAddr)
	if err != nil {
		t.Fatalf("failed to write through the tunnel: %v", err)
	}

	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("failed to read the response through the tunnel: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// Assert
	if resp.StatusCode != http.StatusOK {
		t.Errorf("tunneled status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	if n := conns.Load(); n != 1 {
		t.Errorf("target accepted %d connections, want 1", n)
	}

	if hosts := proxy.Hosts(); !slices.Equal(hosts, []string{permittedHost}) {
		t.Errorf("Hosts() = %v, want [%s]", hosts, permittedHost)
	}
}

func TestFilterProxy_ServeHTTP_WithPrivateTarget_Refuses(t *testing.T) {
	// Arrange
	target, conns, hits := startCountingServer(t)
	proxy := arrangeFilterProxyTest(t, discovery.PublicAddress, resolveToLoopback)
	client := proxiedClient(t, proxy)

	// Act
	resp, err := client.Get(target.URL + "/private")
	if err == nil {
		_ = resp.Body.Close()
	}

	// Assert
	if err == nil {
		t.Errorf("GET through the proxy = %d, want the connection to be aborted", resp.StatusCode)
	}

	if n := conns.Load(); n != 0 {
		t.Errorf("target accepted %d connections, want 0", n)
	}

	if n := hits.Load(); n != 0 {
		t.Errorf("target received %d requests, want 0", n)
	}
}

func TestFilterProxy_ServeHTTP_WithPermittedHost_RecordsHostAndDialsCheckedIP(t *testing.T) {
	// Arrange
	target, _, hits := startCountingServer(t)
	proxy := arrangeFilterProxyTest(t, onlyLoopbackV4, resolveToLoopback)
	client := proxiedClient(t, proxy)
	link := fmt.Sprintf("http://%s/plain", net.JoinHostPort(permittedHost, serverPort(t, target)))

	// Act
	resp, err := client.Get(link)
	if err != nil {
		t.Fatalf("GET through the proxy failed: %v", err)
	}
	_ = resp.Body.Close()

	// Assert
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	if n := hits.Load(); n != 1 {
		t.Errorf("target received %d requests, want 1", n)
	}

	if hosts := proxy.Hosts(); !slices.Equal(hosts, []string{permittedHost}) {
		t.Errorf("Hosts() = %v, want [%s]", hosts, permittedHost)
	}
}

func TestFilterProxy_Close_WithOpenTunnel_ClosesTunnel(t *testing.T) {
	// Arrange
	target, _, _ := startCountingServer(t)
	proxy := arrangeFilterProxyTest(t, onlyLoopbackV4, resolveToLoopback)
	targetAddr := net.JoinHostPort(permittedHost, serverPort(t, target))

	conn, reader, status := sendConnect(t, proxy.Addr(), targetAddr)
	if status != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want %d", status, http.StatusOK)
	}

	// Act
	proxy.Close()

	// Assert
	if err := conn.SetReadDeadline(time.Now().Add(ioTimeout)); err != nil {
		t.Fatalf("failed to set the read deadline: %v", err)
	}

	_, err := reader.ReadByte()

	var netErr net.Error
	if err == nil || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Errorf("tunnel still open after Close(): read error = %v", err)
	}

	if c, err := net.DialTimeout("tcp", proxy.Addr(), ioTimeout); err == nil {
		_ = c.Close()
		t.Errorf("proxy still accepts connections after Close()")
	}
}

// allowAll permits every address.
func allowAll(netip.Addr) bool {
	return true
}

// onlyLoopbackV4 permits 127.0.0.1 only.
func onlyLoopbackV4(addr netip.Addr) bool {
	return addr == netip.MustParseAddr("127.0.0.1")
}

// arrangeFilterProxyTest starts a filter proxy and closes it when the test
// ends.
func arrangeFilterProxyTest(
	t *testing.T,
	allow func(netip.Addr) bool,
	resolve func(ctx context.Context, host string) ([]netip.Addr, error),
) *discovery.FilterProxy {
	t.Helper()

	proxy, err := discovery.StartFilterProxy(allow, resolve)
	if err != nil {
		t.Fatalf("failed to start the filter proxy: %v", err)
	}
	t.Cleanup(proxy.Close)

	return proxy
}

// proxiedClient returns an HTTP client that sends every request through the
// proxy.
func proxiedClient(t *testing.T, proxy *discovery.FilterProxy) *http.Client {
	t.Helper()

	proxyURL := &url.URL{Scheme: "http", Host: proxy.Addr()}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)

	return &http.Client{Transport: transport, Timeout: ioTimeout}
}

// countingListener counts the connections that its listener accepts.
type countingListener struct {
	net.Listener

	// accepted is the number of accepted connections.
	accepted *atomic.Int64
}

func (l countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		l.accepted.Add(1)
	}

	return conn, err
}

// startCountingServer starts a server that answers 200 to every request. It
// returns the number of connections it accepted and of requests it served.
func startCountingServer(t *testing.T) (*httptest.Server, *atomic.Int64, *atomic.Int64) {
	t.Helper()

	conns := &atomic.Int64{}
	hits := &atomic.Int64{}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	srv.Listener = countingListener{Listener: srv.Listener, accepted: conns}
	srv.Start()
	t.Cleanup(srv.Close)

	return srv, conns, hits
}

// sendConnect opens a connection to the proxy and asks it for a tunnel to
// target. It returns the connection, a reader positioned after the response
// head, and the response status.
func sendConnect(t *testing.T, proxyAddr, target string) (net.Conn, *bufio.Reader, int) {
	t.Helper()

	conn, err := net.DialTimeout("tcp", proxyAddr, ioTimeout)
	if err != nil {
		t.Fatalf("failed to dial the proxy: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if err := conn.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
		t.Fatalf("failed to set the deadline: %v", err)
	}

	if _, err := fmt.Fprintf(conn, "CONNECT %[1]s HTTP/1.1\r\nHost: %[1]s\r\n\r\n", target); err != nil {
		t.Fatalf("failed to send CONNECT: %v", err)
	}

	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("failed to read the CONNECT response: %v", err)
	}

	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatalf("failed to clear the deadline: %v", err)
	}

	return conn, reader, resp.StatusCode
}
