package store

import (
	"container/list"
	"sync"
)

// stmtCache remembers what was worked out from a statement's text (its
// Postgres translation, the scoped tables it names), so the work is done
// once per statement rather than once per call.
//
// It is bounded by the bytes it holds and drops the least recently used
// statements first. A bound is needed because statement text is not a fixed
// set: a list such as "IN (?,?,?)" is built to the length of its values, and
// some of those lengths come from requests, so every list length is a new
// statement. Without the bound, a caller stepping through list lengths grows
// the cache until the process runs out of memory (about 20 GB for one call
// site stepping up to Postgres's 65,535 parameters).
//
// Statements longer than maxStmt are not kept at all: they are long lists,
// rare, and the work on them is small next to running them.
type stmtCache[V any] struct {
	mu      sync.Mutex
	budget  int // bytes of statement text kept, at most
	maxStmt int // longest statement kept
	size    func(V) int
	used    int
	order   *list.List // front = most recently used
	entries map[string]*list.Element
}

// entryOverhead is what one entry costs beyond its text: the map slot, the
// list element and the entry itself.
const entryOverhead = 160

type stmtEntry[V any] struct {
	key  string
	val  V
	cost int
}

// newStmtCache keeps up to budget bytes; size gives the bytes of a value
// beyond its key (nil counts only the key).
func newStmtCache[V any](budget int, size func(V) int) *stmtCache[V] {
	return &stmtCache[V]{
		budget:  budget,
		maxStmt: budget / 64,
		size:    size,
		order:   list.New(),
		entries: map[string]*list.Element{},
	}
}

// get returns the value for statement q, working it out with compute when
// it is not kept. compute runs without the lock held.
func (c *stmtCache[V]) get(q string, compute func(string) V) V {
	c.mu.Lock()
	if e, ok := c.entries[q]; ok {
		c.order.MoveToFront(e)
		v := e.Value.(*stmtEntry[V]).val
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()
	v := compute(q)
	if len(q) > c.maxStmt {
		return v
	}
	cost := entryOverhead + len(q)
	if c.size != nil {
		cost += c.size(v)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[q]; ok {
		return v // another caller added it meanwhile
	}
	c.entries[q] = c.order.PushFront(&stmtEntry[V]{key: q, val: v, cost: cost})
	c.used += cost
	for c.used > c.budget {
		e := c.order.Back()
		ent := e.Value.(*stmtEntry[V])
		c.order.Remove(e)
		delete(c.entries, ent.key)
		c.used -= ent.cost
	}
	return v
}

// drop forgets statement q.
func (c *stmtCache[V]) drop(q string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[q]; ok {
		c.order.Remove(e)
		delete(c.entries, q)
		c.used -= e.Value.(*stmtEntry[V]).cost
	}
}

// stats reports the statements and bytes kept.
func (c *stmtCache[V]) stats() (n, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.used
}
