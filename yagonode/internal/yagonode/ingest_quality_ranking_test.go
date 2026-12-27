package yagonode

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
)

type qualityJudgedFixture struct {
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

func readQualityJudgments(t *testing.T) qualityJudgedFixture {
	t.Helper()
	data, err := os.ReadFile("../searchlocal/testdata/judged_relevance.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture qualityJudgedFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestIngestQualityRankingOnDisk(t *testing.T) {
	fixture := readQualityJudgments(t)
	node := openQualityIntakeNode(t)
	node.start(t, node.receiver)
	admitted := make(map[string]bool)
	rules := map[string]int{}
	for _, source := range fixture.Documents {
		batch := qualityPage(source.URL, source.Title, source.Text)
		batch.Document.Headings = source.Headings
		batch.Document.Language = source.Language
		outcome := node.submit(t, batch)
		if outcome != "admitted" {
			rules[outcome]++
			continue
		}
		admitted[source.URL] = true
	}
	judgments, pairs, retained, emptyQueries := qualityJudgments(fixture, admitted)
	weights := searchindex.DefaultRankingWeights()
	searcher := searchcore.NewLexicalRerankSearcher(searchlocal.NewSearcherWithWeights(
		node.index, func() searchindex.RankingWeights { return weights },
	))
	report, err := searcheval.Evaluate(t.Context(), searcher, judgments, 10)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("documents=%d/%d pairs=%d/%d empty_queries=%d/%d ndcg@10=%.5f refusals=%v",
		len(admitted), len(fixture.Documents), retained, pairs, emptyQueries,
		len(fixture.Queries), report.Mean, rules)
	if retained != pairs || emptyQueries != 0 {
		t.Error("the intake gate lost judged answers")
	}
}

func qualityJudgments(
	fixture qualityJudgedFixture, admitted map[string]bool,
) ([]searcheval.Judgment, int, int, int) {
	judgments := make([]searcheval.Judgment, 0, len(fixture.Queries))
	pairs, retained, emptyQueries := 0, 0, 0
	for _, query := range fixture.Queries {
		judgments = append(
			judgments,
			searcheval.Judgment{Query: query.Query, Relevant: query.Relevant},
		)
		survivors := 0
		for url, grade := range query.Relevant {
			if grade > 0 {
				pairs++
				if admitted[url] {
					retained++
					survivors++
				}
			}
		}
		if survivors == 0 {
			emptyQueries++
		}
	}
	return judgments, pairs, retained, emptyQueries
}
