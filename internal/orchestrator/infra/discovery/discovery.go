// Package discovery loads whitelisted sites in headless Chromium and reports
// every hostname their pages request.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os/exec"
	"slices"
	"time"

	"github.com/chromedp/chromedp"
)

const (
	// DefaultLinkLimit is the number of same-site links visited after the
	// front page when Options.LinkLimit is not set.
	DefaultLinkLimit = 10

	// DefaultPageTimeout bounds the load of one page when Options.PageTimeout
	// is not set.
	DefaultPageTimeout = 15 * time.Second

	// DefaultIdleWindow is the wait after each page load, so late requests
	// made by scripts land, when Options.IdleWindow is not set.
	DefaultIdleWindow = 2 * time.Second

	// browserCloseTimeout bounds the graceful close of Chromium at the end of
	// Discover. Past it, the browser is killed.
	browserCloseTimeout = 5 * time.Second

	// browserHome is the HOME of Chromium, so the profile files it writes
	// there never land in the HOME of the Orchestrator, which is the data
	// volume in the container image.
	browserHome = "/tmp"
)

// chromeNames lists the executable names that FindChrome looks up in PATH,
// in order.
var chromeNames = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"}

// ErrChromeNotFound is returned by FindChrome when no Chromium executable is
// available.
var ErrChromeNotFound = errors.New("discovery: chromium executable not found")

// Options configures a ChromeDiscoverer. Zero values select the defaults.
type Options struct {
	// ChromePath is the Chromium executable. Empty means auto-detect.
	ChromePath string

	// LinkLimit is the number of same-site links visited after the front
	// page. Zero means DefaultLinkLimit.
	LinkLimit int

	// PageTimeout bounds the load of one page. Zero means
	// DefaultPageTimeout.
	PageTimeout time.Duration

	// IdleWindow is the wait after each page load. Zero means
	// DefaultIdleWindow.
	IdleWindow time.Duration

	// AllowAddr reports whether an address may be contacted. Nil means
	// PublicAddress.
	AllowAddr func(netip.Addr) bool

	// Resolver returns the addresses of a host name. Nil means the default
	// resolver of the net package.
	Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

	// URLsFor returns the front-page URLs to try for a domain, in order. Nil
	// means "https://<domain>/" then "http://<domain>/".
	URLsFor func(domain string) []string
}

// ChromeDiscoverer finds the hosts that a site contacts by loading it in
// headless Chromium. Each Discover call starts its own browser and stops it
// before returning.
type ChromeDiscoverer struct {
	// opts holds the options with every default applied.
	opts Options
}

// NewChromeDiscoverer creates a ChromeDiscoverer, filling unset options with
// their defaults.
func NewChromeDiscoverer(opts Options) *ChromeDiscoverer {
	if opts.LinkLimit <= 0 {
		opts.LinkLimit = DefaultLinkLimit
	}

	if opts.PageTimeout <= 0 {
		opts.PageTimeout = DefaultPageTimeout
	}

	if opts.IdleWindow <= 0 {
		opts.IdleWindow = DefaultIdleWindow
	}

	if opts.AllowAddr == nil {
		opts.AllowAddr = PublicAddress
	}

	if opts.Resolver == nil {
		opts.Resolver = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}

	if opts.URLsFor == nil {
		opts.URLsFor = func(domain string) []string {
			return []string{"https://" + domain + "/", "http://" + domain + "/"}
		}
	}

	return &ChromeDiscoverer{opts: opts}
}

// FindChrome returns the Chromium executable to use. A non-empty path is
// returned when it is executable, and is an error otherwise. An empty path
// looks up, in order, chromium, chromium-browser, google-chrome and
// google-chrome-stable in PATH.
func FindChrome(path string) (string, error) {
	if path != "" {
		found, err := exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("discovery: chromium executable %q: %w", path, err)
		}

		return found, nil
	}

	for _, name := range chromeNames {
		if found, err := exec.LookPath(name); err == nil {
			return found, nil
		}
	}

	return "", ErrChromeNotFound
}

