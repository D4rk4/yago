package searchindex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func relaxedEvidenceRequest() SearchRequest {
	return SearchRequest{
		Query: "alpha beta gamma", Terms: []string{"alpha", "beta", "gamma"}, Relaxed: true,
	}
}

func relaxedCandidates(count int) []SearchResult {
	candidates := make([]SearchResult, count)
	for index := range candidates {
		candidates[index] = SearchResult{
			DocumentID: fmt.Sprintf("doc-%03d", index), RelaxedRank: index + 1,
		}
	}

	return candidates
}

func documentProvingFrom(first int) func(int) (documentstore.Document, bool, error) {
	return func(index int) (documentstore.Document, bool, error) {
		if index < first {
			return documentstore.Document{ExtractedText: "unrelated"}, true, nil
		}

		return documentstore.Document{ExtractedText: "alpha nearby beta"}, true, nil
	}
}

func provenEvidence(results []SearchResult) []SearchResult {
	return slices.DeleteFunc(slices.Clone(results), func(result SearchResult) bool {
		return !result.EvidenceReady
	})
}

func TestSearchEvidenceStopsAfterMinimumWhenNoRelaxedTailRemains(t *testing.T) {
	candidates := relaxedCandidates(40)
	for index := maximumSearchEvidenceResults; index < len(candidates); index++ {
		candidates[index].StrictRank = index + 1
	}
	loads := 0
	enriched, err := searchEvidenceResults(
		t.Context(), relaxedEvidenceRequest(), candidates,
		func(index int) (documentstore.Document, bool, error) {
			loads++
			return documentstore.Document{ExtractedText: "alpha nearby beta"}, index == 0, nil
		},
	)
	if err != nil || loads != minimumSearchEvidenceCandidates || len(enriched) != 11 {
		t.Fatalf("loads = %d, kept = %d, error = %v", loads, len(enriched), err)
	}
	if enriched[0].DocumentID != candidates[0].DocumentID ||
		enriched[len(enriched)-1].DocumentID != candidates[len(candidates)-1].DocumentID {
		t.Fatalf("unexpected first or last candidate")
	}
}

func TestSearchEvidenceDepthStopsAtTenProvenRows(t *testing.T) {
	candidates := relaxedCandidates(40)
	request := relaxedEvidenceRequest()
	if searchEvidenceDepthReached(request, candidates, 30, 9) {
		t.Fatal("nine proven rows must not stop a remaining relaxed tail")
	}
	if !searchEvidenceDepthReached(request, candidates, 30, 10) {
		t.Fatal("ten proven rows must stop a remaining relaxed tail")
	}
}

func TestSearchEvidenceChecksFurtherGroupsUntilTenRowsAreKept(t *testing.T) {
	for _, test := range []struct {
		name                            string
		candidates, proven, loads, kept int
	}{
		{"row at position 11", 11, 10, 11, 1},
		{"ten rows in the first group", 100, 0, 30, 30},
		{"tenth row in the second group", 100, 9, 30, 21},
		{"ten rows at the end of the second group", 100, 10, 30, 20},
		{"row at position 50", 100, 49, 50, 1},
		{"no row before the candidate limit", 100, 50, 50, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			loads := 0
			proving := documentProvingFrom(test.proven)
			enriched, err := searchEvidenceResults(
				t.Context(),
				relaxedEvidenceRequest(),
				relaxedCandidates(test.candidates),
				func(index int) (documentstore.Document, bool, error) {
					loads++

					return proving(index)
				},
			)
			kept := len(provenEvidence(enriched))
			if err != nil || loads != test.loads || kept != test.kept ||
				len(enriched)-kept != test.candidates-loads {
				t.Fatalf("loads = %d, kept = %d of %d, error = %v", loads, kept, len(enriched), err)
			}
		})
	}
}

