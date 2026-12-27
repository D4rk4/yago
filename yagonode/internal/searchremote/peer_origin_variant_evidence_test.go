package searchremote

import (
	"math"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestVariantPeerEvidenceCountsDistinctSuppliers(t *testing.T) {
	const (
		a = "hash:AAAAAAAAAAAA"
		b = "hash:BBBBBBBBBBBB"
		c = "hash:CCCCCCCCCCCC"
	)
	for _, tc := range []struct {
		name                        string
		first, second               []string
		firstCount, secondCount     float64
		firstSupport, secondSupport float64
		wantCount, wantSupport      float64
	}{
		{"same", []string{a}, []string{a}, 1, 1, 1, 1, 1, 1},
		{"independent", []string{a}, []string{b}, 1, 1, 1, 1, 2, 2},
		{"partial overlap", []string{a, b}, []string{a, c}, 2, 2, 2, 2, 3, 3},
		{"unequal weights", []string{a}, []string{b}, 1, 1, 0.25, 0.75, 2, 1.5},
		{"larger source count wins", []string{a, b}, []string{c}, 2, 1, 0.8, 1, 3, 1.2},
		{"unknown supplier may match known supplier", []string{a}, []string{a, b}, 2, 2, 2, 2, 2, 2},
		{"equal evidence uses more identified suppliers", []string{a}, []string{b, c}, 2, 2, 1, 1, 3, 1.5},
		{"unknown identities add no votes", nil, nil, 2, 1, 1.5, 0.8, 2, 1.5},
		{"known identity beyond anonymous pass", nil, []string{a}, 2, 1, 1.5, 0.8, 3, 2.25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := variantPeerResult(tc.first, tc.firstCount, tc.firstSupport)
			second := variantPeerResult(tc.second, tc.secondCount, tc.secondSupport)
			for _, rankings := range [][][]searchcore.Result{{{first}, {second}}, {{second}, {first}}} {
				fused := fuseRemoteVariantRankings(rankings)
				if len(fused) != 1 || fused[0].Score != 2*searchcore.ReciprocalRankContribution(1) {
					t.Fatalf("fused = %#v", fused)
				}
				for signal, want := range map[searchcore.RankingSignal]float64{
					searchcore.SignalSourceCount: tc.wantCount,
					searchcore.SignalPeerSupport: tc.wantSupport,
				} {
					if got, known := fused[0].Evidence.Value(
						signal,
					); !known ||
						math.Abs(got-want) > 1e-12 {
						t.Errorf("%s = %v/%t, want %v", signal.Name(), got, known, want)
					}
				}
			}
		})
	}
}

func TestVariantPeerEvidencePreservesRankingScoreAndOrder(t *testing.T) {
	a := variantPeerResult([]string{"hash:AAAAAAAAAAAA"}, 1, 0.25)
	b := variantPeerResult([]string{"hash:BBBBBBBBBBBB"}, 1, 0.75)
	leader := searchcore.Result{URL: "https://example.test/leader", Source: searchcore.SourceRemote}
	tail := searchcore.Result{URL: "https://example.test/tail", Source: searchcore.SourceRemote}
	rankings := [][]searchcore.Result{{leader, a, tail}, {leader, tail, b}}
	before := searchcore.FuseRankingPasses(rankings...)
	after := fuseRemoteVariantRankings(rankings)
	if len(after) != len(before) {
		t.Fatalf("results = %#v, want %d rows", after, len(before))
	}
	for index := range before {
		if after[index].URL != before[index].URL || after[index].Score != before[index].Score {
			t.Errorf(
				"rank %d = %s/%v, want %s/%v",
				index,
				after[index].URL,
				after[index].Score,
				before[index].URL,
				before[index].Score,
			)
		}
	}
	if !slices.Equal([]string{after[0].URL, after[1].URL, after[2].URL}, []string{
		"https://example.test/leader", "https://example.test/amber", "https://example.test/tail",
	}) {
		t.Fatalf("result order = %#v", after)
	}
	if got, _ := after[1].Evidence.Value(searchcore.SignalPeerSupport); got != 1.5 {
		t.Errorf("support = %v, want 1.5", got)
	}
}

func variantPeerResult(identities []string, count, support float64) searchcore.Result {
	return searchcore.Result{
		URL:            "https://example.test/amber",
		Source:         searchcore.SourceRemote,
		PeerIdentities: identities,
		Evidence: searchcore.NewRankingEvidence(
			searchcore.RankingSignalValue{Signal: searchcore.SignalSourceCount, Value: count},
			searchcore.RankingSignalValue{Signal: searchcore.SignalPeerSupport, Value: support},
		),
	}
}
