package websearch

func attributedToEngine(results []Result, backend engine) []Result {
	for index := range results {
		results[index].Engine = backend.name
	}

	return results
}
