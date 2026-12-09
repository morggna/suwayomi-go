package source

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNoyAnonymousHTTPWithoutCookieJar(t *testing.T) {
	client := &HTTPClient{hosts: make(map[string]time.Time), client: &http.Client{
		Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Cookie") != "" {
				t.Fatal("anonymous request included cookies")
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"status":"ok"}`)), Request: r}, nil
		}),
	}}
	adapter := &noy{native: native{http: client, prefs: func(string) map[string]string {
		return map[string]string{"mirror": "http://source.example.test"}
	}}}
	if _, err := adapter.request(context.Background(), "/catalog", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.FetchImage(context.Background(), PageInfo{ImageURL: "http://images.example.test/page"}); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateDestinationsBlocked(t *testing.T) {
	client, err := NewHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"127.0.0.1", "169.254.169.254", "192.168.1.1", "[::ffff:127.0.0.1]", "[::ffff:192.168.1.1]", "[fe80::1]", "[ff02::1]", "0.0.0.0"} {
		if _, _, err := client.Get(context.Background(), "http://"+host+"/", nil, 1024); !errors.Is(err, errNonPublicIP) {
			t.Errorf("expected destination rejection for %s, got %v", host, err)
		}
	}
}

func TestCredentialedHTTPRejectedBeforeDial(t *testing.T) {
	client, err := NewHTTPClient("")
	if err != nil {
		t.Fatal(err)
	}
	dials := 0
	transport := client.client.Transport.(redirectTransport).RoundTripper.(*http.Transport)
	transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, errors.New("unexpected dial")
	}
	const mirror = "http://fixture.example"
	for _, key := range credentialHeaders {
		_, _, err := client.Get(context.Background(), mirror, map[string]string{strings.ToLower(key): "fixture"}, 1024)
		if !errors.Is(err, errCredentialHTTPS) {
			t.Errorf("credential header %s: %v", key, err)
		}
	}
	u, _ := url.Parse(mirror)
	client.client.Jar.SetCookies(u, []*http.Cookie{{Name: "fixture", Value: "1"}})
	if _, _, err := client.Get(context.Background(), mirror, nil, 1024); !errors.Is(err, errCredentialHTTPS) {
		t.Errorf("cookie jar: %v", err)
	}
	adapter := pica{native: native{http: client, prefs: func(string) map[string]string {
		return map[string]string{"mirror": mirror}
	}}}
	_, err = adapter.request(context.Background(), adapter.native, http.MethodPost, "/auth/sign-in", "", map[string]string{"password": "fixture"})
	if err == nil || err.Error() != "Pica mirror must use HTTPS" {
		t.Errorf("Pica mirror: %v", err)
	}
	if dials != 0 {
		t.Fatalf("expected zero dials, got %d", dials)
	}
}

func TestDialPinsValidatedAddress(t *testing.T) {
	var dialed []string
	ips := []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("127.0.0.1")}}
	lookup := func(context.Context, string) ([]net.IPAddr, error) { return ips, nil }
	connect := func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, errors.New("fixture")
	}
	dial := publicDial(lookup, connect, false)
	if _, err := dial(context.Background(), "tcp", "fixture.example:443"); !errors.Is(err, errNonPublicIP) || len(dialed) != 0 {
		t.Fatal("mixed DNS answer reached dialer")
	}
	ips = ips[:1]
	_, _ = dial(context.Background(), "tcp", "fixture.example:443")
	if len(dialed) != 1 || dialed[0] != "8.8.8.8:443" {
		t.Fatal("expected validated literal address")
	}
}

func TestCredentialedDowngradeBlocked(t *testing.T) {
	for _, key := range []string{"Authorization", "Cookie", "X-Auth", "Signature"} {
		previous := httptest.NewRequest("GET", "https://fixture.example/", nil)
		previous.Header.Set(key, "fixture")
		next := httptest.NewRequest("GET", "http://fixture.example/", nil)
		if err := checkRedirect(next, []*http.Request{previous}); !errors.Is(err, http.ErrUseLastResponse) {
			t.Errorf("accepted downgrade with %s", key)
		}
	}
}

func TestCrossOriginRedirectStripsCredentials(t *testing.T) {
	for _, target := range []string{"http://other.example/", "https://fixture.example/"} {
		previous := httptest.NewRequest("GET", "http://fixture.example/", nil)
		next := httptest.NewRequest("GET", target, nil)
		next.Header.Set("Authorization", "fixture")
		next.Header.Set("Cookie", "fixture=1")
		if err := checkRedirect(next, []*http.Request{previous}); err != nil || next.Header.Get("Authorization") != "" || next.Header.Get("Cookie") != "" {
			t.Fatalf("redirect retained credentials or failed: %v", err)
		}
	}
	var auth, cookie string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, cookie = r.Header.Get("Authorization"), r.Header.Get("Cookie")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer origin.Close()
	client, err := NewHTTPClient("", HTTPClientOptions{AllowPrivateForTest: true})
	if err != nil {
		t.Fatal(err)
	}
	targetURL, _ := url.Parse(target.URL)
	client.client.Jar.SetCookies(targetURL, []*http.Cookie{{Name: "fixture", Value: "1"}})
	if _, _, err := client.Get(context.Background(), origin.URL, map[string]string{"Authorization": "fixture"}, 1024); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(auth+cookie) != "" {
		t.Fatal("redirect target received credentials")
	}
}
