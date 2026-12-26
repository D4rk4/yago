package searcheval

func judgedShare(candidates []RankedCandidate, judgment CanonicalJudgment, cutoff int) float64 {
	window := candidates[:min(len(candidates), cutoff)]
	if len(window) == 0 {
		return 0
	}
	judged := 0
	for _, candidate := range window {
		if _, present := judgment.RelevantClusters[candidateCluster(candidate)]; present {
			judged++
		}
	}

	return float64(judged) / float64(len(window))
}
