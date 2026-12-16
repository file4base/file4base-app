package fmdapi

import (
	"strings"
	"sync"
)

type recordLockKey struct {
	database string
	table    string
	rowID    string
}

// tryLockRecord acquires an exclusive in-flight write/upload lock for the given
// record and returns an idempotent release function. It returns (nil, false)
// immediately when another request already holds the record open.
func (h *Handler) tryLockRecord(database, table, rowID string) (func(), bool) {
	if h == nil || rowID == "" {
		return func() {}, true
	}
	key := recordLockKey{
		database: strings.ToLower(strings.TrimSpace(database)),
		table:    strings.ToLower(strings.TrimSpace(table)),
		rowID:    rowID,
	}
	h.locksMu.Lock()
	if h.locks == nil {
		h.locks = make(map[recordLockKey]struct{})
	}
	if _, held := h.locks[key]; held {
		h.locksMu.Unlock()
		return nil, false
	}
	h.locks[key] = struct{}{}
	h.locksMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.locksMu.Lock()
			delete(h.locks, key)
			h.locksMu.Unlock()
		})
	}, true
}
