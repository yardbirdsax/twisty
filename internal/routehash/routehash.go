// Package routehash turns an ordered list of points into a canonical byte
// form and a content hash, so identical routes can be deduplicated.
package routehash

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"

	"github.com/yardbirdsax/twisty/internal/geo"
)

// scale is the number of fixed-point units per degree: 1e-6 degrees, about
// 0.11 m at the equator.
const scale = 1e6

// Canonicalize returns the canonical bytes for an ordered list of points.
// Each point is a big-endian int32 latitude then a big-endian int32 longitude,
// both rounded to 1e-6 degrees. Point order is preserved.
func Canonicalize(points []geo.Coord) []byte {
	out := make([]byte, 0, len(points)*8)
	for _, p := range points {
		out = binary.BigEndian.AppendUint32(out, uint32(toFixed(p.Lat)))
		out = binary.BigEndian.AppendUint32(out, uint32(toFixed(p.Lon)))
	}
	return out
}

// Hash returns the lowercase hex SHA-256 of the canonical bytes. It is
// internal only and must never appear in a URL.
func Hash(points []geo.Coord) string {
	sum := sha256.Sum256(Canonicalize(points))
	return hex.EncodeToString(sum[:])
}

func toFixed(deg float64) int32 {
	return int32(math.Round(deg * scale))
}
