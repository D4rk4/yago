package searchindex

import (
	"slices"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestSafeSearchRefusesAnUnratedPeerCopy(t *testing.T) {
	documents := []documentstore.Document{
		ratedPeerCopy("https://copy.example/unrated", documentstore.SafetyUnknown),
		ratedPeerCopy("https://copy.example/general", documentstore.SafetyGeneral),
		{
			NormalizedURL: "https://page.example/unrated", Title: "amber lantern",
			FetchedAt: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC),
		},
	}
	safe := []string{"https://copy.example/general", "https://page.example/unrated"}
	complete := append(slices.Clone(safe), "https://copy.example/unrated")
	slices.Sort(complete)
	for backend, index := range memoryAndDiskIndexes(t, documents) {
		t.Run(backend, func(t *testing.T) {
			requireAnswerAddresses(t, index, SearchRequest{SafeSearch: true}, safe)
			requireAnswerAddresses(
				t, index, SearchRequest{SafeSearch: true, CandidateOnly: true}, safe,
			)
			requireAnswerAddresses(t, index, SearchRequest{}, complete)
		})
	}
}

func ratedPeerCopy(address string, rating documentstore.SafetyRating) documentstore.Document {
	return documentstore.Document{
		NormalizedURL: address, Title: "amber lantern",
		Origin:         documentstore.ContentOriginPeer,
		PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
		ContentSafety:  documentstore.ContentSafetyEvidence{Rating: rating},
	}
}

func memoryAndDiskIndexes(
	t *testing.T,
	documents []documentstore.Document,
) map[string]SearchIndex {
	t.Helper()
	memory, err := NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memory.Close() })
	directory := newFakeDocumentDirectory(documents...)
	disk, err := NewBleveDiskIndex(t.Context(), t.TempDir(), directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	indexes := map[string]SearchIndex{"memory": memory, "disk": disk}
	for backend, index := range indexes {
		for _, document := range documents {
			if err := index.Index(t.Context(), document); err != nil {
				t.Fatalf("%s: %v", backend, err)
			}
		}
	}

	return indexes
}

func requireAnswerAddresses(
	t *testing.T,
	index SearchIndex,
	request SearchRequest,
	want []string,
) {
	t.Helper()
	request.Query, request.MaxResults = "amber lantern", 10
	answer, err := index.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	addresses := make([]string, 0, len(answer.Results))
	for _, result := range answer.Results {
		addresses = append(addresses, result.URL)
	}
	slices.Sort(addresses)
	if answer.Total != len(want) || !slices.Equal(addresses, want) {
		t.Fatalf("total %d and pages %v, want pages %v", answer.Total, addresses, want)
	}
}
