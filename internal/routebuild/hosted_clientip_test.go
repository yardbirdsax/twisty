package routebuild

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustProxyClientIP(t *testing.T) {
	tests := []struct {
		name    string
		trusted []string
		peer    string
		cf, xff string
		want    string
	}{
		{"trusted peer honors header", []string{"10.0.0.0/8"}, "10.1.2.3:5555", "203.0.113.9", "", "203.0.113.9"},
		{"untrusted peer ignores header", []string{"10.0.0.0/8"}, "198.51.100.7:5555", "203.0.113.9", "", "198.51.100.7:5555"},
		{"empty list ignores header", nil, "10.1.2.3:5555", "203.0.113.9", "", "10.1.2.3:5555"},
		{"X-Forwarded-For never used", []string{"10.0.0.0/8"}, "10.1.2.3:5555", "", "203.0.113.9", "10.1.2.3:5555"},
		{"invalid header keeps peer", []string{"10.0.0.0/8"}, "10.1.2.3:5555", "not-an-ip", "", "10.1.2.3:5555"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nets, err := parseTrustedProxies(tc.trusted)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			h := trustProxyClientIP(nets, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			if tc.cf != "" {
				req.Header.Set("CF-Connecting-IP", tc.cf)
			}
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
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
