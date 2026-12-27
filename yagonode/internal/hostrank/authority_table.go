package hostrank

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

type AuthorityTable = *authorityTable

type AuthorityEntry struct {
	Domain   string
	Evidence AuthorityEvidence
}

type authorityTable struct {
	domains  string
	ends     []uint32
	evidence []AuthorityEvidence
}

func EmptyAuthorityTable() AuthorityTable {
	return &authorityTable{}
}

func NewSortedAuthorityTable(
	domains []string,
	evidence []AuthorityEvidence,
) (AuthorityTable, error) {
	if len(domains) != len(evidence) {
		return nil, fmt.Errorf("authority domains and evidence differ in length")
	}
	return buildAuthorityTable(len(domains), func(index int) AuthorityEntry {
		return AuthorityEntry{Domain: domains[index], Evidence: evidence[index]}
	})
}

func NewAuthorityTable(entries []AuthorityEntry) (AuthorityTable, error) {
	ordered := slices.Clone(entries)
	sort.Slice(ordered, func(left, right int) bool {
		return ordered[left].Domain < ordered[right].Domain
	})
	return buildAuthorityTable(
		len(ordered),
		func(index int) AuthorityEntry { return ordered[index] },
	)
}

func buildAuthorityTable(length int, entry func(int) AuthorityEntry) (AuthorityTable, error) {
	if length == 0 {
		return EmptyAuthorityTable(), nil
	}
	bytes, err := authorityNameBytes(length, entry)
	if err != nil {
		return nil, err
	}
	var names strings.Builder
	names.Grow(int(bytes))
	table := &authorityTable{
		ends:     make([]uint32, length),
		evidence: make([]AuthorityEvidence, length),
	}
	for index := range length {
		value := entry(index)
		names.WriteString(value.Domain)
		table.ends[index] = uint32(names.Len())
		table.evidence[index] = value.Evidence
	}
	table.domains = names.String()
	return table, nil
}

func authorityNameBytes(length int, entry func(int) AuthorityEntry) (uint64, error) {
	bytes := uint64(0)
	for index := range length {
		domain := entry(index).Domain
		if index > 0 && entry(index-1).Domain >= domain {
			return 0, fmt.Errorf("authority domains are not strictly ordered")
		}
		bytes += uint64(len(domain))
		if bytes > math.MaxUint32 {
			return 0, fmt.Errorf("authority domain names exceed the size limit")
		}
	}
	return bytes, nil
}

func (t *authorityTable) Len() int {
	if t == nil {
		return 0
	}
	return len(t.ends)
}

func (t *authorityTable) domain(index int) string {
	start := uint32(0)
	if index > 0 {
		start = t.ends[index-1]
	}
	return t.domains[start:t.ends[index]]
}

func (t *authorityTable) Lookup(domain string) (AuthorityEvidence, bool) {
	index := sort.Search(t.Len(), func(index int) bool { return t.domain(index) >= domain })
	if index == t.Len() || t.domain(index) != domain {
		return AuthorityEvidence{}, false
	}
	return t.evidence[index], true
}

func (t *authorityTable) Rank(domain string) float64 {
	evidence, _ := t.Lookup(domain)
	return evidence.Score
}

func (t *authorityTable) Confidence(domain string) float64 {
	evidence, _ := t.Lookup(domain)
	return evidence.Confidence
}

func (t *authorityTable) Each(visit func(string, AuthorityEvidence)) {
	for index := range t.Len() {
		visit(t.domain(index), t.evidence[index])
	}
}

func (t *authorityTable) MarshalJSON() ([]byte, error) {
	entries := make(map[string]AuthorityEvidence, t.Len())
	t.Each(func(domain string, evidence AuthorityEvidence) { entries[domain] = evidence })
	encoded, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("encode authority table: %w", err)
	}
	return encoded, nil
}

func DecodeAuthorityTableJSON(data []byte) (AuthorityTable, error) {
	var values map[string]AuthorityEvidence
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("decode authority table: %w", err)
	}
	if values == nil {
		return nil, nil
	}
	entries := make([]AuthorityEntry, 0, len(values))
	for domain, evidence := range values {
		entries = append(entries, AuthorityEntry{Domain: domain, Evidence: evidence})
	}
	return NewAuthorityTable(entries)
}
