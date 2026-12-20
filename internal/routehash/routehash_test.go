package routehash

import (
	"bytes"
	"testing"

	"github.com/yardbirdsax/twisty/internal/geo"
)

var route = []geo.Coord{{Lat: 45.5231, Lon: -122.6765}, {Lat: 45.6, Lon: -122.7}, {Lat: 45.7, Lon: -122.9}}

func TestIdenticalRoutesMatch(t *testing.T) {
	same := append([]geo.Coord(nil), route...)
	if !bytes.Equal(Canonicalize(route), Canonicalize(same)) {
		t.Error("identical routes gave different bytes")
	}
	if Hash(route) != Hash(same) {
		t.Error("identical routes gave different hashes")
	}
}

func TestChangedPointChangesHash(t *testing.T) {
	changed := append([]geo.Coord(nil), route...)
	changed[1].Lat += 0.00001
	if Hash(route) == Hash(changed) {
		t.Error("changing a point did not change the hash")
	}
}

func TestChangedOrderChangesHash(t *testing.T) {
	swapped := []geo.Coord{route[1], route[0], route[2]}
	if Hash(route) == Hash(swapped) {
		t.Error("changing point order did not change the hash")
	}
}

func TestLatLonNotInterchangeable(t *testing.T) {
	a := []geo.Coord{{Lat: 10, Lon: 20}}
	b := []geo.Coord{{Lat: 20, Lon: 10}}
	if Hash(a) == Hash(b) {
		t.Error("swapping lat and lon did not change the hash")
	}
}

func TestSubPrecisionDifferencesHashSame(t *testing.T) {
	a := []geo.Coord{{Lat: 45.5231001, Lon: -122.6765002}}
	b := []geo.Coord{{Lat: 45.5231004, Lon: -122.6764998}}
	if Hash(a) != Hash(b) {
		t.Error("differences below 1e-6 degrees changed the hash")
	}
}

func TestEmptyRoute(t *testing.T) {
	if len(Canonicalize(nil)) != 0 {
		t.Error("empty route should have no bytes")
	}
	if Hash(nil) != Hash([]geo.Coord{}) {
		t.Error("nil and empty routes should hash the same")
	}
}

func TestHashIsHexSHA256(t *testing.T) {
	if got := len(Hash(route)); got != 64 {
		t.Errorf("hash length = %d, want 64", got)
	}
}
