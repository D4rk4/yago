package yagonode

import (
	"math"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
)

func TestDiskIndexAppliesRepeatedQualityOnce(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	text := strings.Repeat("The valve pressure is stable and the sensor is ready. ", 5) +
		"A technician checks the circuit before the next test. " +
		"Each measurement includes a timestamp and an independent reading from another calibrated instrument."
	url := "https://example.org/page"
	if got := node.submit(t, qualityPage(url, "", text)); got != "admitted" {
		t.Fatalf("page outcome = %q", got)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found || !document.ContentQuality.Known {
		t.Fatalf("quality = %#v, found = %t, error = %v", document.ContentQuality, found, err)
	}
	if len(node.observer.demotions) != 1 || node.observer.demotions[0] != "repetition" {
		t.Fatalf("reduction causes = %v, want repetition", node.observer.demotions)
	}
	assertOneQualityContribution(t, node, "valve", document.ContentQuality.Score)
}

func assertOneQualityContribution(
	t *testing.T,
	node *qualityIntakeNode,
	query string,
	quality float64,
) {
	t.Helper()
	raw, err := node.index.Search(
		t.Context(),
		searchindex.SearchRequest{Query: query, MaxResults: 10},
	)
	if err != nil || len(raw.Results) != 1 {
		t.Fatalf("raw results = %#v, error = %v", raw.Results, err)
	}
	const weight = 0.2
	searcher := searchlocal.NewSearcherWithWeights(node.index, func() searchindex.RankingWeights {
		return searchindex.RankingWeights{Quality: weight}
	})
	result, err := searcher.Search(t.Context(), searchcore.Request{Query: query})
	if err != nil || len(result.Results) != 1 {
		t.Fatalf("results = %#v, error = %v", result.Results, err)
	}
	want := raw.Results[0].Score * (1 + weight*quality)
	if got := result.Results[0].Score; math.Abs(got-want) > 1e-12 {
		t.Fatalf("score = %v, want one quality contribution %v", got, want)
	}
}

func TestRelevantStructuredPageRanksAboveCleanDistractor(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	for _, source := range []struct{ url, title, text string }{
		{"https://example.org/relevant", "Station pressure measurements", "Station A records a steady pressure of 31 units. Station B records a steady pressure of 33 units. " +
			"Station C records a steady pressure of 34 units. Station D records a steady pressure of 38 units. " +
			"Station E records a steady pressure of 41 units. Station F records a steady pressure of 44 units. " +
			"Station G records a steady pressure of 47 units. Station H records a steady pressure of 52 units."},
		{"https://example.org/distractor", "Station garden notes", "The gardener measured the pressure in a pipe at the station. The soil retained water after several quiet days under a cloudy sky."},
	} {
		if got := node.submit(
			t,
			qualityPage(source.url, source.title, source.text),
		); got != "admitted" {
			t.Fatalf("%s outcome = %q", source.url, got)
		}
	}
	weights := searchindex.DefaultRankingWeights()
	searcher := searchlocal.NewSearcherWithWeights(
		node.index,
		func() searchindex.RankingWeights { return weights },
	)
	result, err := searcher.Search(
		t.Context(),
		searchcore.Request{Query: "station steady pressure"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 2 || result.Results[0].URL != "https://example.org/relevant" {
		t.Fatalf("ranking = %#v", result.Results)
	}
}

func TestOneSoftQualitySignHasOneRankingContribution(t *testing.T) {
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	text := "linux kernel driver module compile firmware bootloader chipset router firewall gateway payload buffer register opcode syscall mmap vector matrix tensor"
	url := "https://example.org/page"
	if got := node.submit(t, qualityPage(url, "", text)); got != "admitted" {
		t.Fatalf("technical page outcome = %q", got)
	}
	document, found, err := node.directory.Document(t.Context(), url)
	evidence := document.ContentQuality
	if err != nil || !found || !evidence.Known || evidence.Score >= 0 ||
		evidence.SymbolFraction != 0 || evidence.AlphabeticFraction != 1 {
		t.Fatalf("quality = %#v, found = %t, error = %v", evidence, found, err)
	}
	assertOneQualityContribution(t, node, "kernel", evidence.Score)
}