// pageLinks is the result of the script that collects the links of a page.
type pageLinks struct {
	// Base is the URL of the loaded document.
	Base string `json:"base"`

	// Hrefs holds the resolved href of every anchor, in document order.
	Hrefs []string `json:"hrefs"`
}

// linksScript collects the URL of the document and the href of every anchor.
const linksScript = `({
	base: location.href,
	hrefs: Array.from(document.querySelectorAll('a[href]'), a => a.href)
})`

// Discover loads the front page of domain and up to LinkLimit of its
// same-site links, and returns every host that the pages contacted,
// deduplicated and sorted. Hosts are returned as the browser sent them,
// without normalization.
//
// All browser traffic goes through a FilterProxy started for this call, which
// is the source of the returned hosts. Connections to hosts that fail the
// address check are refused, and those hosts are left out.
//
// It returns an error when no front-page URL loads: the message says
// "private address" when the front-page host was refused, and "could not be
// resolved" when it did not resolve. Once the front page has loaded, the end
// of ctx only stops the visit of the inner pages, and the hosts collected so
// far are returned without an error.
func (d *ChromeDiscoverer) Discover(ctx context.Context, domain string) ([]string, error) {
	path, err := FindChrome(d.opts.ChromePath)
	if err != nil {
		return nil, err
	}

	// Deferred first, so it runs last: the proxy closes after Chromium has
	// exited, and its listener and goroutines end before Discover returns.
	proxy, err := StartFilterProxy(d.opts.AllowAddr, d.opts.Resolver)
	if err != nil {
		return nil, fmt.Errorf("discovery: start filter proxy: %w", err)
	}
	defer proxy.Close()

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		chromedp.Headless,
		chromedp.DisableGPU,
		// Accepted risk: Chromium runs without its sandbox. The Orchestrator
		// runs as a non-root user in a container under the default seccomp
		// profile, where Chromium cannot create the namespaces of its
		// sandbox and exits at start ("setuid sandbox: failed to move to new
		// namespaces"). A renderer exploit on a whitelisted site would then
		// run code inside the Orchestrator container. The risk is accepted
		// because admins choose the sites, and the filter proxy limits what
		// the browser can reach.
		chromedp.NoSandbox,
		// Send every connection through the filter proxy. "<-loopback>"
		// removes the implicit bypass of localhost and loopback addresses,
		// so those are checked too.
		chromedp.ProxyServer("http://"+proxy.Addr()),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		// QUIC runs over UDP, which an HTTP proxy cannot carry.
		chromedp.Flag("disable-quic", true),
		// WebRTC may only use connections that go through the proxy.
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		// Stop the background requests of Chromium itself (component
		// updates, hyperlink auditing pings, domain reliability reports), so
		// the proxy sees only the hosts that the pages request.
		chromedp.Flag("disable-component-update", true),
		chromedp.Flag("no-pings", true),
		chromedp.Flag("disable-domain-reliability", true),
		// Replaces the default list of chromedp, so it keeps its entries.
		// The others stop the network time queries, the optimization guide
		// downloads and the preconnect to the default search engine.
		chromedp.Flag("disable-features", "Translate,BlinkGenPropertyTrees,"+
			"NetworkTimeServiceQuerying,OptimizationHints,OptimizationHintsFetching,"+
			"OptimizationGuideModelDownloading,PreconnectToSearch"),
		// The account list and the search eligibility checks of Chromium have
		// no switch to turn them off. Their base URLs point at the reserved
		// .invalid domain instead, which never resolves, so the proxy refuses
		// them and never reports their hosts.
		chromedp.Flag("gaia-url", "https://gaia.invalid/"),
		chromedp.Flag("google-base-url", "https://google.invalid/"),
		// Chromium writes its profile files under HOME.
		chromedp.Env("HOME="+browserHome),
	)

	// Cancelling the allocator kills Chromium and waits for it to exit, so
	// the browser never outlives this call.
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer cancelAlloc()

	tabCtx, cancelTab := chromedp.NewContext(allocCtx)
	defer cancelTab()

	// Deferred last, so it runs first: Chromium closes gracefully and reaps
	// its own child processes before the cancels above kill what is left.
	defer closeBrowser(tabCtx)

	// Start the browser on a context without a per-page timeout, because the
	// browser lives as long as the context of its first run.
	if err := chromedp.Do(tabCtx); err != nil {
		return nil, fmt.Errorf("discovery: start chromium: %w", err)
	}

	front, err := d.loadFrontPage(ctx, tabCtx, domain, proxy.guard)
	if err != nil {
		return nil, err
	}

	for _, link := range d.sameSiteLinks(tabCtx, domain, front) {
		if ctx.Err() != nil {
			break
		}

		// Inner pages are best effort: a page that fails to load only
		// loses its own hosts.
		_ = d.visit(tabCtx, link)
	}

	return proxy.Hosts(), nil
}

