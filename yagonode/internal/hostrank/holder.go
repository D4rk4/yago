package hostrank

import "sync/atomic"

// Holder serves the current host authority table atomically, so search requests
// read the live table without locking while a background refresh recomputes it.
type Holder struct {
	current atomic.Pointer[authorityTable]
}

// NewHolder returns a holder with no table until the first Store.
func NewHolder() *Holder {
	return &Holder{}
}

// Current returns the live authority table, or nil before the first publication.
func (h *Holder) Current() AuthorityTable {
	return h.current.Load()
}

// Store atomically publishes a freshly computed authority table.
func (h *Holder) Store(table AuthorityTable) {
	h.current.Store(table)
}
