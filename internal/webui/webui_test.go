package webui

import "testing"

func TestCleanSourceURL(t *testing.T) {
	for _, value := range []string{"", "https://example.org", "http://example.org:8080/path", "https://[2001:db8::1]/path"} {
		if !cleanSourceURL(value) {
			t.Fatalf("rejected clean URL %q", value)
		}
	}
	for _, value := range []string{"https://user:pass@example.org", "https://example.org/p?q=x", "https://example.org/p?", "https://example.org/p#", "//example.org", "file:///tmp/file", "https://example.org\\path"} {
		if cleanSourceURL(value) {
			t.Fatalf("accepted invalid source URL %q", value)
		}
	}
}
