package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

var (
	proxyIP   = netip.MustParsePrefix("192.0.2.1/32")
	innerIP   = netip.MustParsePrefix("198.51.100.10/32")
	publicIP  = netip.MustParsePrefix("203.0.113.7/32")
	privateIP = netip.MustParsePrefix("2001:db8::/32")
)

func addressRequest(remote string, forwarded ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = remote
	if len(forwarded) > 0 {
		r.Header["X-Forwarded-For"] = forwarded
	}
	return r
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name    string
		remote  string
		trusted []netip.Prefix
		forward []string
		want    string
	}{
		{
			name:    "legacy takes first valid leftmost item",
			remote:  "192.0.2.10:1234",
			forward: []string{"203.0.113.7, 198.51.100.8"},
			want:    "203.0.113.7",
		},
		{
			name:    "legacy invalid leftmost falls back to direct",
			remote:  "192.0.2.10:1234",
			forward: []string{"not-an-ip"},
			want:    "192.0.2.10",
		},
		{
			name:   "legacy bare remote is kept",
			remote: "192.0.2.10",
			want:   "192.0.2.10",
		},
		{
			name:    "untrusted direct ignores forged header",
			remote:  "127.0.0.1:5678",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7"},
			want:    "127.0.0.1",
		},
		{
			name:    "trusted direct without header uses proxy",
			remote:  "127.0.0.1:5678",
			trusted: []netip.Prefix{proxyIP},
			want:    "127.0.0.1",
		},
		{
			name:    "single trusted proxy resolves forwarded client",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7"},
			want:    "203.0.113.7",
		},
		{
			name:    "multiple trusted proxies walk right to left",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP, innerIP},
			forward: []string{"203.0.113.7,198.51.100.10"},
			want:    "203.0.113.7",
		},
		{
			name:    "leftmost forged value is cut by first untrusted value",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7,198.51.100.8,192.0.2.1"},
			want:    "198.51.100.8",
		},
		{
			name:    "all trusted values choose leftmost",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP, innerIP, publicIP},
			forward: []string{"203.0.113.7,198.51.100.10"},
			want:    "203.0.113.7",
		},
		{
			name:    "multiple header lines are one chain",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP, innerIP},
			forward: []string{"203.0.113.7", "198.51.100.10"},
			want:    "203.0.113.7",
		},
		{
			name:    "invalid item rejects whole chain",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7,not-an-ip"},
			want:    "192.0.2.1",
		},
		{
			name:    "empty item rejects whole chain",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7,"},
			want:    "192.0.2.1",
		},
		{
			name:    "blank item rejects whole chain",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7, "},
			want:    "192.0.2.1",
		},
		{
			name:    "forwarded port is invalid",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7:8443"},
			want:    "192.0.2.1",
		},
		{
			name:    "forwarded bracketed IPv6 is invalid",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"[2001:db8::1]:8443"},
			want:    "192.0.2.1",
		},
		{
			name:    "unknown is invalid",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"unknown"},
			want:    "192.0.2.1",
		},
		{
			name:    "empty header uses proxy",
			remote:  "192.0.2.1:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{""},
			want:    "192.0.2.1",
		},
		{
			name:    "IPv6 direct uses CIDR and forwarded client",
			remote:  "[2001:db8::2]:443",
			trusted: []netip.Prefix{privateIP},
			forward: []string{"203.0.113.7"},
			want:    "203.0.113.7",
		},
		{
			name:    "mapped IPv4 direct is unmapped for trust check",
			remote:  "[::ffff:192.0.2.1]:443",
			trusted: []netip.Prefix{proxyIP},
			forward: []string{"203.0.113.7"},
			want:    "203.0.113.7",
		},
		{
			name:    "mapped IPv4 direct without header is unmapped",
			remote:  "[::ffff:192.0.2.1]:443",
			trusted: []netip.Prefix{proxyIP},
			want:    "192.0.2.1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Resolve(addressRequest(tt.remote, tt.forward...), tt.trusted)
			if got != tt.want {
				t.Fatalf("Resolve() = %q, want %q", got, tt.want)
			}
		})
	}
}
