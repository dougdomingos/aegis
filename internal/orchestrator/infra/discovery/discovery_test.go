package discovery_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/infra/discovery"
)

// testTimeout bounds each Chromium integration test.
const testTimeout = 60 * time.Second

// testIdleWindow shortens the idle window to keep the tests fast. It still
// leaves room for the script that the test page injects after 200ms.
const testIdleWindow = time.Second

func TestChromeDiscoverer_Discover_WithPageLoadingThirdPartyAssets_ReportsHosts(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, assetHits, _ := startAssetServer(t)
	site, _ := startSiteServer(t, serverPort(t, assets))
	siteURL := fmt.Sprintf("http://127.0.0.1:%s/", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  func(netip.Addr) bool { return true },
		URLsFor:    func(string) []string { return []string{siteURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	for _, want := range []string{"localhost", "127.0.0.1"} {
		if !slices.Contains(hosts, want) {
			t.Errorf("Discover() = %v, want it to contain %q", hosts, want)
		}
	}

	for _, path := range []string{"/style.css", "/late.js", "/inner.png"} {
		if !assetHits.has(path) {
			t.Errorf("asset server did not receive %s (got %v)", path, assetHits.paths())
		}
	}
}

func TestChromeDiscoverer_Discover_WithCrossSiteIframe_ReportsFrameHosts(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, assetHits, _ := startAssetServer(t)
	site, _ := startSiteServer(t, serverPort(t, assets))
	frameURL := fmt.Sprintf("http://127.0.0.1:%s/frame", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  func(netip.Addr) bool { return true },
		Resolver:   resolveToLoopback,
		URLsFor:    func(string) []string { return []string{frameURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	if !assetHits.has("/frame.png") {
		t.Fatalf("asset server did not receive /frame.png (got %v)", assetHits.paths())
	}

	if !slices.Contains(hosts, "asset.localhost") {
		t.Errorf("Discover() = %v, want it to contain the host requested by the cross-site iframe", hosts)
	}
}

func TestChromeDiscoverer_Discover_WithDefaultGuard_RefusesLoopback(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, _, _ := startAssetServer(t)
	site, siteHits := startSiteServer(t, serverPort(t, assets))
	siteURL := fmt.Sprintf("http://127.0.0.1:%s/", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		URLsFor:    func(string) []string { return []string{siteURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err == nil {
		t.Fatalf("Discover() = %v, want an error for a loopback site", hosts)
	}

	if !strings.Contains(err.Error(), "private address") {
		t.Errorf("Discover() error = %q, want it to mention %q", err, "private address")
	}

	if paths := siteHits.paths(); len(paths) != 0 {
		t.Errorf("site server received %v, want no request", paths)
	}
}

func TestChromeDiscoverer_Discover_WithRefusedAssetHost_OmitsHostAndBlocksConnections(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, _, assetConns := startAssetServer(t)
	site, _ := startSiteServer(t, serverPort(t, assets))
	siteURL := fmt.Sprintf("http://127.0.0.1:%s/", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  onlyLoopbackV4,
		Resolver:   resolveLocalhostToPrivate,
		URLsFor:    func(string) []string { return []string{siteURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	if !slices.Contains(hosts, "127.0.0.1") {
		t.Errorf("Discover() = %v, want it to contain the front-page host", hosts)
	}

	if slices.Contains(hosts, "localhost") {
		t.Errorf("Discover() = %v, want the refused host to be left out", hosts)
	}

	if n := assetConns.Load(); n != 0 {
		t.Errorf("asset server accepted %d connections, want 0", n)
	}
}

func TestChromeDiscoverer_Discover_WithRedirectToRefusedHost_BlocksRedirect(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, _, assetConns := startAssetServer(t)
	site, siteHits := startSiteServer(t, serverPort(t, assets))
	pageURL := fmt.Sprintf("http://127.0.0.1:%s/redirect-page", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  onlyLoopbackV4,
		Resolver:   resolveLocalhostToPrivate,
		URLsFor:    func(string) []string { return []string{pageURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	if !siteHits.has("/redir") {
		t.Fatalf("site server did not receive /redir (got %v)", siteHits.paths())
	}

	if slices.Contains(hosts, "localhost") {
		t.Errorf("Discover() = %v, want the redirect target to be left out", hosts)
	}

	if n := assetConns.Load(); n != 0 {
		t.Errorf("asset server accepted %d connections, want 0", n)
	}
}

func TestChromeDiscoverer_Discover_WithWebSocketAndPreconnect_ControlsConnections(t *testing.T) {
	requireChrome(t)

	cases := map[string]struct {
		allow       func(netip.Addr) bool
		resolve     func(ctx context.Context, host string) ([]netip.Addr, error)
		wantRefused bool
	}{
		"refused host gets no connection": {
			allow:       onlyLoopbackV4,
			resolve:     resolveLocalhostToPrivate,
			wantRefused: true,
		},
		"permitted host gets connections": {
			allow:       allowAll,
			resolve:     resolveToLoopback,
			wantRefused: false,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Arrange
			assets, _, assetConns := startAssetServer(t)
			site, _ := startSiteServer(t, serverPort(t, assets))
			pageURL := fmt.Sprintf("http://127.0.0.1:%s/sockets", serverPort(t, site))

			d := discovery.NewChromeDiscoverer(discovery.Options{
				IdleWindow: testIdleWindow,
				AllowAddr:  tc.allow,
				Resolver:   tc.resolve,
				URLsFor:    func(string) []string { return []string{pageURL} },
			})

			ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
			defer cancel()

			// Act
			hosts, err := d.Discover(ctx, "127.0.0.1")

			// Assert
			if err != nil {
				t.Fatalf("Discover() returned an unexpected error: %v", err)
			}

			conns := assetConns.Load()
			if tc.wantRefused && conns != 0 {
				t.Errorf("asset server accepted %d connections, want 0", conns)
			}

			if !tc.wantRefused && conns == 0 {
				t.Errorf("asset server accepted no connection, want the WebSocket to connect")
			}

			if got := slices.Contains(hosts, "localhost"); got == tc.wantRefused {
				t.Errorf("Discover() = %v, contains localhost = %v, want %v", hosts, got, !tc.wantRefused)
			}
		})
	}
}

func TestChromeDiscoverer_Discover_WithUnresolvableDomain_ReportsUnresolved(t *testing.T) {
	// Arrange
	requireChrome(t)

	unresolvable := func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("no such host")
	}

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		Resolver:   unresolvable,
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "unresolvable.test")

	// Assert
	if err == nil {
		t.Fatalf("Discover() = %v, want an error for an unresolvable domain", hosts)
	}

	if !strings.Contains(err.Error(), "could not be resolved") {
		t.Errorf("Discover() error = %q, want it to mention %q", err, "could not be resolved")
	}

	if strings.Contains(err.Error(), "private address") {
		t.Errorf("Discover() error = %q, want it not to mention %q", err, "private address")
	}
}

func TestChromeDiscoverer_Discover_WithPageWithoutSubresources_ReportsOnlyPageHost(t *testing.T) {
	// Arrange
	requireChrome(t)

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><html><head><title>plain</title></head><body>plain</body></html>"))
	}))
	t.Cleanup(page.Close)

	pageURL := fmt.Sprintf("http://127.0.0.1:%s/", serverPort(t, page))

	// The default resolver is kept, so any background request of Chromium to
	// a public host would resolve, pass the guard and show in the result.
	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  allowAll,
		URLsFor:    func(string) []string { return []string{pageURL} },
	})

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	if !slices.Equal(hosts, []string{"127.0.0.1"}) {
		t.Errorf("Discover() = %v, want exactly [127.0.0.1]", hosts)
	}
}

func TestChromeDiscoverer_Discover_WithDeadlineDuringInnerPages_ReturnsCollectedHosts(t *testing.T) {
	// Arrange
	requireChrome(t)

	assets, _, _ := startAssetServer(t)
	site, siteHits := startSiteServer(t, serverPort(t, assets))
	pageURL := fmt.Sprintf("http://127.0.0.1:%s/slow-front", serverPort(t, site))

	d := discovery.NewChromeDiscoverer(discovery.Options{
		IdleWindow: testIdleWindow,
		AllowAddr:  allowAll,
		Resolver:   resolveToLoopback,
		URLsFor:    func(string) []string { return []string{pageURL} },
	})

	// The front page loads well within the deadline; each inner page hangs
	// for the whole default page timeout of 15s.
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()

	start := time.Now()

	// Act
	hosts, err := d.Discover(ctx, "127.0.0.1")

	// Assert
	if err != nil {
		t.Fatalf("Discover() returned an unexpected error: %v", err)
	}

	if !siteHits.has("/slow/1") {
		t.Fatalf("site server did not receive the first inner page (got %v)", siteHits.paths())
	}

	if !slices.Contains(hosts, "127.0.0.1") || !slices.Contains(hosts, "localhost") {
		t.Errorf("Discover() = %v, want the hosts of the front page", hosts)
	}

	if elapsed := time.Since(start); elapsed > discovery.DefaultPageTimeout {
		t.Errorf("Discover() took %v, want it to stop at the deadline", elapsed)
	}
}

// pathRecorder records the request paths that a test server received.
type pathRecorder struct {
	// mu guards seen.
	mu sync.Mutex

	// seen holds the received paths, in arrival order.
	seen []string
}

// record adds path to the recorder.
func (r *pathRecorder) record(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.seen = append(r.seen, path)
}

// has reports whether the recorder saw path.
func (r *pathRecorder) has(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Contains(r.seen, path)
}

// paths returns a copy of the recorded paths.
func (r *pathRecorder) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.seen)
}

// requireChrome skips the test in short mode or when no Chromium executable
// is installed.
func requireChrome(t *testing.T) {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping Chromium test in short mode")
	}

	if _, err := discovery.FindChrome(""); err != nil {
		t.Skip("chromium not installed")
	}
}

// startAssetServer starts server B, which serves the third-party assets and
// the cross-site frame. It records every path it receives and counts every
// connection it accepts, so that sockets without an HTTP request show too.
func startAssetServer(t *testing.T) (*httptest.Server, *pathRecorder, *atomic.Int64) {
	t.Helper()

	hits := &pathRecorder{}
	conns := &atomic.Int64{}
	mux := http.NewServeMux()

	mux.HandleFunc("/style.css", func(w http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		w.Header().Set("Content-Type", "text/css")
		_, _ = fmt.Fprint(w, "body { color: black; }")
	})
	mux.HandleFunc("/late.js", func(w http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = fmt.Fprint(w, "window.late = true;")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
	})

	srv := httptest.NewUnstartedServer(mux)
	srv.Listener = countingListener{Listener: srv.Listener, accepted: conns}
	srv.Start()
	t.Cleanup(srv.Close)

	// The frame page links to this server by port, so its handler is
	// registered once the server listens.
	port := serverPort(t, srv)
	mux.HandleFunc("/frame.html", func(w http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<!doctype html><img src="http://asset.localhost:%s/frame.png">`, port)
	})

	return srv, hits, conns
}

// startSiteServer starts server A, which serves the front page, the inner
// page and the special pages of the tests, and records every path it
// receives.
func startSiteServer(t *testing.T, assetPort string) (*httptest.Server, *pathRecorder) {
	t.Helper()

	hits := &pathRecorder{}
	mux := http.NewServeMux()

	// page registers a handler that records the path and writes the HTML
	// built from format and the port of server B.
	page := func(pattern, format string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			hits.record(r.URL.Path)
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, format, assetPort)
		})
	}

	page("/{$}", `<!doctype html>
<html>
<head><link rel="stylesheet" href="http://localhost:%[1]s/style.css"></head>
<body>
<a href="/inner">inner</a>
<script>
setTimeout(function () {
  var s = document.createElement("script");
  s.src = "http://localhost:%[1]s/late.js";
  document.body.appendChild(s);
}, 200);
</script>
</body>
</html>`)
	page("/inner", `<!doctype html><img src="http://localhost:%s/inner.png">`)
	page("/frame", `<!doctype html><iframe src="http://localhost:%s/frame.html"></iframe>`)
	page("/redirect-page", `<!doctype html><!-- asset port %s --><img src="/redir">`)
	page("/sockets", `<!doctype html>
<html>
<head><link rel="preconnect" href="http://localhost:%[1]s"></head>
<body>
<script>
try { new WebSocket("ws://localhost:%[1]s/ws"); } catch (e) {}
</script>
</body>
</html>`)
	page("/slow-front", `<!doctype html>
<link rel="stylesheet" href="http://localhost:%s/style.css">
<a href="/slow/1">1</a> <a href="/slow/2">2</a> <a href="/slow/3">3</a>`)

	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		http.Redirect(w, r, fmt.Sprintf("http://localhost:%s/x", assetPort), http.StatusFound)
	})
	mux.HandleFunc("/slow/", func(_ http.ResponseWriter, r *http.Request) {
		hits.record(r.URL.Path)
		<-r.Context().Done()
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return srv, hits
}

// serverPort returns the port that a test server listens on.
func serverPort(t *testing.T, srv *httptest.Server) string {
	t.Helper()

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("failed to read the port of the test server: %v", err)
	}

	return port
}

// resolveToLoopback resolves every host to 127.0.0.1, mirroring how Chromium
// resolves the names under localhost.
func resolveToLoopback(context.Context, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}

// resolveLocalhostToPrivate resolves localhost to the private address
// 10.0.0.1, and every other host to 127.0.0.1.
func resolveLocalhostToPrivate(_ context.Context, host string) ([]netip.Addr, error) {
	if host == "localhost" {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}

	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}
