// Package routestore saves and loads compressed route bodies in object
// storage, keyed by content hash. Bodies are write-once.
package routestore

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/yardbirdsax/twisty/internal/geo"
	"github.com/yardbirdsax/twisty/internal/routehash"
)

// ErrNotFound is returned by Objects.Get when the key does not exist.
var ErrNotFound = errors.New("route not found")

// MaxCompressedBytes is a technical safety cap on a stored route body, not a
// product limit on route size.
const MaxCompressedBytes = 1 << 20

// ErrTooLarge is returned by Save when the compressed route exceeds
// MaxCompressedBytes.
var ErrTooLarge = errors.New("route too large")

// Objects is the object storage the store writes to.
type Objects interface {
	// PutIfAbsent writes body under key unless the key already exists, in
	// which case it does nothing and returns nil.
	PutIfAbsent(ctx context.Context, key string, body []byte) error
	// Get returns the body under key, or ErrNotFound.
	Get(ctx context.Context, key string) ([]byte, error)
}

// Store saves and loads routes.
type Store struct {
	objects Objects
}

func New(objects Objects) *Store {
	return &Store{objects: objects}
}

// Save compresses the route and writes it under its content hash if it does
// not already exist. It returns the hash, or ErrTooLarge if the compressed
// route exceeds MaxCompressedBytes. Coordinates are stored at the
// precision defined by routehash.
func (s *Store) Save(ctx context.Context, points []geo.Coord) (string, error) {
	hash := routehash.Hash(points)
	if err := s.SaveRaw(ctx, hash, routehash.Canonicalize(points)); err != nil {
		return "", err
	}
	return hash, nil
}

// SaveRaw compresses body and writes it under key if the key does not already
// exist. It returns ErrTooLarge if the compressed body exceeds
// MaxCompressedBytes.
func (s *Store) SaveRaw(ctx context.Context, key string, body []byte) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(body); err != nil {
		return fmt.Errorf("compress route: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("compress route: %w", err)
	}
	if buf.Len() > MaxCompressedBytes {
		return fmt.Errorf("%w: %d bytes compressed, limit %d", ErrTooLarge, buf.Len(), MaxCompressedBytes)
	}
	if err := s.objects.PutIfAbsent(ctx, key, buf.Bytes()); err != nil {
		return fmt.Errorf("save route %s: %w", key, err)
	}
	return nil
}

// LoadRaw reads and decompresses the body stored under key. It returns
// ErrNotFound if there is none.
func (s *Store) LoadRaw(ctx context.Context, key string) ([]byte, error) {
	body, err := s.objects.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("load route %s: %w", key, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("decompress route %s: %w", key, err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("decompress route %s: %w", key, err)
	}
	return raw, nil
}

// Load reads the route stored under hash. It returns ErrNotFound if there is
// none.
func (s *Store) Load(ctx context.Context, hash string) ([]geo.Coord, error) {
	raw, err := s.LoadRaw(ctx, hash)
	if err != nil {
		return nil, err
	}
	if len(raw)%8 != 0 {
		return nil, fmt.Errorf("route %s: body length %d is not a multiple of 8", hash, len(raw))
	}
	points := make([]geo.Coord, 0, len(raw)/8)
	for i := 0; i < len(raw); i += 8 {
		lat := int32(binary.BigEndian.Uint32(raw[i:]))
		lon := int32(binary.BigEndian.Uint32(raw[i+4:]))
		points = append(points, geo.Coord{Lat: float64(lat) / 1e6, Lon: float64(lon) / 1e6})
	}
	return points, nil
}
