package searchcore

import (
	"fmt"
	"math/rand" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used -- seeded PRNG for a reproducible differential test, not security-sensitive
	"reflect"
	"testing"
)

func TestFederatedPageListsMatchBaseFusion(t *testing.T) {
	random := rand.New(rand.NewSource(41))
	for trial := 0; trial < 500; trial++ {
		var local, remote []Result
		for branch := range 2 {
			length := random.Intn(32)
			for range length {
				row := Result{
					URL:    fmt.Sprintf("https://example.test/%d", random.Intn(40)),
					Title:  fmt.Sprintf("row-%d-%d", trial, branch),
					Source: SourceLocal,
					Origin: ContentOriginPage,
					Evidence: NewRankingEvidence(
						RankingSignalValue{Signal: SignalTitleScore, Value: 7},
					),
				}
				if branch == 0 {
					local = append(local, row)
				} else {
					row.Source = SourceRemote
					row.Origin = ""
					row.Evidence = row.Evidence.With(SignalPeerSupport, 2)
					remote = append(remote, row)
				}
			}
		}
		want := FuseByReciprocalRank(local, remote)
		got := fuseFederatedOrigins(local, remote, false)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("trial %d differs from base fusion\ngot: %#v\nwant: %#v", trial, got, want)
		}
	}
}
