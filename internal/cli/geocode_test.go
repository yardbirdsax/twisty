package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yardbirdsax/twisty/internal/geocode"
)

func TestPrintResolution(t *testing.T) {
	const first = `{"lat":"40.12346","lon":"-75","display_name":"First"}`
	const second = `{"lat":"1","lon":"2","display_name":"Second"}`
	const third = `{"lat":"3","lon":"4","display_name":"Third"}`
	const bad = `{"lat":"bad","lon":"5","display_name":"Invalid"}`
	nom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("q") {
		case "many":
			fmt.Fprintf(w, "[%s,%s,%s,%s]", first, second, third, first)
		case "invalid":
			fmt.Fprintf(w, "[%s,%s,%s,%s]", first, bad, bad, third)
		default:
			fmt.Fprintf(w, "[%s]", first)
		}
	}))
	defer nom.Close()
	client := &geocode.Client{BaseURL: nom.URL, Cache: geocode.NewCache(time.Minute, 10)}
	quiet := geocode.Quiet
	defer func() { geocode.Quiet = quiet }()

	for _, tc := range []struct {
		input, label string
		quiet        bool
		want         string
	}{
		{`A "name"`, "Start", false, "Start: \"A \\\"name\\\"\" → First (40.1235, -75.0000)\n"},
		{"many", "Center", false, "Center: \"many\" → First (40.1235, -75.0000)\n" +
			"  Also matched: Second (1.0000, 2.0000)\n" +
			"  Also matched: Third (3.0000, 4.0000)\n" +
			"  (Use coordinates directly to override, e.g. -center \"40.1235,-75.0000\")\n"},
		{" MANY ", "Start", false, ""}, // cache hit
		{"invalid", "Start", false, "Start: \"invalid\" → First (40.1235, -75.0000)\n" +
			"  (Use coordinates directly to override, e.g. -start \"40.1235,-75.0000\")\n"},
		{"40.1, -75.20", "Start", false, "Start: 40.1, -75.2 (coordinates, no geocoding)\n"},
		{"quiet", "Start", true, ""},
		{"1,2", "Center", true, ""},
	} {
		geocode.Quiet = tc.quiet
		r, err := client.Resolve(tc.input, tc.label)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		printResolution(&out, tc.input, tc.label, r)
		if got := out.String(); got != tc.want {
			t.Errorf("resolution for %q = %q, want %q", tc.input, got, tc.want)
		}
	}
}
