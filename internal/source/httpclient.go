package source

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/net/publicsuffix"
)

const ImageLimit = 30 << 20

type HTTPClient struct {
	allowPrivate bool
	client       *http.Client
	mu           sync.Mutex
	hosts        map[string]time.Time
}

type HTTPClientOptions struct {
	AllowPrivateForTest bool
}

func NewHTTPClient(proxyURL string, options ...HTTPClientOptions) (*HTTPClient, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConnsPerHost = 16
	tr.MaxConnsPerHost = 16
	tr.ForceAttemptHTTP2 = true
	allowPrivate := len(options) > 0 && options[0].AllowPrivateForTest
	direct := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	dial := direct.DialContext
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return nil, errors.New("source proxy must use SOCKS5 to preserve destination IP validation")
		}
		port := u.Port()
		if port == "" {
			port = "1080"
		}
		var credentials *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			credentials = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		socks, err := proxy.SOCKS5("tcp", net.JoinHostPort(u.Hostname(), port), credentials, direct)
		if err != nil {
			return nil, errors.New("invalid source proxy")
		}
		dial = socks.(proxy.ContextDialer).DialContext
	}
	resolver, err := sourceResolver()
	if err != nil {
		return nil, err
	}
	tr.DialContext = publicDial(resolver.LookupIPAddr, dial, allowPrivate)
	jar, _ := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
	c := &http.Client{Transport: redirectTransport{RoundTripper: tr, allowPrivate: allowPrivate}, Timeout: 25 * time.Second, Jar: jar, CheckRedirect: checkRedirect}
	return &HTTPClient{client: c, hosts: map[string]time.Time{}, allowPrivate: allowPrivate}, nil
}

// An optional authenticated resolver handles networks whose DNS returns synthetic IPs.
func sourceResolver() (*net.Resolver, error) {
	address := os.Getenv("SUWAYOMI_GO_SOURCE_DOT_ADDR")
	if address == "" {
		return net.DefaultResolver, nil
	}
	target, err := netip.ParseAddrPort(address)
	name := os.Getenv("SUWAYOMI_GO_SOURCE_DOT_NAME")
	if err != nil || !publicIP(net.IP(target.Addr().AsSlice())) || target.Port() == 0 || name == "" {
		return nil, errors.New("source DNS-over-TLS requires a public IP endpoint and TLS server name")
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config:    &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12},
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", target.String())
	}}, nil
}

var errNonPublicIP = errors.New("upstream destination is not public")

var nonPublicRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

func publicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !ipv6GlobalUnicast.Contains(addr)) {
		return false
	}
	for _, prefix := range nonPublicRanges {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func publicDial(lookup func(context.Context, string) ([]net.IPAddr, error), dial func(context.Context, string, string) (net.Conn, error), allowPrivate bool) func(context.Context, string, string) (net.Conn, error) {
	type entry struct {
		ips     []net.IPAddr
		expires time.Time
	}
	var mu sync.Mutex
	cache := make(map[string]entry)
	return func(ctx context.Context, network, target string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		cached := cache[host]
		mu.Unlock()
		ips := cached.ips
		if time.Now().After(cached.expires) {
			ips, err = lookup(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errNonPublicIP
			}
			for _, ip := range ips {
				if !allowPrivate && (ip.Zone != "" || !publicIP(ip.IP)) {
					return nil, errNonPublicIP
				}
			}
			ips = append([]net.IPAddr(nil), ips...)
			sort.SliceStable(ips, func(i, j int) bool { return ips[i].IP.To4() != nil && ips[j].IP.To4() == nil })
			mu.Lock()
			if len(cache) >= 512 {
				clear(cache)
			}
			cache[host] = entry{ips, time.Now().Add(5 * time.Minute)}
			mu.Unlock()
		}
		for _, ip := range ips {
			if !allowPrivate && (ip.Zone != "" || !publicIP(ip.IP)) {
				return nil, errNonPublicIP
			}
		}
		for _, ip := range ips {
			var conn net.Conn
			attempt, cancel := context.WithTimeout(ctx, 4*time.Second)
			conn, err = dial(attempt, network, net.JoinHostPort(ip.String(), port))
			cancel()
			if err == nil {
				return conn, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, err
	}
}

var credentialHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization", "X-Auth", "Api-Key", "Signature", "X-Signature", "Token", "Tokenparam", "Nonce"}

var errCredentialHTTPS = errors.New("HTTPS required for credentialed upstream request")

func carriesCredentials[T string | []string](headers map[string]T) bool {
	for name := range headers {
		for _, key := range credentialHeaders {
			if strings.EqualFold(name, key) {
				return true
			}
		}
	}
	return false
}

func originChanged(from, to *url.URL) bool {
	return from.Scheme != to.Scheme || !strings.EqualFold(from.Host, to.Host)
}

func checkRedirect(r *http.Request, via []*http.Request) error {
	if len(via) > 10 || r.URL.User != nil || (r.URL.Scheme != "https" && r.URL.Scheme != "http") {
		return http.ErrUseLastResponse
	}
	previous := via[len(via)-1]
	if previous.URL.Scheme == "https" && r.URL.Scheme == "http" && carriesCredentials(previous.Header) {
		return http.ErrUseLastResponse
	}
	if originChanged(previous.URL, r.URL) {
		if via[0].Method != http.MethodGet && via[0].Method != http.MethodHead {
			return http.ErrUseLastResponse
		}
		r.Header.Del("Referer")
	}
	// net/http rebuilds redirect headers from the initial request on every hop.
	for _, hop := range via {
		if originChanged(hop.URL, r.URL) {
			for _, key := range credentialHeaders {
				r.Header.Del(key)
			}
			break
		}
	}
	return nil
}

type redirectTransport struct {
	http.RoundTripper
	allowPrivate bool
}

func (t redirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// net/http applies the cookie jar after CheckRedirect has run.
	if r.Response != nil && originChanged(r.Response.Request.URL, r.URL) {
		r = r.Clone(r.Context())
		r.Header.Del("Cookie")
	}
	if !t.allowPrivate && r.URL.Scheme != "https" && carriesCredentials(r.Header) {
		return nil, errCredentialHTTPS
	}
	return t.RoundTripper.RoundTrip(r)
}

func (c *HTTPClient) wait(ctx context.Context, host string) error {
	c.mu.Lock()
	now := time.Now()
	next := c.hosts[host]
	if next.Before(now) {
		next = now
	}
	c.hosts[host] = next.Add(50 * time.Millisecond)
	c.mu.Unlock()
	timer := time.NewTimer(time.Until(next))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *HTTPClient) FetchImage(ctx context.Context, p PageInfo) ([]byte, string, error) {
	return c.request(ctx, http.MethodGet, p.ImageURL, p.Headers, nil, ImageLimit, false)
}

func (c *HTTPClient) Get(ctx context.Context, rawURL string, headers map[string]string, limit int64) ([]byte, string, error) {
	return c.Request(ctx, http.MethodGet, rawURL, headers, nil, limit)
}

type HTTPError int

func (e HTTPError) Error() string { return fmt.Sprintf("upstream HTTP %d", int(e)) }

func (c *HTTPClient) Request(ctx context.Context, method, rawURL string, headers map[string]string, body []byte, limit int64) ([]byte, string, error) {
	return c.request(ctx, method, rawURL, headers, body, limit, true)
}

func (c *HTTPClient) request(ctx context.Context, method, rawURL string, headers map[string]string, body []byte, limit int64, pace bool) ([]byte, string, error) {
	u, e := url.Parse(rawURL)
	if e != nil || u.Host == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil, "", errors.New("invalid upstream URL")
	}
	if !c.allowPrivate && u.Scheme != "https" && (carriesCredentials(headers) || c.client.Jar != nil && len(c.client.Jar.Cookies(u)) > 0) {
		return nil, "", errCredentialHTTPS
	}
	for attempt := range 3 {
		if pace {
			if e = c.wait(ctx, u.Hostname()); e != nil {
				return nil, "", e
			}
		}
		req, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
		if e != nil {
			return nil, "", errors.New("invalid upstream request")
		}
		req.Header.Set("User-Agent", "suwayomi-go/0.1")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, e := c.client.Do(req)
		if e != nil {
			if errors.Is(e, errCredentialHTTPS) {
				return nil, "", errCredentialHTTPS
			}
			if errors.Is(e, errNonPublicIP) {
				return nil, "", errNonPublicIP
			}
			if method == http.MethodGet && attempt < 2 && ctx.Err() == nil {
				continue
			}
			return nil, "", errors.New("upstream request failed")
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
			resp.Body.Close()
			if e != nil || int64(len(b)) > limit {
				return nil, "", errors.New("upstream body invalid or too large")
			}
			return b, strings.Split(resp.Header.Get("Content-Type"), ";")[0], nil
		}
		resp.Body.Close()
		if method != http.MethodGet || attempt == 2 || (resp.StatusCode != 429 && resp.StatusCode < 500) {
			return nil, "", HTTPError(resp.StatusCode)
		}
		timer := time.NewTimer(time.Duration(attempt+1) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, "", ctx.Err()
		case <-timer.C:
		}
	}
	return nil, "", errors.New("upstream request failed")
}
