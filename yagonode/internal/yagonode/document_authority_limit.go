package yagonode

import (
	"container/heap"
	"sort"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
)

type authorityCitationQueue []hostrank.Citation

func (q authorityCitationQueue) Len() int           { return len(q) }
func (q authorityCitationQueue) Less(i, j int) bool { return q[i].TargetURL > q[j].TargetURL }
func (q authorityCitationQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *authorityCitationQueue) Push(value any)    { *q = append(*q, value.(hostrank.Citation)) }
func (q *authorityCitationQueue) Pop() any {
	last := len(*q) - 1
	value := (*q)[last]
	*q = (*q)[:last]
	return value
}

func boundedDocumentAuthorityCitations(document documentstore.Document) ([]hostrank.Citation, int) {
	return selectDocumentAuthorityCitations(document, maximumDocumentAuthorityLinks)
}

func selectDocumentAuthorityCitations(
	document documentstore.Document,
	limit int,
) ([]hostrank.Citation, int) {
	var selected authorityCitationQueue
	dropped := 0
	visitDocumentAuthorityCitations(document, func(citation hostrank.Citation) {
		if len(selected) == limit {
			dropped++
			if citation.TargetURL >= selected[0].TargetURL {
				return
			}
			heap.Pop(&selected)
		}
		heap.Push(&selected, citation)
	})
	sort.Slice(
		selected,
		func(i, j int) bool { return selected[i].TargetURL < selected[j].TargetURL },
	)
	return selected, dropped
}
