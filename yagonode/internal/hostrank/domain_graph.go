package hostrank

const MaximumSourcePagesPerDomain = 8

type DomainEdge struct {
	Source    uint32
	Target    uint32
	FullPages uint8
	WeakPages uint8
}

type DomainGraph struct {
	Domains []string
	Edges   []DomainEdge
}
