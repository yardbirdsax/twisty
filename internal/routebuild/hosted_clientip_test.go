package routebuild

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustProxyClientIP(t *testing.T) {
	const hdr = "X-Test-Client"
	trusted := []string{"10.0.0.0/8"}
	tests := []struct {
		name    string
		trusted []string
		peer    string
		header  string
		xff     string
		want    string
	}{
		{"trusted peer honors header", trusted, "10.1.2.3:5555", hdr, "203.0.113.9", "203.0.113.9"},
		{"untrusted peer ignores header", trusted, "198.51.100.7:5555", hdr, "203.0.113.9", "198.51.100.7:5555"},
		{"empty list ignores header", nil, "10.1.2.3:5555", hdr, "203.0.113.9", "10.1.2.3:5555"},
		{"forged leftmost entry skipped", trusted, "10.1.2.3:5555", hdr, "1.1.1.1, 203.0.113.9", "203.0.113.9"},
		{"trusted hops skipped", trusted, "10.1.2.3:5555", hdr, "203.0.113.9, 10.4.4.4", "203.0.113.9"},
		{"only trusted hops keeps peer", trusted, "10.1.2.3:5555", hdr, "10.4.4.4", "10.1.2.3:5555"},
		{"invalid entry keeps peer", trusted, "10.1.2.3:5555", hdr, "203.0.113.9, not-an-ip", "10.1.2.3:5555"},
		{"empty header name ignores", trusted, "10.1.2.3:5555", "", "203.0.113.9", "10.1.2.3:5555"},
		{"missing header keeps peer", trusted, "10.1.2.3:5555", hdr, "", "10.1.2.3:5555"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nets, err := parseTrustedProxies(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			h := trustProxyClientIP(nets, tc.header, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			if tc.xff != "" {
				req.Header.Set(hdr, tc.xff)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Errorf("RemoteAddr = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseTrustedProxiesRejectsBadCIDR(t *testing.T) {
	if _, err := parseTrustedProxies([]string{"10.0.0.1"}); err == nil {
		t.Error("expected an error for a bare IP")
	}
}

func TestTrustedProxyWithoutHostedFlagRefuses(t *testing.T) {
	if !(Params{TrustedProxies: []string{"10.0.0.0/8"}}).hostedFlagsSet() {
		t.Error("--trusted-proxy must count as a hosted-only setting")
	}
}

func TestTrustedProxyAndHeaderMustBeSetTogether(t *testing.T) {
	p := validHosted(t)
	p.TrustedProxies = []string{"10.0.0.0/8"}
	if _, err := newHostedRuntime(p); err == nil {
		t.Error("expected an error for CIDRs without a header name")
	}
	p.TrustedProxies, p.ClientIPHeader = nil, "X-Test-Client"
	if _, err := newHostedRuntime(p); err == nil {
		t.Error("expected an error for a header name without CIDRs")
	}
	p.TrustedProxies = []string{"10.0.0.0/8"}
	if _, err := newHostedRuntime(p); err != nil {
		t.Errorf("both set: %v", err)
	}
}
