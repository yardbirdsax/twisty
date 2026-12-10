package routebuild

import (
	"net/http"
	"strings"
	"testing"
)

// Route labels must be registered patterns only: no query strings, emails,
// tokens or coordinates may reach /metrics.
func TestMetricsRouteLabelsHaveNoUserData(t *testing.T) {
	e := newE2EEnv(t)
	b := e.newBrowser()
	b.mustSignIn()
	b.api("/api/nope/someone@example.com?lat=40.123456&lon=-75.654321")

	rec := get(probeFixture(t, "http://valhalla.invalid", "http://overpass.invalid"), "/metrics")
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics = %d", rec.Code)
	}
	out := rec.Body.String()
	if !strings.Contains(out, `route="GET /auth/callback"`) || !strings.Contains(out, `route="/"`) {
		t.Errorf("expected route labels missing from:\n%s", out)
	}
	for _, leak := range []string{"someone", "example.com", "40.123456", "75.654321", "code-"} {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "twisty_") && strings.Contains(line, leak) {
				t.Errorf("metric line leaks %q: %s", leak, line)
			}
		}
	}
}
