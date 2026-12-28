package searchindex

import "sync/atomic"

type IndexChangeVersionSource interface {
	ChangeVersion() uint64
}

type indexChangeVersion struct {
	attemptedWrites atomic.Uint64
}

func (version *indexChangeVersion) ChangeVersion() uint64 {
	return version.attemptedWrites.Load()
}

func (version *indexChangeVersion) recordWrite() func() {
	version.attemptedWrites.Add(1)
	return func() { version.attemptedWrites.Add(1) }
}
