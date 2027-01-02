package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/yardbirdsax/twisty/internal/geocode"
)

func printResolution(w io.Writer, input, label string, r geocode.Result) {
	if geocode.Quiet || r.Cached {
		return
	}
	if r.Direct {
		fmt.Fprintf(w, "%s: %g, %g (coordinates, no geocoding)\n", label, r.Lat, r.Lon)
		return
	}

	fmt.Fprintf(w, "%s: %q → %s (%.4f, %.4f)\n", label, input, r.DisplayName, r.Lat, r.Lon)
	if len(r.Alternatives) == 0 {
		return
	}
	for _, alt := range r.Alternatives[:min(len(r.Alternatives), 2)] {
		if alt.Valid {
			fmt.Fprintf(w, "  Also matched: %s (%.4f, %.4f)\n", alt.DisplayName, alt.Lat, alt.Lon)
		}
	}
	fmt.Fprintf(w, "  (Use coordinates directly to override, e.g. -%s \"%.4f,%.4f\")\n",
		strings.ToLower(label), r.Lat, r.Lon)
}
