package routebuild

import (
	"math"
	"strings"
)

// encodeP6Polyline encodes lat/lon pairs using Google Polyline format at precision 6.
// Mirrors the algorithm in route/valhalla_test.go for use in main package tests.
func encodeP6Polyline(coords [][2]float64) string {
	encode := func(v int) string {
		v <<= 1
		if v < 0 {
			v = ^v
		}
		var result []byte
		for v >= 0x20 {
			result = append(result, byte((0x20|(v&0x1F))+63))
			v >>= 5
		}
		result = append(result, byte(v+63))
		return string(result)
	}
	prevLat, prevLon := 0, 0
	var sb strings.Builder
	for _, c := range coords {
		lat := int(math.Round(c[0] * 1e6))
		lon := int(math.Round(c[1] * 1e6))
		sb.WriteString(encode(lat - prevLat))
		sb.WriteString(encode(lon - prevLon))
		prevLat = lat
		prevLon = lon
	}
	return sb.String()
}

// TestRunRandomE2EWithSyntheticCache verifies the full random flow produces a GPX file
