package quality

import (
	"container/list"
	"sync"
)

// scoreLRUCapacity bounds how many decoded tiles ScoreCache keeps in memory.
const scoreLRUCapacity = 256

// scoreLRUEntry is a decoded tile plus the hashes it was validated against.
type scoreLRUEntry struct {
	key         string
	rawTileHash string
	paramsHash  string
	ways        ScoredWays
}

// scoreLRU is a size-bounded, concurrency-safe LRU of decoded score cache entries.
type scoreLRU struct {
	mu       sync.Mutex
	capacity int
	order    *list.List // front = most recently used
	items    map[string]*list.Element
}

func newScoreLRU(capacity int) *scoreLRU {
	return &scoreLRU{
		capacity: capacity,
		order:    list.New(),
		items:    make(map[string]*list.Element),
	}
}

// get returns a copy of the ways for key if an entry exists with matching
// hashes. Callers (aggregation, deflection filtering) modify segments in
// place, so the cached segments must never be handed out directly.
func (l *scoreLRU) get(key, rawTileHash, paramsHash string) (ScoredWays, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	elem, ok := l.items[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*scoreLRUEntry)
	if entry.rawTileHash != rawTileHash || entry.paramsHash != paramsHash {
		return nil, false
	}
	l.order.MoveToFront(elem)
	return DeepCopyWays(entry.ways), true
}

// put stores a copy of ways under key, evicting the least recently used entry when full.
func (l *scoreLRU) put(key, rawTileHash, paramsHash string, ways ScoredWays) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry := &scoreLRUEntry{key: key, rawTileHash: rawTileHash, paramsHash: paramsHash, ways: DeepCopyWays(ways)}
	if elem, ok := l.items[key]; ok {
		elem.Value = entry
		l.order.MoveToFront(elem)
		return
	}
	l.items[key] = l.order.PushFront(entry)
	if l.order.Len() > l.capacity {
		oldest := l.order.Back()
		l.order.Remove(oldest)
		delete(l.items, oldest.Value.(*scoreLRUEntry).key)
	}
}

// clear removes all entries.
func (l *scoreLRU) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order.Init()
	l.items = make(map[string]*list.Element)
}
