package searchindex

type innerIndexChange struct {
	version   uint64
	versioned bool
}

func (c *CachedSearchIndex) innerChangeVersion() innerIndexChange {
	source, ok := c.inner.(IndexChangeVersionSource)
	if !ok {
		return innerIndexChange{}
	}

	return innerIndexChange{version: source.ChangeVersion(), versioned: true}
}

func (c *CachedSearchIndex) cacheGeneration() uint64 {
	return c.generation + c.innerChangeVersion().version
}

func (c *CachedSearchIndex) invalidateAfterChange(before innerIndexChange) {
	if before.versioned && c.innerChangeVersion().version == before.version {
		return
	}
	c.invalidate()
}
