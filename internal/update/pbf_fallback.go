package update

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"
)

// statusError is an upstream answer other than success. URL is the address
// that answered, which after a redirect is the dated file, not the -latest URL.
type statusError struct {
	Method, URL, Status string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s %s: unexpected status %s", e.Method, e.URL, e.Status)
}

// datedExtract matches Geofabrik's dated file names, e.g. vermont-261128.osm.pbf
// (YYMMDD).
var datedExtract = regexp.MustCompile(`-(\d{6})\.osm\.pbf$`)

// previousDayURL returns the URL of the previous day's extract for a dated
// extract URL, and that day as YYYY-MM-DD.
func previousDayURL(datedURL string) (prevURL, date string, ok bool) {
	u, err := url.Parse(datedURL)
	if err != nil {
		return "", "", false
	}
	m := datedExtract.FindStringSubmatchIndex(u.Path)
	if m == nil {
		return "", "", false
	}
	day, err := time.Parse("060102", u.Path[m[2]:m[3]])
	if err != nil {
		return "", "", false
	}
	prev := day.AddDate(0, 0, -1)
	u.Path = u.Path[:m[2]] + prev.Format("060102") + u.Path[m[3]:]
	return u.String(), prev.Format("2006-01-02"), true
}

// withPreviousDayFallback runs attempt on url. Geofabrik's -latest URL
// redirects to a file dated today, which may not be published yet; when
// attempt fails with an HTTP status error from such a dated file, it runs
// again on the previous day's file. date is that day (YYYY-MM-DD) when the
// fallback supplied the result, else empty. If the fallback also fails, the
// original error is returned. HEAD checks and downloads both go through here.
func withPreviousDayFallback[T any](url string, attempt func(url string) (T, error)) (result T, date string, err error) {
	result, err = attempt(url)
	if err == nil {
		return result, "", nil
	}
	var se *statusError
	if !errors.As(err, &se) {
		return result, "", err
	}
	prevURL, prevDate, ok := previousDayURL(se.URL)
	if !ok {
		return result, "", err
	}
	fb, ferr := attempt(prevURL)
	if ferr != nil {
		var zero T
		return zero, "", err
	}
	return fb, prevDate, nil
}
