package routelink

import (
	"testing"
	"time"
)

// memTable is an in-memory Table for tests.
type memTable struct{ records map[string]Record }

func (m *memTable) GetByID(id string) (*Record, error) {
	r, ok := m.records[id]
	if !ok {
		return nil, nil
	}
	return &r, nil
}

func (m *memTable) GetByOwnerHash(owner, contentHash string) (*Record, error) {
	for _, r := range m.records {
		if r.Owner == owner && r.ContentHash == contentHash {
			return &r, nil
		}
	}
	return nil, nil
}

func (m *memTable) Put(r Record) error {
	m.records[r.ID] = r
	return nil
}

func newLinks() *Links {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return &Links{
		Table: &memTable{records: map[string]Record{}},
		Now:   func() time.Time { return now },
	}
}

func TestCreateOrFindSameOwnerAndHashReturnsSameID(t *testing.T) {
	l := newLinks()
	first, err := l.CreateOrFind("alice", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := l.CreateOrFind("alice", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Errorf("ids differ: %q vs %q", first.ID, second.ID)
	}
}

func TestCreateOrFindDifferentOwnerGetsDifferentID(t *testing.T) {
	l := newLinks()
	a, _ := l.CreateOrFind("alice", "hash1")
	b, _ := l.CreateOrFind("bob", "hash1")
	if a.ID == b.ID {
		t.Errorf("different owners share id %q", a.ID)
	}
}

func TestCreateOrFindDifferentHashGetsDifferentID(t *testing.T) {
	l := newLinks()
	a, _ := l.CreateOrFind("alice", "hash1")
	b, _ := l.CreateOrFind("alice", "hash2")
	if a.ID == b.ID {
		t.Errorf("different hashes share id %q", a.ID)
	}
}

func TestCreateOrFindRecordFields(t *testing.T) {
	l := newLinks()
	r, err := l.CreateOrFind("alice", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Owner != "alice" || r.ContentHash != "hash1" || r.Kind != KindSnapshot {
		t.Errorf("unexpected record: %+v", r)
	}
	if !r.CreatedAt.Equal(l.Now()) {
		t.Errorf("CreatedAt = %v, want %v", r.CreatedAt, l.Now())
	}
	// 128 bits as unpadded base64url is 22 characters.
	if len(r.ID) != 22 {
		t.Errorf("id %q has length %d, want 22", r.ID, len(r.ID))
	}
}

func TestLookup(t *testing.T) {
	l := newLinks()
	created, _ := l.CreateOrFind("alice", "hash1")

	got, err := l.Lookup(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != created {
		t.Errorf("Lookup = %+v, want %+v", got, created)
	}

	missing, err := l.Lookup("nope")
	if err != nil {
		t.Fatal(err)
	}
	if missing != nil {
		t.Errorf("Lookup of unknown id = %+v, want nil", missing)
	}
}
