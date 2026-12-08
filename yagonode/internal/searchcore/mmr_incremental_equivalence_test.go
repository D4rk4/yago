package searchcore

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestMarginalRelevanceMatchesFullPickedSetComparison(t *testing.T) {
	random := rand.New(rand.NewPCG(278, 91))
	for trial := range 900 {
		results := randomDiversityResults(random, 3+random.IntN(mmrWindow+8))
		want := fullComparisonMarginalRelevance(slices.Clone(results))
		got := rerankMarginalRelevance(slices.Clone(results))
		if !slices.EqualFunc(
			got,
			want,
			func(left, right Result) bool { return left.URL == right.URL },
		) {
			t.Fatalf("trial %d order = %v, want %v", trial, resultURLs(got), resultURLs(want))
		}
	}
}

func BenchmarkMarginalRelevanceWindow(b *testing.B) {
	random := rand.New(rand.NewPCG(278, 93))
	results := randomDiversityResults(random, mmrWindow)
	b.ReportAllocs()
	for b.Loop() {
		rerankMarginalRelevance(slices.Clone(results))
	}
}

func randomDiversityResults(random *rand.Rand, size int) []Result {
	vocabulary := make([]string, 24)
	for index := range vocabulary {
		vocabulary[index] = fmt.Sprintf("term%02d", index)
	}
	results := make([]Result, size)
	for index := range results {
		results[index] = Result{
			URL:     fmt.Sprintf("https://site%d.example/%d", random.IntN(6), index),
			Title:   randomDiversityText(random, vocabulary, 2+random.IntN(5)),
			Snippet: randomDiversityText(random, vocabulary, random.IntN(12)),
			Score:   float64(random.IntN(5)) / 4,
		}
		if random.IntN(3) == 0 {
			results[index].diversityRelevance = random.Float64()
			results[index].diversityRelevanceSet = true
		}
	}

	return results
}

func randomDiversityText(random *rand.Rand, vocabulary []string, words int) string {
	text := ""
	for range words {
		text += vocabulary[random.IntN(len(vocabulary))] + " "
	}

	return text
}

func fullComparisonMarginalRelevance(results []Result) []Result {
	window := min(len(results), mmrWindow)
	if window < 3 {
		return results
	}
	top := results[:window]
	tokens := make([]map[string]bool, window)
	for index, result := range top {
		tokens[index] = tokenSet(result.Title + " " + result.Snippet)
	}
	scale := resultDiversityRelevance(top[0])
	if scale <= 0 {
		scale = 1
	}
	picked := make([]Result, 0, window)
	pickedTokens := make([]map[string]bool, 0, window)
	remaining := make([]int, window)
	for index := range remaining {
		remaining[index] = index
	}
	for len(remaining) > 0 {
		best, bestValue := 0, 0.0
		for position, candidate := range remaining {
			closest := 0.0
			for _, chosen := range pickedTokens {
				closest = max(closest, jaccard(tokens[candidate], chosen))
			}
			value := mmrValue(top[candidate], closest, scale)
			if position == 0 || value > bestValue {
				best, bestValue = position, value
			}
		}
		picked = append(picked, top[remaining[best]])
		pickedTokens = append(pickedTokens, tokens[remaining[best]])
		remaining = append(remaining[:best], remaining[best+1:]...)
	}

	return append(picked, results[window:]...)
}

func resultURLs(results []Result) []string {
	urls := make([]string, len(results))
	for index, result := range results {
		urls[index] = result.URL
	}

	return urls
}
