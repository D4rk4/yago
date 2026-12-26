package searchindex

import "cmp"

func strictMatchesThenScore(left, right SearchResult) int {
	return cmp.Or(
		cmp.Compare(min(1, right.StrictRank), min(1, left.StrictRank)),
		cmp.Compare(right.Score, left.Score),
	)
}
