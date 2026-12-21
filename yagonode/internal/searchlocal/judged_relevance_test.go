package searchlocal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
)

const judgedRelevanceCutoff = 10

var judgedRelevanceFloors = map[string]float64{
	"one word":            0.95,
	"two to six words":    0.92,
	"seven to nine words": 0.72,
	"ten or more words":   0.94,
	"all queries":         0.89,
}

type judgedRelevanceFixture struct {
	Documents []struct {
		URL      string   `json:"url"`
		Title    string   `json:"title"`
		Headings []string `json:"headings"`
		Text     string   `json:"text"`
		Language string   `json:"language"`
	} `json:"documents"`
	Queries []struct {
		Query    string         `json:"query"`
		Relevant map[string]int `json:"relevant"`
	} `json:"queries"`
}

type withoutTopResult struct {
	inner searchcore.Searcher
}

func (s withoutTopResult) Search(
	ctx context.Context,
	request searchcore.Request,
) (searchcore.Response, error) {
	response, err := s.inner.Search(ctx, request)
	if err != nil {
		return response, fmt.Errorf("regressed search: %w", err)
	}
	if len(response.Results) > 0 {
		response.Results = response.Results[1:]
	}

	return response, nil
}

func TestLocalRankingMeetsJudgedRelevanceFloors(t *testing.T) {
	fixture := loadJudgedRelevanceFixture(t)
	shortfalls := judgedRelevanceShortfalls(t, judgedRelevanceSearcher(t, fixture), fixture)
	if len(shortfalls) > 0 {
		t.Fatalf("judged relevance fell below its floors: %s", strings.Join(shortfalls, "; "))
	}
}

func TestJudgedRelevanceFloorsRefuseARegressedRanking(t *testing.T) {
	fixture := loadJudgedRelevanceFixture(t)
	regressed := withoutTopResult{inner: judgedRelevanceSearcher(t, fixture)}
	shortfalls := strings.Join(judgedRelevanceShortfalls(t, regressed, fixture), "; ")
	for class := range judgedRelevanceFloors {
		if !strings.Contains(shortfalls, class+" NDCG") {
			t.Errorf("the floors accepted a regressed ranking for %s: %s", class, shortfalls)
		}
	}
}

func loadJudgedRelevanceFixture(t *testing.T) judgedRelevanceFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/judged_relevance.json")
	if err != nil {
		t.Fatalf("read judged relevance fixture: %v", err)
	}
	var fixture judgedRelevanceFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode judged relevance fixture: %v", err)
	}

	return fixture
}

func judgedRelevanceSearcher(t *testing.T, fixture judgedRelevanceFixture) searchcore.Searcher {
	t.Helper()
	documents := make([]documentstore.Document, 0, len(fixture.Documents))
	for _, document := range fixture.Documents {
		documents = append(documents, documentstore.Document{
			NormalizedURL: document.URL,
			Title:         document.Title,
			Headings:      document.Headings,
			ExtractedText: document.Text,
			Language:      document.Language,
		})
	}
	index, err := searchindex.NewBleveMemoryIndex(t.Context(), storedCorpus{documents: documents})
	if err != nil {
		t.Fatalf("NewBleveMemoryIndex: %v", err)
	}

	return searchcore.NewLexicalRerankSearcher(searchlocal.NewSearcher(index))
}

func judgedRelevanceShortfalls(
	t *testing.T,
	searcher searchcore.Searcher,
	fixture judgedRelevanceFixture,
) []string {
	t.Helper()
	judgmentsByClass := make(map[string][]searcheval.Judgment, len(judgedRelevanceFloors))
	for _, query := range fixture.Queries {
		judgment := searcheval.Judgment{Query: query.Query, Relevant: query.Relevant}
		class := queryLengthClass(query.Query)
		judgmentsByClass[class] = append(judgmentsByClass[class], judgment)
		judgmentsByClass["all queries"] = append(judgmentsByClass["all queries"], judgment)
	}
	var shortfalls []string
	for class, floor := range judgedRelevanceFloors {
		report, err := searcheval.Evaluate(
			t.Context(),
			searcher,
			judgmentsByClass[class],
			judgedRelevanceCutoff,
		)
		if err != nil {
			t.Fatalf("evaluate %s: %v", class, err)
		}
		t.Logf("%s: %d queries, mean NDCG@%d = %.4f, per query %v",
			class, len(judgmentsByClass[class]), report.K, report.Mean, report.PerQuery)
		if len(judgmentsByClass[class]) == 0 || report.Mean < floor {
			shortfalls = append(shortfalls, fmt.Sprintf("%s NDCG@%d = %.4f below %.2f",
				class, report.K, report.Mean, floor))
		}
	}

	return shortfalls
}

func queryLengthClass(query string) string {
	switch words := len(strings.Fields(query)); {
	case words == 1:
		return "one word"
	case words <= 6:
		return "two to six words"
	case words <= 9:
		return "seven to nine words"
	default:
		return "ten or more words"
	}
}
