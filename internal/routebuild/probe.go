package routebuild

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/yardbirdsax/twisty/internal/metrics"
)

// probeCheck is one /readyz dependency result. Reason is empty when OK.
type probeCheck struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// probeHandler serves only the Kubernetes kubelet probes and /metrics. It is safe to bind
// on the pod IP because it exposes no pprof, debug or build routes. Like
// adminHandler it registers nothing on a mux, so these routes cannot leak onto
// the public mux or its policy.
func (h *hostedRuntime) probeHandler(s *buildServer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/healthz":
			w.Write([]byte("ok\n")) //nolint:errcheck
		case r.Method == http.MethodGet && r.URL.Path == "/readyz":
			h.handleReadyz(w, s)
		case r.Method == http.MethodGet && r.URL.Path == "/metrics":
			metrics.Handler().ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

func (h *hostedRuntime) handleReadyz(w http.ResponseWriter, s *buildServer) {
	checks := map[string]probeCheck{
		"allowlist": h.checkAllowlist(),
		"valhalla":  checkValhalla(s),
		"overpass":  checkOverpass(s.overpassURL),
	}
	status := http.StatusOK
	for _, c := range checks {
		if !c.OK {
			status = http.StatusServiceUnavailable
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"ready": status == http.StatusOK, "checks": checks}) //nolint:errcheck
}

func (h *hostedRuntime) checkAllowlist() probeCheck {
	if h.allowlist.Len() == 0 {
		return probeCheck{Reason: "invite allowlist is empty"}
	}
	return probeCheck{OK: true}
}

func checkValhalla(s *buildServer) probeCheck {
	if r := probeRouting(s.valhallaURL, s.center); !r.OK {
		return probeCheck{Reason: r.Message}
	}
	return probeCheck{OK: true}
}

// checkOverpass treats any response below 500 as reachable: the interpreter
// endpoint answers a bare GET with 400, which still proves it is up.
func checkOverpass(url string) probeCheck {
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(url)
	if err != nil {
		return probeCheck{Reason: "Overpass is unreachable: " + err.Error()}
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return probeCheck{Reason: fmt.Sprintf("Overpass returned HTTP %d", resp.StatusCode)}
	}
	return probeCheck{OK: true}
}