func TestSearchEvidenceKeepsProvenRowsWhenTheStageTimeEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	proving := documentProvingFrom(9)
	enriched, err := searchEvidenceResults(
		ctx, relaxedEvidenceRequest(), relaxedCandidates(100),
		func(index int) (documentstore.Document, bool, error) {
			if index == 14 {
				cancel()

				return documentstore.Document{}, false, ctx.Err()
			}

			return proving(index)
		},
	)
	proven := provenEvidence(enriched)
	if err != nil || len(enriched) != 91 || len(proven) != 5 || proven[4].DocumentID != "doc-013" {
		t.Fatalf("results = %#v, error = %v", enriched, err)
	}
}

func TestSearchEvidenceBoostsEveryProvenQuotedPhrase(t *testing.T) {
	candidates := relaxedCandidates(20)
	for index := range candidates {
		candidates[index].Score = 1
	}
	req := relaxedEvidenceRequest()
	req.Phrases = []string{"alpha beta"}
	enriched, err := searchEvidenceResults(
		t.Context(), req, candidates,
		func(index int) (documentstore.Document, bool, error) {
			text := "alpha nearby beta"
			switch index {
			case 0:
				text = "unrelated"
			case 19:
				text = "alpha beta"
			}

			return documentstore.Document{ExtractedText: text}, true, nil
		},
	)
	if err != nil || len(enriched) != 19 || enriched[0].DocumentID != "doc-019" {
		t.Fatalf("results = %#v, error = %v", enriched, err)
	}
}

func TestStrictMatchStaysAheadOfABoostedRelaxedMatch(t *testing.T) {
	for name, boost := range map[string]func(*SearchRequest){
		"quoted phrase":  func(req *SearchRequest) { req.Phrases = []string{"alpha beta"} },
		"word positions": func(req *SearchRequest) { req.IncludePositions = true },
	} {
		t.Run(name, func(t *testing.T) {
			candidates := relaxedCandidates(11)
			for index := range candidates {
				candidates[index].Score = 1
			}
			candidates[0].StrictRank = 1
			req := relaxedEvidenceRequest()
			boost(&req)
			enriched, err := searchEvidenceResults(
				t.Context(), req, candidates,
				func(index int) (documentstore.Document, bool, error) {
					text := "unrelated"
					switch index {
					case 0:
						text = "alpha one two three beta four five six gamma"
					case 10:
						text = "alpha beta gamma"
					}

					return documentstore.Document{ExtractedText: text}, true, nil
				},
			)
			if err != nil || len(enriched) != 2 || enriched[0].DocumentID != "doc-000" ||
				enriched[1].Score <= enriched[0].Score {
				t.Fatalf("results = %#v, error = %v", enriched, err)
			}
		})
	}
}

func TestSearchEvidenceReadsEachGroupOfDocumentsOnce(t *testing.T) {
	candidates := relaxedCandidates(25)
	directory := &evidenceDocumentSetDirectory{documents: map[string]documentstore.Document{
		candidates[24].DocumentID: {ExtractedText: "alpha nearby beta"},
	}}
	index := &BleveDiskIndex{documents: directory}
	enriched, err := index.SearchEvidence(t.Context(), relaxedEvidenceRequest(), candidates)
	if err != nil || len(enriched) != 1 ||
		enriched[0].DocumentID != candidates[24].DocumentID {
		t.Fatalf("results = %#v, error = %v", enriched, err)
	}
	last := []string{"doc-020", "doc-021", "doc-022", "doc-023", "doc-024"}
	if directory.setReads != 3 || directory.individualReads != 0 ||
		!slices.Equal(directory.requested, last) {
		t.Fatalf("reads = %d, last group = %v", directory.setReads, directory.requested)
	}
}

func TestSearchEvidenceReportsAFailedLaterGroup(t *testing.T) {
	failure := errors.New("document set unavailable")
	directory := &evidenceDocumentSetDirectory{failLaterReads: failure}
	index := &BleveDiskIndex{documents: directory}
	_, err := index.SearchEvidence(
		t.Context(), relaxedEvidenceRequest(), relaxedCandidates(11),
	)
	if !errors.Is(err, failure) || directory.setReads != 2 {
		t.Fatalf("reads = %d, error = %v", directory.setReads, err)
	}
}
