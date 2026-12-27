package searchcore

func FuseRankingPasses(lists ...[]Result) []Result {
	fused := FuseByReciprocalRank(lists...)
	sources := make(map[string]float64, len(fused))
	for _, list := range lists {
		for _, result := range list {
			value, known := result.Evidence.Value(SignalSourceCount)
			if !known {
				value = 1
			}
			key := resultIdentity(result)
			sources[key] = max(sources[key], value)
		}
	}
	for index := range fused {
		fused[index].Evidence = fused[index].Evidence.With(
			SignalSourceCount,
			sources[resultIdentity(fused[index])],
		)
	}
	return fused
}