// closeBrowser asks Chromium to close gracefully and waits for it to exit,
// for at most browserCloseTimeout; past that, the browser is killed. A
// browser killed instead (SIGKILL) leaves its child processes to the init
// process of the container, so they may linger as zombies when the
// Orchestrator runs as PID 1. When tabCtx is already done, the browser is
// being killed already and nothing is done.
func closeBrowser(tabCtx context.Context) {
	if tabCtx.Err() != nil {
		return
	}

	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(tabCtx), browserCloseTimeout)
	defer cancel()

	_ = chromedp.Cancel(closeCtx)
}

// loadFrontPage tries each front-page URL of domain in order and returns the
// first one that loads. When none loads, the error tells whether the guard
// refused the host of the domain or of a tried URL, or could not resolve it.
func (d *ChromeDiscoverer) loadFrontPage(
	ctx, tabCtx context.Context,
	domain string,
	guard *requestGuard,
) (string, error) {
	frontHosts := []string{domain}
	var lastErr error

	for _, candidate := range d.opts.URLsFor(domain) {
		if u, err := url.Parse(candidate); err == nil {
			frontHosts = append(frontHosts, u.Hostname())
		}

		lastErr = d.visit(tabCtx, candidate)
		if lastErr == nil {
			return candidate, nil
		}

		if ctx.Err() != nil {
			break
		}
	}

	hasVerdict := func(v verdict) func(string) bool {
		return func(host string) bool { return guard.verdictOf(host) == v }
	}

	if slices.ContainsFunc(frontHosts, hasVerdict(verdictRefused)) {
		return "", fmt.Errorf("discovery: %s resolves to a private address", domain)
	}

	if slices.ContainsFunc(frontHosts, hasVerdict(verdictUnresolved)) {
		return "", fmt.Errorf("discovery: %s could not be resolved", domain)
	}

	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("discovery: %s: %w", domain, err)
	}

	if lastErr == nil {
		lastErr = errors.New("no front-page URL to load")
	}

	return "", fmt.Errorf("discovery: %s is unavailable: %w", domain, lastErr)
}

// sameSiteLinks collects the same-site links of the loaded page. A page whose
// links cannot be read yields none.
func (d *ChromeDiscoverer) sameSiteLinks(tabCtx context.Context, domain, fallbackBase string) []string {
	pageCtx, cancel := context.WithTimeout(tabCtx, d.opts.PageTimeout)
	defer cancel()

	found, err := chromedp.Run(pageCtx, chromedp.Evaluate[pageLinks](linksScript))
	if err != nil {
		return nil
	}

	base, err := url.Parse(found.Base)
	if err != nil {
		if base, err = url.Parse(fallbackBase); err != nil {
			return nil
		}
	}

	return SameSiteLinks(domain, base, found.Hrefs, d.opts.LinkLimit)
}

// visit navigates the tab to link within PageTimeout, then waits IdleWindow
// so that late requests land.
func (d *ChromeDiscoverer) visit(tabCtx context.Context, link string) error {
	pageCtx, cancel := context.WithTimeout(tabCtx, d.opts.PageTimeout)
	defer cancel()

	if err := chromedp.Do(pageCtx, chromedp.Navigate(link)); err != nil {
		return err
	}

	select {
	case <-time.After(d.opts.IdleWindow):
		return nil
	case <-tabCtx.Done():
		return tabCtx.Err()
	}
}
