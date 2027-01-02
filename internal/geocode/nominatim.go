package geocode

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/yardbirdsax/twisty/internal/geo"
)

// Quiet tells CLI callers to suppress location confirmations.
var Quiet bool

// Result holds a resolved geographic location.
type Result struct {
	Lat         float64
	Lon         float64
	DisplayName string

	Alternatives []Alternative `json:"-"`
	Direct       bool          `json:"-"` // input was coordinates
	Cached       bool          `json:"-"` // search was served from cache
}

// Alternative is a lower-ranked match in upstream order. Invalid coordinates
// still occupy their original position in the list.
type Alternative struct {
	Lat, Lon    float64
	DisplayName string
	Valid       bool
}

// ToCoord converts a Result to a geo.Coord.
func (r Result) ToCoord() geo.Coord {
	return geo.Coord{Lat: r.Lat, Lon: r.Lon}
}

// nominatimResult is the JSON shape returned by the Nominatim search API.
type nominatimResult struct {
	Lat         string  `json:"lat"`
	Lon         string  `json:"lon"`
	DisplayName string  `json:"display_name"`
	Importance  float64 `json:"importance"`
}

// Classify returns (true, lat, lon) if s looks like "lat,lon" coordinates,
// or (false, 0, 0) if it should be treated as an address.
// If it looks like coordinates but fails to parse, it returns an error.
func Classify(s string) (isCoord bool, lat, lon float64, err error) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return false, 0, 0, nil
	}
	latVal, latErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lonVal, lonErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if latErr == nil && lonErr == nil {
		return true, latVal, lonVal, nil
	}
	if latErr == nil || lonErr == nil {
		return false, 0, 0, fmt.Errorf("Bad input: expected lat,lon")
	}
	return false, 0, 0, nil
}

// parseLatLon parses the Lat and Lon string fields of a nominatimResult into float64 values.
func parseLatLon(r nominatimResult) (float64, float64, error) {
	lat, err := strconv.ParseFloat(r.Lat, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("parsing lat %q: %w", r.Lat, err)
	}
	lon, err := strconv.ParseFloat(r.Lon, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("parsing lon %q: %w", r.Lon, err)
	}
	return lat, lon, nil
}

// processNominatimResults returns the best match and the remaining candidates.
func processNominatimResults(results []nominatimResult, address, label string) (Result, error) {
	if len(results) == 0 {
		return Result{}, fmt.Errorf("could not geocode %s %q — %w", label, address, ErrNoResults)
	}

	best := results[0]
	bestLat, bestLon, err := parseLatLon(best)
	if err != nil {
		return Result{}, err
	}

	result := Result{Lat: bestLat, Lon: bestLon, DisplayName: best.DisplayName}
	for _, r := range results[1:] {
		lat, lon, err := parseLatLon(r)
		result.Alternatives = append(result.Alternatives, Alternative{
			Lat: lat, Lon: lon, DisplayName: r.DisplayName, Valid: err == nil,
		})
	}
	return result, nil
}

// Geocode queries Nominatim for the given address and returns the best match
// and its alternatives. The label identifies the location in errors.
func Geocode(address, label string) (Result, error) {
	return Default.Geocode(address, label)
}

// GeocodeWithURL is like Geocode but allows overriding the Nominatim base URL.
func GeocodeWithURL(address, label, baseURL string) (Result, error) {
	return (&Client{BaseURL: baseURL}).Geocode(address, label)
}

// ReverseGeocode queries Nominatim for the address at the given coordinates.
// Returns a Result with DisplayName set; returns an empty DisplayName (not an error)
// if Nominatim returns no result.
func ReverseGeocode(lat, lon float64) (Result, error) {
	return Default.ReverseGeocode(lat, lon)
}

// ReverseGeocodeWithURL is like ReverseGeocode but allows overriding the Nominatim base URL.
func ReverseGeocodeWithURL(lat, lon float64, baseURL string) (Result, error) {
	return (&Client{BaseURL: baseURL}).ReverseGeocode(lat, lon)
}

// Resolve classifies the input and either returns parsed coords directly
// or calls Geocode. label is "Origin" or "Destination".
func Resolve(input, label string) (Result, error) {
	return Default.Resolve(input, label)
}
