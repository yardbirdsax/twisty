package routestore

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/yardbirdsax/twisty/internal/geo"
)

// fakeObjects is an in-memory Objects that counts writes.
type fakeObjects struct {
	data   map[string][]byte
	writes int
}

func newFake() *fakeObjects { return &fakeObjects{data: map[string][]byte{}} }

func (f *fakeObjects) PutIfAbsent(_ context.Context, key string, body []byte) error {
	if _, ok := f.data[key]; ok {
		return nil
	}
	f.data[key] = body
	f.writes++
	return nil
}

func (f *fakeObjects) Get(_ context.Context, key string) ([]byte, error) {
	b, ok := f.data[key]
	if !ok {
		return nil, ErrNotFound
	}
	return b, nil
}

var route = []geo.Coord{{Lat: 45.5231, Lon: -122.6765}, {Lat: 45.6, Lon: -122.7}, {Lat: -45.7, Lon: 122.9}}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	s := New(newFake())
	hash, err := s.Save(context.Background(), route)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(route) {
		t.Fatalf("got %d points, want %d", len(got), len(route))
	}
	for i := range route {
		if got[i] != route[i] {
			t.Errorf("point %d: got %v, want %v", i, got[i], route[i])
		}
	}
}

func TestRepeatSaveDoesNotOverwrite(t *testing.T) {
	fake := newFake()
	s := New(fake)
	first, err := s.Save(context.Background(), route)
	if err != nil {
		t.Fatal(err)
	}
	stored := append([]byte(nil), fake.data[first]...)
	second, err := s.Save(context.Background(), route)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Errorf("hash changed between saves: %s vs %s", first, second)
	}
	if fake.writes != 1 {
		t.Errorf("got %d writes, want 1", fake.writes)
	}
	if !bytes.Equal(stored, fake.data[first]) {
		t.Error("stored body changed on repeat save")
	}
}

func TestLoadUnknownHash(t *testing.T) {
	_, err := New(newFake()).Load(context.Background(), "nope")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestSaveEmptyRoute(t *testing.T) {
	s := New(newFake())
	hash, err := s.Save(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(context.Background(), hash)
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want empty route", got, err)
	}
}
