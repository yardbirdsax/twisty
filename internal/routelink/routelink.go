// Package routelink creates, finds and looks up shared-route link records.
// A record maps an opaque link ID to a route's content hash for one owner.
package routelink

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"time"
)

// KindSnapshot is the only link kind in v1: an immutable copy of a route.
const KindSnapshot = "snapshot"

// Record is one link. ID is the opaque identity used in /r/<id> URLs.
type Record struct {
	ID          string
	Owner       string
	ContentHash string
	Kind        string
	CreatedAt   time.Time
}

// Table is the key-value storage behind the records (DynamoDB in production).
// Lookups return nil, nil when nothing matches.
type Table interface {
	GetByID(id string) (*Record, error)
	GetByOwnerHash(owner, contentHash string) (*Record, error)
	Put(r Record) error
}

// Links creates and looks up link records on a Table.
type Links struct {
	Table Table
	Now   func() time.Time
}

// CreateOrFind returns the owner's snapshot link for contentHash, creating it
// if none exists. The same owner and hash always return the same ID.
func (l *Links) CreateOrFind(owner, contentHash string) (Record, error) {
	existing, err := l.Table.GetByOwnerHash(owner, contentHash)
	if err != nil {
		return Record{}, err
	}
	if existing != nil {
		return *existing, nil
	}
	id, err := newID()
	if err != nil {
		return Record{}, err
	}
	r := Record{
		ID:          id,
		Owner:       owner,
		ContentHash: contentHash,
		Kind:        KindSnapshot,
		CreatedAt:   l.Now().UTC(),
	}
	if err := l.Table.Put(r); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Lookup returns the record for a link ID, or nil if the ID is unknown.
func (l *Links) Lookup(id string) (*Record, error) {
	return l.Table.GetByID(id)
}

// newID returns a random 128-bit ID as 22 URL-safe base64 characters.
func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate link id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
