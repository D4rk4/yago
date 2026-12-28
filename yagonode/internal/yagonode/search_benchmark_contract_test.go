package yagonode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/contentprior"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/yacysearch"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
)

type benchmarkWeightProbe struct {
	searchindex.SearchIndex
	request atomic.Pointer[searchindex.SearchRequest]
}

func (probe *benchmarkWeightProbe) Search(
	_ context.Context, request searchindex.SearchRequest,
) (searchindex.SearchResultSet, error) {
	probe.request.Store(&request)
	return searchindex.SearchResultSet{}, nil
}

func TestSearchBenchmarkDefaultRankingWeights(t *testing.T) {
	probe := &benchmarkWeightProbe{}
	index := &benchmarkIndex{CachedSearchIndex: searchindex.NewCachedSearchIndex(probe, 0)}
	identity := benchmarkIdentity("weights")
	sources := &benchmarkRecordedSources{answers: benchmarkAnswers{identity: {}}}
	sources.present.Store(&identity)
	public := benchmarkPublic{index: index, directory: &benchmarkDirectory{}, sources: sources}
	public = public.mount(nil, benchmarkWebClient(sources, nil), "local")
	public.page(t, searchbenchmark.JudgedQuery{Query: "amber fixture"}, "local", 0)
	request := probe.request.Load()
	if request == nil || request.Weights != searchindex.DefaultRankingWeights() {
		t.Fatalf("index request = %#v, want default ranking weights", request)
	}
}

func TestSearchBenchmarkStoredQuality(t *testing.T) {
	vault, err := shardvault.Open(filepath.Join(t.TempDir(), "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Close() }()
	directory, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	source := loadBenchmarkSet(t).Documents[0]
	evidence := contentprior.Analyze(source.Text)
	if !evidence.Known {
		t.Fatal("fixture quality is unknown")
	}
	want := documentstore.ContentQualityEvidence{
		Known:                evidence.Known,
		Score:                evidence.Score,
		FunctionWordFraction: evidence.FunctionWordFraction,
		SymbolFraction:       evidence.SymbolFraction,
		AlphabeticFraction:   evidence.AlphabeticFraction,
		UniqueTokenFraction:  evidence.UniqueTokenFraction,
		SpamRisk:             evidence.SpamRisk,
	}
	receipt, err := receiver.Receive(
		t.Context(),
		[]documentstore.Document{benchmarkDocument(source)},
	)
	if err != nil || receipt.Stored != 1 {
		t.Fatalf("store local document: stored=%d error=%v", receipt.Stored, err)
	}
	stored, found, err := directory.Document(t.Context(), source.URL)
	if err != nil || !found || stored.ContentQuality != want {
		t.Fatalf(
			"stored quality = %#v, want %#v, found=%t error=%v",
			stored.ContentQuality,
			want,
			found,
			err,
		)
	}
}

func TestSearchBenchmarkObservationDate(t *testing.T) {
	set := loadBenchmarkSet(t)
	for _, source := range set.Documents {
		document := benchmarkDocument(source)
		if document.FetchedAt.After(time.Now()) || document.FetchedAt.Before(document.PublishedAt) {
			t.Fatalf(
				"observation %v does not cover publication %v",
				document.FetchedAt,
				document.PublishedAt,
			)
		}
	}
}

type benchmarkStoredIndex struct {
	searchindex.SearchIndex
	directory documentstore.DocumentDirectory
	seen      int
	mismatch  bool
}

func (index *benchmarkStoredIndex) IndexBatch(
	ctx context.Context,
	docs []documentstore.Document,
) error {
	for _, doc := range docs {
		stored, found, err := index.directory.Document(ctx, doc.NormalizedURL)
		if err != nil || !found || stored.CanonicalURL != doc.CanonicalURL ||
			!stored.FirstSeenAt.Equal(
				doc.FirstSeenAt,
			) || !stored.PublishedAt.Equal(doc.PublishedAt) ||
			stored.DateConfidence != doc.DateConfidence || stored.ContentQuality != doc.ContentQuality {
			index.mismatch = true
		}
		index.seen++
	}
	return nil
}

func TestSearchBenchmarkIndexesStoredDocuments(t *testing.T) {
	vault, err := shardvault.Open(filepath.Join(t.TempDir(), "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Close() }()
	directory, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	source := loadBenchmarkSet(t).Documents[0]
	source.PublishedAt = "2025-01-01T00:00:00Z"
	index := &benchmarkStoredIndex{directory: directory}
	benchmarkIndexDocuments(t, receiver, index, []documentstore.Document{benchmarkDocument(source)})
	stored, found, err := directory.Document(t.Context(), source.URL)
	published, parseErr := time.Parse(time.RFC3339, source.PublishedAt)
	if index.seen != 1 || index.mismatch || err != nil || !found || parseErr != nil ||
		stored.PublishedAt.IsZero() || !stored.PublishedAt.Equal(published) {
		t.Fatalf("indexed documents = %d, mismatch = %t, publication = %v, found = %t, error = %v",
			index.seen, index.mismatch, stored.PublishedAt, found, err)
	}
}

func TestSearchBenchmarkStoredLocalFetchTime(t *testing.T) {
	vault, err := shardvault.Open(filepath.Join(t.TempDir(), "vault"), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vault.Close() }()
	directory, receiver, err := documentstore.Open(vault)
	if err != nil {
		t.Fatal(err)
	}
	source := loadBenchmarkSet(t).Documents[0]
	document := benchmarkDocument(source)
	receipt, err := receiver.Receive(t.Context(), []documentstore.Document{document})
	if err != nil || receipt.Stored != 1 {
		t.Fatalf("store local document: stored=%d error=%v", receipt.Stored, err)
	}
	stored, found, err := directory.Document(t.Context(), source.URL)
	if err != nil || !found || stored.FetchedAt.IsZero() {
		t.Fatalf(
			"stored local document fetch time: found=%t fetched=%v error=%v",
			found,
			stored.FetchedAt,
			err,
		)
	}
}

func benchmarkSummaryFixture() searchbenchmark.JudgedSet {
	return searchbenchmark.JudgedSet{
		Documents: []searchbenchmark.Document{
			{URL: "https://shared.example.test/", Language: "en"},
		},
		Queries: []searchbenchmark.JudgedQuery{
			{
				ID:       "one",
				Query:    "amber compass",
				Language: "en",
				Origin:   "human",
				Split:    "training",
				Classes: []string{
					"informational",
				},
				Judgments: map[string]int{"https://shared.example.test/": 1},
			},
			{
				ID:       "two",
				Query:    "copper atlas",
				Language: "en",
				Origin:   "synthetic",
				Split:    "control",
				Classes: []string{
					"technical",
				},
				Judgments: map[string]int{"https://shared.example.test/": 1},
			},
		},
	}
}

func TestSearchBenchmarkReportsJudgmentSummary(t *testing.T) {
	set := benchmarkSummaryFixture()
	directory := t.TempDir()
	corpus := filepath.Join(directory, "corpus.jsonl")
	queries := filepath.Join(directory, "queries.jsonl")
	corpusFile, err := os.Create(corpus)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(corpusFile).Encode(set.Documents[0]); err != nil {
		t.Fatal(err)
	}
	if err := corpusFile.Close(); err != nil {
		t.Fatal(err)
	}
	queryFile, err := os.Create(queries)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(queryFile).Encode(struct {
		ID, Query, Language, Origin string
		Judgments                   map[string]int
	}{"one", "amber compass", "en", "human", set.Queries[0].Judgments}); err != nil {
		t.Fatal(err)
	}
	if err := queryFile.Close(); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(directory, "rows.json")
	answers := filepath.Join(directory, "answers.json")
	if err := os.WriteFile(
		answers,
		[]byte(fmt.Sprintf(`{"%s":{}}`, benchmarkIdentity("one"))),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YAGO_SEARCH_BENCHMARK_CORPUS", corpus)
	t.Setenv("YAGO_SEARCH_BENCHMARK_QUERIES", queries)
	t.Setenv("YAGO_SEARCH_BENCHMARK_ANSWERS", answers)
	t.Setenv("YAGO_SEARCH_BENCHMARK_OUTPUT", output)
	TestSearchBenchmarkRun(t)
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) == 0 {
		t.Fatalf("decode rows: %v", err)
	}
	var summary searchbenchmark.JudgmentSummary
	if err := json.Unmarshal(rows[0]["judgment_summary"], &summary); err != nil ||
		summary.HumanByClass["informational"] != 1 || summary.MissingByClass["informational"] != 499 ||
		summary.SharedDocuments != 0 {
		t.Fatalf("run judgment summary = %#v, error = %v", summary, err)
	}
	shared, err := searchbenchmark.ValidateJudgedSet(set)
	if err != nil || shared.SharedDocuments != 1 {
		t.Fatalf("shared judgment summary = %#v, error = %v", shared, err)
	}
	var results []benchmarkResult
	if err := json.Unmarshal(data, &results); err != nil {
		t.Fatal(err)
	}
	for index := range results {
		results[index].JudgmentSummary = &shared
	}
	tables, err := compareBenchmarkResults(results, results)
	if err != nil || len(tables) == 0 || tables[0].JudgmentSummary == nil ||
		tables[0].JudgmentSummary.SharedDocuments != 1 ||
		tables[0].JudgmentSummary.HumanByClass["informational"] != 1 ||
		tables[0].JudgmentSummary.MissingByClass["informational"] != 499 {
		t.Fatalf("comparison judgment summary = %#v, error = %v", tables, err)
	}
}

func benchmarkTestProvenance(row benchmarkResult) benchmarkResult {
	row.RunDate = "2026-12-28"
	row.InputIdentity = strings.Repeat("a", 64)
	return row
}

func TestSearchBenchmarkComparisonRequiresOneJudgmentSummary(t *testing.T) {
	first := &searchbenchmark.JudgmentSummary{
		HumanByClass: map[string]int{
			"informational": 1,
		},
		MissingByClass: map[string]int{"informational": 499},
	}
	second := &searchbenchmark.JudgmentSummary{
		HumanByClass: map[string]int{
			"informational": 2,
		},
		MissingByClass: map[string]int{"informational": 498},
	}
	one := benchmarkResult{
		ID:              "one",
		Scope:           "local",
		Language:        "en",
		Origin:          "human",
		JudgmentSummary: first,
	}
	two := benchmarkResult{
		ID:              "two",
		Scope:           "local",
		Language:        "en",
		Origin:          "human",
		JudgmentSummary: second,
	}
	one, two = benchmarkTestProvenance(one), benchmarkTestProvenance(two)
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{one, two},
		[]benchmarkResult{one, two},
	); err == nil {
		t.Fatal("comparison accepted different block summaries")
	}
	two.JudgmentSummary = first
	other := two
	other.JudgmentSummary = second
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{one, two},
		[]benchmarkResult{one, other},
	); err == nil {
		t.Fatal("comparison accepted different version summaries")
	}
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{one, two},
		[]benchmarkResult{one, two},
	); err != nil {
		t.Fatalf("comparison refused equal summaries: %v", err)
	}
}

func TestSearchBenchmarkComparisonArithmetic(t *testing.T) {
	judgment := searcheval.CanonicalJudgment{
		RelevantClusters: map[string]int{"a": 1, "b": 1}, Navigational: true,
	}
	baseline := benchmarkResult{
		Status:         200,
		ID:             "one",
		Scope:          "local",
		Origin:         "synthetic",
		Classes:        []string{"navigational"},
		Language:       "en",
		Judgment:       judgment,
		Results:        []benchmarkCandidate{{ID: "x"}, {ID: "a"}},
		DeepResults:    []benchmarkCandidate{{ID: "x"}, {ID: "a"}},
		IntakeTotal:    2,
		IntakeAdmitted: 1,
	}
	baseline = benchmarkTestProvenance(baseline)
	candidate := baseline
	candidate.Results = []benchmarkCandidate{{ID: "a"}, {ID: "b"}}
	candidate.DeepResults = candidate.Results
	tables, err := compareBenchmarkResults(
		[]benchmarkResult{baseline},
		[]benchmarkResult{candidate},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 4 {
		t.Fatalf("tables = %d", len(tables))
	}
	row := tables[0]
	wantNDCG := (1 / math.Log2(3)) / (1 + 1/math.Log2(3))
	if row.Baseline.NDCG == nil || row.Baseline.Recall == nil || row.Candidate.Recall == nil ||
		row.Candidate.NDCG == nil ||
		row.Baseline.MRR == nil ||
		row.Baseline.Coverage == nil ||
		math.Abs(*row.Baseline.NDCG-wantNDCG) > 1e-12 ||
		*row.Baseline.Recall != 0.5 ||
		*row.Candidate.Recall != 1 ||
		*row.Candidate.NDCG != 1 ||
		*row.Baseline.MRR != 0.5 ||
		*row.Baseline.Coverage != 0.5 {
		t.Fatalf("unexpected metrics: %#v", row)
	}
	if row.NDCGInterval == nil || row.RecallInterval == nil ||
		math.Abs(row.NDCGInterval[0]-(1-wantNDCG)) > 1e-12 ||
		row.NDCGInterval[0] != row.NDCGInterval[1] ||
		*row.RecallInterval != [2]float64{0.5, 0.5} {
		t.Fatalf("unexpected paired intervals: %#v", row)
	}
}

func TestSearchBenchmarkComparisonRefusesUnpairedRows(t *testing.T) {
	row := benchmarkResult{
		ID:       "one",
		Scope:    "local",
		Origin:   "synthetic",
		Classes:  []string{"short"},
		Language: "en",
	}
	row = benchmarkTestProvenance(row)
	if _, err := compareBenchmarkResults([]benchmarkResult{row}, nil); err == nil {
		t.Fatal("missing candidate row was accepted")
	}
	candidate := row
	candidate.Origin = "human"
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{row},
		[]benchmarkResult{candidate},
	); err == nil {
		t.Fatal("different label origins were paired")
	}
}

func TestSearchBenchmarkUnknownResultLabels(t *testing.T) {
	row := benchmarkResult{
		ID:      "one",
		Scope:   "local",
		Origin:  "synthetic",
		Classes: []string{"short"},
		Status:  200,
		Results: []benchmarkCandidate{{ID: "known", Content: "hash", Spam: true}, {ID: "unknown"}},
	}
	row = benchmarkTestProvenance(row)
	tables, err := compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil {
		t.Fatal(err)
	}
	if tables[0].Baseline.Spam == nil || *tables[0].Baseline.Spam != 1 {
		t.Fatalf("unknown result counted as clean: %#v", tables[0].Baseline)
	}
	row.Results = nil
	tables, err = compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil || tables[0].Baseline.Spam != nil {
		t.Fatalf("empty results have no spam denominator: %#v, %v", tables, err)
	}
}

func TestSearchBenchmarkAssignedPositives(t *testing.T) {
	docs := map[string]searchbenchmark.Document{}
	judgments := map[string]int{}
	accepted := loadBenchmarkSet(t).Documents[0].Text
	for number := 0; len(docs) < 4; number++ {
		url := fmt.Sprintf("https://fixture.example/%d", number)
		if benchmarkLocal(url) && len(docs) < 3 || !benchmarkLocal(url) && len(docs) == 3 {
			docs[url] = searchbenchmark.Document{URL: url, Text: accepted}
			judgments[url] = 1
			if len(docs) == 2 {
				docs[url] = searchbenchmark.Document{
					URL:  url,
					Text: strings.Repeat("same words ", 40),
				}
			}
			if len(docs) == 3 {
				judgments[url] = 0
			}
		}
	}
	query := searchbenchmark.JudgedQuery{Judgments: judgments}
	for _, tc := range []struct {
		scope               string
		positives, admitted int
	}{
		{"local", 2, 1}, {"swarm", 3, 2}, {"global", 3, 2},
	} {
		row := benchmarkMakeResult(query, tc.scope, nil, docs)
		if row.IntakeTotal != tc.positives || row.IntakeAdmitted != tc.admitted ||
			len(row.Judgment.RelevantClusters) != tc.positives {
			t.Errorf("%s: admitted %d/%d, positives %d", tc.scope, row.IntakeAdmitted,
				row.IntakeTotal, len(row.Judgment.RelevantClusters))
		}
	}
}

func TestSearchBenchmarkClusterCredit(t *testing.T) {
	original, copyURL := "https://cluster.example.test/original", "https://cluster.example.test/copy"
	documents := map[string]searchbenchmark.Document{
		original: {URL: original, Text: "original text", Cluster: "answer"},
		copyURL:  {URL: copyURL, Text: "copy text", Cluster: "answer"},
	}
	query := searchbenchmark.JudgedQuery{
		ID: "cluster", Origin: "synthetic", Judgments: map[string]int{original: 2},
	}
	for _, tc := range []struct {
		name       string
		urls       []string
		ndcg       float64
		duplicates int
	}{
		{"original then copy", []string{original, copyURL}, 1, 1},
		{"copy alone", []string{copyURL}, 1, 0},
		{"copy then original", []string{copyURL, original}, 1, 1},
		{"unrelated", []string{"https://cluster.example.test/other"}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := benchmarkMakeResult(query, "global", tc.urls, documents)
			row.Status, row.DeepResults = http.StatusOK, row.Results
			summary, _, err := benchmarkSummarize([]benchmarkResult{row})
			if err != nil || summary.NDCG == nil || *summary.NDCG != tc.ndcg ||
				summary.Recall == nil || *summary.Recall != tc.ndcg {
				t.Fatalf("cluster metrics = %#v, error = %v", summary, err)
			}
			_, duplicateContent, _, _, _ := benchmarkDuplicates(row.Results)
			if duplicateContent != tc.duplicates {
				t.Fatalf("duplicates = %d, want %d", duplicateContent, tc.duplicates)
			}
		})
	}
}

func TestSearchBenchmarkIncompleteEmptyAndFailureNames(t *testing.T) {
	failure := searchcore.PartialFailure{
		Source: searchcore.PartialFailureSourceLocalExactStage,
		Reason: "private detail must not be recorded",
		Diagnostic: searchcore.PartialFailureDiagnostic{
			Stage: searchcore.FailureStageLocalExactSearch, Cause: searchcore.FailureCauseDeadline,
		},
	}
	capture := &benchmarkCapture{Searcher: staticSearcher{resp: searchcore.Response{
		PartialFailures: []searchcore.PartialFailure{failure, {
			Source: "private source must not be recorded",
			Diagnostic: searchcore.PartialFailureDiagnostic{
				Stage: searchcore.FailureStageRemotePeer, Cause: searchcore.FailureCauseDeadline,
			},
		}},
	}}}
	_, err := capture.Search(t.Context(), searchcore.Request{})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(capture)
	if err != nil || !strings.Contains(string(encoded), `"local-exact-stage"`) ||
		!strings.Contains(
			string(encoded),
			`"deadline"`,
		) || !strings.Contains(string(encoded), `"remote-peer"`) ||
		strings.Contains(
			string(encoded),
			"private detail",
		) || strings.Contains(string(encoded), "private source") {
		t.Fatalf("captured failure names = %s, error = %v", encoded, err)
	}
	rows := []benchmarkResult{
		{ID: "incomplete", Scope: "local", Status: http.StatusOK, LostSource: true},
		{ID: "partial", Scope: "local", Status: http.StatusOK, PartialFailures: true},
		{ID: "empty", Scope: "local", Status: http.StatusOK},
		{ID: "failed", Scope: "local", Status: http.StatusServiceUnavailable, LostSource: true},
		{
			ID:         "answer",
			Scope:      "local",
			Status:     http.StatusOK,
			LostSource: true,
			Results:    []benchmarkCandidate{{ID: "row"}},
		},
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var input []map[string]any
	if err := json.Unmarshal(data, &input); err != nil {
		t.Fatal(err)
	}
	input[0]["failure_names"] = []map[string]string{
		{"source": "local-exact-stage", "stage": "local-exact-stage", "cause": "deadline"},
	}
	data, _ = json.Marshal(input)
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	summary, _, err := benchmarkSummarize(rows)
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(summary)
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if result["incomplete_empty_share"] != 0.4 || result["failed_share"] != 0.2 ||
		!strings.Contains(
			string(data),
			"local-exact-stage",
		) || !strings.Contains(string(data), "deadline") {
		t.Fatalf("incomplete summary = %s", data)
	}
}

func TestSearchBenchmarkFailedRequestsAreMeasured(t *testing.T) {
	row := benchmarkResult{
		ID: "failed", Scope: "local", Origin: "synthetic", Classes: []string{"short"},
		Language: "en", Status: http.StatusServiceUnavailable,
		Judgment: searcheval.CanonicalJudgment{RelevantClusters: map[string]int{"positive": 1}},
	}
	row = benchmarkTestProvenance(row)
	tables, err := compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil {
		t.Fatal(err)
	}
	if tables[0].Baseline.Failed != 1 || tables[0].Baseline.Empty != 1 ||
		*tables[0].Baseline.Recall != 0 {
		t.Fatalf("failed request metrics = %#v", tables[0].Baseline)
	}
	row.Status = http.StatusOK
	tables, err = compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil || tables[0].Baseline.Failed != 0 || tables[0].Baseline.Empty != 1 {
		t.Fatalf("empty answer metrics = %#v, %v", tables, err)
	}
}

func TestSearchBenchmarkPublicPageWalk(t *testing.T) {
	query := searchbenchmark.JudgedQuery{
		ID:        "walk",
		Query:     "amber",
		Origin:    "synthetic",
		Classes:   []string{"short"},
		Judgments: map[string]int{"https://fixture.example/positive": 1},
	}
	for _, fail := range []bool{false, true} {
		var directory benchmarkDirectory
		index := &benchmarkIndex{}
		capture := &benchmarkCapture{}
		mux := http.NewServeMux()
		mux.HandleFunc("/yacysearch.json", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("startRecord") != "0" {
				directory.reads.Add(50)
				capture.lost.Store(true)
				if fail {
					http.Error(w, "failure", http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write(
					[]byte(
						`{"channels":[{"items":[{"link":"https://fixture.example/positive"}]}]}`,
					),
				)
				return
			}
			directory.reads.Add(2)
			_, _ = w.Write(
				[]byte(
					`{"channels":[{"items":[{"link":"https://fixture.example/0"},{"link":"https://fixture.example/1"},{"link":"https://fixture.example/2"},{"link":"https://fixture.example/3"},{"link":"https://fixture.example/4"},{"link":"https://fixture.example/5"},{"link":"https://fixture.example/6"},{"link":"https://fixture.example/7"},{"link":"https://fixture.example/8"},{"link":"https://fixture.example/9"}]}]}`,
				),
			)
		})
		public := benchmarkPublic{mux: mux, capture: capture, index: index, directory: &directory}
		row := public.query(t, query, "swarm")
		if row.Status != http.StatusOK || row.Reads != 2 || row.LostSource ||
			row.WalkFailed != fail ||
			len(row.Results) != 10 {
			t.Fatalf("first page changed by walk: %#v", row)
		}
		summary, _, err := benchmarkSummarize([]benchmarkResult{row})
		if err != nil || summary.Recall == nil ||
			*summary.Recall != map[bool]float64{false: 1, true: 0}[fail] {
			t.Fatalf("walk recall = %#v, %v", summary, err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc(
		"/yacysearch.json",
		func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "failure", http.StatusServiceUnavailable) },
	)
	public := benchmarkPublic{
		mux:       mux,
		capture:   &benchmarkCapture{},
		index:     &benchmarkIndex{},
		directory: &benchmarkDirectory{},
	}
	row := public.query(t, query, "swarm")
	if row.Status != http.StatusServiceUnavailable || len(row.Results) != 0 || row.WalkFailed {
		t.Fatalf("first request failure = %#v", row)
	}
}

func TestSearchBenchmarkFirstPageIsIndependent(t *testing.T) {
	first := []benchmarkCandidate{{ID: "negative"}}
	deep := []benchmarkCandidate{{ID: "positive"}}
	row := benchmarkResult{
		ID: "one", Scope: "local", Origin: "synthetic", Classes: []string{"short"},
		Status: http.StatusOK, Results: first, DeepResults: deep,
		Judgment: searcheval.CanonicalJudgment{RelevantClusters: map[string]int{"positive": 1}},
	}
	summary, _, err := benchmarkSummarize([]benchmarkResult{row})
	if err != nil || *summary.NDCG != 0 || *summary.Recall != 1 || summary.Empty != 0 {
		t.Fatalf("first page and deep metrics = %#v, %v", summary, err)
	}
	row.WalkFailed = true
	summary, _, err = benchmarkSummarize([]benchmarkResult{row})
	if err != nil || *summary.NDCG != 0 || summary.Recall == nil || *summary.Recall != 0 ||
		summary.Failed != 1 || summary.WalkFailed != 1 || summary.Empty != 0 {
		t.Fatalf("failed walk metrics = %#v, %v", summary, err)
	}
	row = benchmarkTestProvenance(row)
	tables, err := compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil || tables[0].PairedRecallQueries != 1 ||
		*tables[0].RecallInterval != [2]float64{0, 0} {
		t.Fatalf("failed walk pairing = %#v, %v", tables, err)
	}
}

func TestSearchBenchmarkAllGroupsAndJudgments(t *testing.T) {
	row := benchmarkResult{
		ID: "one", Scope: "local", Origin: "synthetic", Classes: []string{"short"},
		Language: "en", Status: http.StatusOK,
		Judgment: searcheval.CanonicalJudgment{RelevantClusters: map[string]int{"positive": 1}},
	}
	row = benchmarkTestProvenance(row)
	tables, err := compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil || len(tables) != 4 {
		t.Fatalf("groups = %d, error = %v", len(tables), err)
	}
	otherWeb := row
	otherWeb.RecordedWebEmpty = true
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{row},
		[]benchmarkResult{otherWeb},
	); err == nil {
		t.Fatal("different recorded web answers were paired")
	}
	for _, relevant := range []map[string]int{{"different": 1}, {"positive": 2}} {
		other := row
		other.Judgment.RelevantClusters = relevant
		for _, pair := range [][2]benchmarkResult{{row, other}, {other, row}} {
			if _, err := compareBenchmarkResults(
				[]benchmarkResult{pair[0]},
				[]benchmarkResult{pair[1]},
			); err == nil {
				t.Fatal("different evaluated judgments were paired")
			}
		}
	}
	other := row
	other.Judgment.RelevantClusters = map[string]int{"positive": 1}
	if _, err := compareBenchmarkResults(
		[]benchmarkResult{row},
		[]benchmarkResult{other},
	); err != nil {
		t.Fatal("equal evaluated judgments did not pair")
	}
	other.Labels = "different"
	for _, pair := range [][2]benchmarkResult{{row, other}, {other, row}} {
		if _, err := compareBenchmarkResults(
			[]benchmarkResult{pair[0]},
			[]benchmarkResult{pair[1]},
		); err == nil {
			t.Fatal("different labels were paired")
		}
	}
}

type benchmarkEvidenceIndex struct {
	searchindex.SearchIndex
	err error
}

func (index benchmarkEvidenceIndex) SearchEvidence(
	_ context.Context,
	_ searchindex.SearchRequest,
	results []searchindex.SearchResult,
) ([]searchindex.SearchResult, error) {
	if index.err != nil {
		return nil, fmt.Errorf("synthetic evidence: %w", index.err)
	}
	return results, nil
}

func TestSearchBenchmarkEvidenceErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		failed bool
	}{
		{nil, false},
		{context.Canceled, false},
		{context.DeadlineExceeded, false},
		{searchindex.ErrCompleteSearchBudgetExceeded, false},
		{errors.New("synthetic evidence failure"), true},
	} {
		index := &benchmarkIndex{
			CachedSearchIndex: searchindex.NewCachedSearchIndex(
				benchmarkEvidenceIndex{err: tc.err},
				0,
			),
		}
		_, err := index.SearchEvidence(t.Context(), searchindex.SearchRequest{}, nil)
		if !errors.Is(err, tc.err) || index.failed.Load() != tc.failed {
			t.Fatalf(
				"error=%v, recorded=%t, want=%v/%t",
				err,
				index.failed.Load(),
				tc.err,
				tc.failed,
			)
		}
	}
}

func TestSearchBenchmarkIntakeCoverageMatchesRecordedSources(t *testing.T) {
	set := loadBenchmarkSet(t)
	doc := set.Documents[0]
	query := searchbenchmark.JudgedQuery{
		ID:       "admission",
		Query:    "unique specimen",
		Language: "en",
		Origin:   "human",
	}
	for number := 0; ; number++ {
		doc.URL = fmt.Sprintf("https://admission-%d.example.test/", number)
		if benchmarkPartition(doc, 4) {
			break
		}
	}
	query.Judgments = map[string]int{doc.URL: 1}
	for _, tc := range []struct {
		text     string
		admitted bool
	}{
		{"unique specimen " + doc.Text, true},
		{strings.Repeat("unique specimen ", 40), false},
	} {
		doc.Text = tc.text
		if got := benchmarkAdmissionRule(doc) == ""; got != tc.admitted {
			t.Fatalf("admission = %t, want %t", got, tc.admitted)
		}
		set.Documents, set.Queries = []searchbenchmark.Document{
			doc,
		}, []searchbenchmark.JudgedQuery{
			query,
		}
		answers := recordBenchmarkAnswers(t, set)
		if got := slices.Contains(
			answers[benchmarkIdentity(query.ID)].Web,
			doc.URL,
		); got != tc.admitted {
			t.Fatalf("recorded web admission = %t, want %t", got, tc.admitted)
		}
		for _, row := range runBenchmark(t, set, answers) {
			if row.Scope == "global" && (row.IntakeAdmitted == 1) != tc.admitted {
				t.Fatalf("global coverage = %d, admitted = %t", row.IntakeAdmitted, tc.admitted)
			}
		}
	}
}

func TestSearchBenchmarkRecordingDeterministic(t *testing.T) {
	set := loadBenchmarkSet(t)
	set.Queries = set.Queries[:3]
	first, err := json.Marshal(recordBenchmarkAnswers(t, set))
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(recordBenchmarkAnswers(t, set))
	if err != nil || string(first) != string(second) {
		t.Fatalf("recordings differ: %v", err)
	}
}

func TestSearchBenchmarkRecordedQueryIdentity(t *testing.T) {
	queries := []searchbenchmark.JudgedQuery{
		{ID: "plain", Query: "amber fixture", Language: "en"},
		{ID: "filtered", Query: "amber fixture site:filtered.example.test", Language: "en"},
	}
	documents := benchmarkIdentityDocuments(t)
	set := searchbenchmark.JudgedSet{Documents: documents, Queries: queries}
	answers := recordBenchmarkAnswers(t, set)
	sources := &benchmarkRecordedSources{answers: answers}
	if _, err := sources.answer(); err == nil {
		t.Fatal("missing query was accepted")
	}
	missing := benchmarkIdentity("missing")
	sources.present.Store(&missing)
	if _, err := sources.answer(); err == nil {
		t.Fatal("missing answer was accepted")
	}
	for queryIndex, query := range queries {
		answer := answers[benchmarkIdentity(query.ID)]
		for documentIndex, doc := range documents {
			present := slices.Contains(answer.Peers[0], doc.URL) ||
				slices.Contains(answer.Web, doc.URL)
			if present != (queryIndex == 0 || documentIndex >= 2) {
				t.Fatalf("query %d document %d: recorded = %t", queryIndex, documentIndex, present)
			}
		}
	}
	for _, row := range runBenchmark(t, set, answers) {
		if row.Scope != "local" {
			checkBenchmarkIdentityResults(t, row, documents)
		}
	}
}

func benchmarkIdentityDocuments(t *testing.T) []searchbenchmark.Document {
	t.Helper()
	passage := "amber fixture " + loadBenchmarkSet(t).Documents[0].Text
	var documents []searchbenchmark.Document
	for _, host := range []string{"plain.example.test", "filtered.example.test"} {
		for _, part := range []int{1, 4} {
			for number := 0; ; number++ {
				doc := searchbenchmark.Document{
					URL:      fmt.Sprintf("https://%s/%d", host, number),
					Title:    "amber fixture",
					Text:     passage,
					Language: "en",
				}
				if benchmarkPartition(doc, part) {
					documents = append(documents, doc)
					break
				}
			}
		}
	}
	return documents
}

func checkBenchmarkIdentityResults(
	t *testing.T, row benchmarkResult, documents []searchbenchmark.Document,
) {
	t.Helper()
	for index, doc := range documents {
		present := slices.ContainsFunc(row.Results, func(candidate benchmarkCandidate) bool {
			return candidate.ID == benchmarkIdentity(doc.URL)
		})
		want := (row.ID == benchmarkIdentity("plain") || index >= 2) &&
			(row.Scope == "global" || index%2 == 0)
		if present != want {
			t.Errorf(
				"scope %s query %s document %d: present = %t, want %t",
				row.Scope, row.ID, index, present, want,
			)
		}
	}
}

func TestSearchBenchmarkStopwordEvidence(t *testing.T) {
	for _, terms := range [][]string{{"how", "zephyr", "is", "basalt"}, {"how", "c", "zephyr"}} {
		observations := make(chan []string, 20)
		identity := benchmarkIdentity("stopword")
		sources := &benchmarkRecordedSources{answers: benchmarkAnswers{identity: {}}}
		sources.present.Store(&identity)
		remote := newBenchmarkPeerSearch(t, sources, nil, observations)
		_, err := remote.Search(
			t.Context(),
			searchcore.Request{Terms: terms, Source: searchcore.SourceGlobal, Limit: 10},
		)
		if err != nil {
			t.Fatal(err)
		}
		close(observations)
		seen := false
		for words := range observations {
			if len(words) == 0 {
				continue
			}
			seen = true
			t.Logf(
				"query terms %q; recorded evidence terms %q; outgoing evidence terms %q",
				terms,
				benchmarkPeerTerms(terms),
				words,
			)
			if !slices.Equal(words, benchmarkPeerTerms(terms)) &&
				!slices.Equal(words, []string{"zephyr"}) {
				t.Fatalf("unexpected evidence terms %q", words)
			}
		}
		if !seen {
			t.Fatal("no peer evidence request")
		}
	}
}

func TestSearchBenchmarkSyntheticSmoke(t *testing.T) {
	set := loadBenchmarkSet(t)
	classes := map[string]bool{}
	var queries []searchbenchmark.JudgedQuery
	for _, query := range set.Queries {
		if !classes[query.Classes[0]] {
			classes[query.Classes[0]] = true
			queries = append(queries, query)
		}
	}
	if len(classes) != 11 {
		t.Fatalf("query classes = %d, want 11", len(classes))
	}
	set.Queries = queries
	answers := loadBenchmarkAnswers(t, set)
	rows := runBenchmark(t, set, answers)
	if len(rows) != 3*len(classes) {
		t.Fatalf("rows = %d, want %d", len(rows), 3*len(classes))
	}
	for _, row := range rows {
		if row.ID == "" || row.Status == 0 {
			t.Fatalf("invalid public result: %#v", row)
		}
	}
}

func TestSearchBenchmarkPublicSources(t *testing.T) {
	var set searchbenchmark.JudgedSet
	query := searchbenchmark.JudgedQuery{
		ID:       "roles",
		Query:    "amber fixture",
		Language: "en",
		Origin:   "human",
		Classes:  []string{"short"},
	}
	set.Queries = []searchbenchmark.JudgedQuery{query}
	role := benchmarkSourceDocuments(t)
	set.Documents = role[:]
	answers := recordBenchmarkAnswers(t, set)
	answer := answers[benchmarkIdentity(query.ID)]
	for peer := range 3 {
		if !slices.Contains(answer.Peers[peer], role[peer].URL) {
			t.Fatalf("peer %d answer = %v", peer+1, answer.Peers[peer])
		}
	}
	if !slices.Contains(answer.Web, role[3].URL) {
		t.Fatalf("web answer = %v", answer.Web)
	}
	docs := map[string]searchbenchmark.Document{}
	for _, doc := range set.Documents {
		docs[doc.URL] = doc
	}
	sources := &benchmarkRecordedSources{answers: answers}
	identity := benchmarkIdentity(query.ID)
	sources.present.Store(&identity)
	remote := newBenchmarkPeerSearch(t, sources, docs)
	response, err := remote.Search(
		t.Context(),
		searchcore.Request{
			Query:  query.Query,
			Terms:  []string{"amber", "fixture"},
			Source: searchcore.SourceGlobal,
			Limit:  10,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	causes := map[searchcore.FailureCause]bool{}
	for _, failure := range response.PartialFailures {
		if failure.Diagnostic.Stage == searchcore.FailureStageRemotePeer {
			causes[failure.Diagnostic.Cause] = true
		}
	}
	if !causes[searchcore.FailureCauseDeadline] || !causes[searchcore.FailureCauseBackend] {
		t.Fatalf("peer 4 and 5 failures = %#v", response.PartialFailures)
	}
	checkBenchmarkSourceResults(t, runBenchmark(t, set, answers), role)
}

func TestSearchBenchmarkPeerWait(t *testing.T) {
	if err := benchmarkPeerWait(t.Context(), 0); err != nil {
		t.Fatalf("completed peer wait: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := benchmarkPeerWait(canceled, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled peer wait = %v", err)
	}
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if err := benchmarkPeerWait(expired, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expired peer wait = %v", err)
	}
}

func TestSearchBenchmarkDelayedHealthyPeer(t *testing.T) {
	role := benchmarkSourceDocuments(t)
	identity := benchmarkIdentity("delayed")
	sources := &benchmarkRecordedSources{
		answers:      benchmarkAnswers{identity: {Peers: [3][]string{{role[0].URL}}}},
		peerOneDelay: 60 * time.Millisecond,
	}
	sources.present.Store(&identity)
	remote := newBenchmarkPeerSearch(
		t,
		sources,
		map[string]searchbenchmark.Document{role[0].URL: role[0]},
	)
	response, err := remote.Search(t.Context(), searchcore.Request{
		Query: "amber fixture", Terms: []string{"amber", "fixture"},
		Source: searchcore.SourceGlobal, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(response.Results, func(result searchcore.Result) bool {
		return result.URL == role[0].URL
	}) {
		t.Errorf("healthy peer row missing after 60 ms")
	}
	for number, cause := range map[int]searchcore.FailureCause{
		4: searchcore.FailureCauseDeadline,
		5: searchcore.FailureCauseBackend,
	} {
		peer := benchmarkSeed(t, number).Hash.String()
		if !slices.ContainsFunc(
			response.PartialFailures,
			func(failure searchcore.PartialFailure) bool {
				return failure.Source == peer &&
					failure.Diagnostic.Stage == searchcore.FailureStageRemotePeer &&
					failure.Diagnostic.Cause == cause
			},
		) {
			t.Errorf(
				"peer %d failure = %#v, want cause %v",
				number,
				response.PartialFailures,
				cause,
			)
		}
	}
}

func benchmarkSourceDocuments(t *testing.T) [4]searchbenchmark.Document {
	t.Helper()
	passage := "amber fixture " + loadBenchmarkSet(t).Documents[0].Text
	var role [4]searchbenchmark.Document
	for n := 0; role[0].URL == "" || role[1].URL == "" || role[2].URL == "" || role[3].URL == ""; n++ {
		doc := searchbenchmark.Document{
			URL:      fmt.Sprintf("https://role-%d.example.test/amber", n),
			Language: "en",
			Title:    "amber fixture",
			Text:     passage,
		}
		switch {
		case benchmarkPartition(doc, 4):
			role[3] = doc
		case benchmarkPartition(doc, 1) && !benchmarkPartition(doc, 2):
			role[0] = doc
		case benchmarkPartition(doc, 2) && !benchmarkPartition(doc, 1):
			role[1] = doc
		case benchmarkPartition(doc, 3):
			role[2] = doc
		}
	}
	return role
}

func checkBenchmarkSourceResults(
	t *testing.T, rows []benchmarkResult, role [4]searchbenchmark.Document,
) {
	t.Helper()
	for _, tc := range []struct {
		scope           string
		present, absent []int
	}{
		{"local", []int{2}, []int{0, 1, 3}}, {"swarm", []int{0, 1, 2}, []int{3}}, {"global", []int{0, 1, 2, 3}, nil},
	} {
		var row benchmarkResult
		for _, got := range rows {
			if got.Scope == tc.scope {
				row = got
			}
		}
		checkBenchmarkSourcePresence(t, row, role, tc.present, true)
		checkBenchmarkSourcePresence(t, row, role, tc.absent, false)
		if tc.scope != "local" && !row.LostSource {
			t.Errorf("%s did not report peer loss", tc.scope)
		}
	}
}

func checkBenchmarkSourcePresence(
	t *testing.T, row benchmarkResult, role [4]searchbenchmark.Document, indexes []int, want bool,
) {
	t.Helper()
	for _, index := range indexes {
		present := slices.ContainsFunc(row.Results, func(candidate benchmarkCandidate) bool {
			return candidate.ID == benchmarkIdentity(role[index].URL)
		})
		if present != want {
			t.Errorf(
				"%s role %d present = %t, want %t: %#v",
				row.Scope,
				index+1,
				present,
				want,
				row.Results,
			)
		}
	}
}

func TestSearchBenchmarkWebAfterEmpty(t *testing.T) {
	queries := []searchbenchmark.JudgedQuery{
		{ID: "empty", Query: "amber fixture", Language: "en", Origin: "human"},
		{ID: "answer", Query: "copper fixture", Language: "en", Origin: "human"},
	}
	passage := "copper fixture " + loadBenchmarkSet(t).Documents[0].Text
	doc := searchbenchmark.Document{Title: "copper fixture", Text: passage, Language: "en"}
	for number := 0; ; number++ {
		doc.URL = fmt.Sprintf("https://web-%d.example.test/copper", number)
		if benchmarkPartition(doc, 4) {
			break
		}
	}
	answers := benchmarkAnswers{
		benchmarkIdentity("empty"):  {},
		benchmarkIdentity("answer"): {Web: []string{doc.URL}},
	}
	rows := runBenchmark(
		t,
		searchbenchmark.JudgedSet{Documents: []searchbenchmark.Document{doc}, Queries: queries},
		answers,
	)
	for _, row := range rows {
		encoded, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil ||
			fields["recorded_web_empty"] != (row.ID == benchmarkIdentity("empty")) {
			t.Fatalf("recorded web flag = %s, error = %v", encoded, err)
		}
		if row.Scope == "global" && row.ID == benchmarkIdentity("answer") &&
			!slices.ContainsFunc(
				row.Results,
				func(candidate benchmarkCandidate) bool { return candidate.ID == benchmarkIdentity(doc.URL) },
			) {
			t.Fatal("recorded web answer missing after empty answer")
		}
	}
	checkBenchmarkWebAnswers(t, queries, answers, doc)
	data := []byte(
		`[{"id":"a","scope":"global","status":200,"recorded_web_empty":true,"lost_source":true},{"id":"b","scope":"global","status":200,"recorded_web_empty":true},{"id":"c","scope":"global","status":200,"recorded_web_empty":false,"lost_source":true}]`,
	)
	var samples []benchmarkResult
	if err := json.Unmarshal(data, &samples); err != nil {
		t.Fatal(err)
	}
	summary, _, err := benchmarkSummarize(samples)
	encoded, _ := json.Marshal(summary)
	var fields map[string]any
	if err != nil || json.Unmarshal(encoded, &fields) != nil ||
		fields["lost_source_share_recorded_web_empty"] != 0.5 ||
		fields["lost_source_share_recorded_web_nonempty"] != 1.0 {
		t.Fatalf("web source shares = %s, error = %v", encoded, err)
	}
}

func checkBenchmarkWebAnswers(
	t *testing.T, queries []searchbenchmark.JudgedQuery, answers benchmarkAnswers,
	doc searchbenchmark.Document,
) {
	t.Helper()
	docs := map[string]searchbenchmark.Document{doc.URL: doc}
	web := webFallbackConfig{
		Privacy:    webFallbackPrivacyAlways,
		Provider:   webFallbackProviderDDGS,
		Backend:    "mojeek",
		MaxResults: 10,
		Timeout:    time.Second,
	}
	for _, query := range queries {
		sources := &benchmarkRecordedSources{answers: answers}
		identity := benchmarkIdentity(query.ID)
		sources.present.Store(&identity)
		assembly := publicSearchAssembly{
			toggles:     newRuntimeToggles(nodeConfig{WebFallback: web}),
			client:      benchmarkWebClient(sources, docs),
			webFallback: web,
		}
		capture := &benchmarkCapture{
			Searcher: assemblePublicSearcher(staticSearcher{}, nil, assembly),
		}
		mux := http.NewServeMux()
		yacysearch.MountJSON(mux, capture)
		values := url.Values{
			"query":          {query.Query},
			"resource":       {"global"},
			"maximumRecords": {"10"},
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(
			response,
			httptest.NewRequestWithContext(
				t.Context(),
				http.MethodGet,
				"/yacysearch.json?"+values.Encode(),
				nil,
			),
		)
		var payload struct {
			Channels []struct {
				Items []struct{ Link, Description string }
			}
		}
		if err := json.Unmarshal(
			response.Body.Bytes(),
			&payload,
		); err != nil ||
			len(payload.Channels) != 1 {
			t.Fatalf("decode answer: %v", err)
		}
		if query.ID == "empty" {
			if len(payload.Channels[0].Items) != 0 || !capture.lost.Load() {
				t.Fatal("empty web answer was not marked lost")
			}
			continue
		}
		if len(payload.Channels[0].Items) != 1 || payload.Channels[0].Items[0].Link != doc.URL ||
			payload.Channels[0].Items[0].Description != doc.Text {
			t.Fatalf(
				"recorded web passage missing after empty answer: %#v",
				payload.Channels[0].Items,
			)
		}
	}
}

func TestSearchBenchmarkRecordedPeersReturnSnippets(t *testing.T) {
	query := searchbenchmark.JudgedQuery{ID: "snippet", Query: "amber fixture", Language: "en"}
	doc := searchbenchmark.Document{
		Title:    "amber fixture",
		Text:     "amber fixture " + loadBenchmarkSet(t).Documents[0].Text,
		Language: "en",
	}
	for number := 0; ; number++ {
		doc.URL = fmt.Sprintf("https://snippet-%d.example.test/", number)
		if benchmarkPartition(doc, 1) {
			break
		}
	}
	set := searchbenchmark.JudgedSet{
		Documents: []searchbenchmark.Document{doc},
		Queries:   []searchbenchmark.JudgedQuery{query},
	}
	answers := recordBenchmarkAnswers(t, set)
	identity := benchmarkIdentity(query.ID)
	want := answers[identity].Evidence[0][doc.URL].Snippet
	if want == "" || want == doc.Title {
		t.Fatal("recorded peer snippet is missing")
	}
	sources := &benchmarkRecordedSources{answers: answers}
	sources.present.Store(&identity)
	remote := newBenchmarkPeerSearch(t, sources, map[string]searchbenchmark.Document{doc.URL: doc})
	web := webFallbackConfig{Privacy: webFallbackPrivacyDisabled}
	assembly := publicSearchAssembly{
		toggles:     newRuntimeToggles(nodeConfig{WebFallback: web}),
		webFallback: web,
	}
	mux := http.NewServeMux()
	yacysearch.MountJSON(mux, assemblePublicSearcher(staticSearcher{}, remote, assembly))
	values := url.Values{"query": {query.Query}, "resource": {"global"}, "maximumRecords": {"10"}}
	response := httptest.NewRecorder()
	mux.ServeHTTP(
		response,
		httptest.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			"/yacysearch.json?"+values.Encode(),
			nil,
		),
	)
	var payload struct {
		Channels []struct {
			Items []struct{ Link, Description string }
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil ||
		len(payload.Channels) != 1 ||
		len(payload.Channels[0].Items) != 1 ||
		payload.Channels[0].Items[0].Link != doc.URL ||
		payload.Channels[0].Items[0].Description != want {
		t.Fatalf("recorded snippet missing from public answer: %s", response.Body.String())
	}
}

func benchmarkProvenanceRow(t *testing.T, date, identity string) benchmarkResult {
	t.Helper()
	data := fmt.Sprintf(
		`{"id":"one","scope":"local","origin":"synthetic","language":"en","status":200,"run_date":%q,"input_identity":%q}`,
		date,
		identity,
	)
	var row benchmarkResult
	if err := json.Unmarshal([]byte(data), &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestSearchBenchmarkRunDatePairing(t *testing.T) {
	identity := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, left, right string
		accept            bool
	}{
		{"same", "2026-12-28", "2026-12-28", true},
		{"one day later", "2026-12-28", "2026-12-29", true},
		{"one day earlier", "2026-12-28", "2026-12-27", true},
		{"two days later", "2026-12-28", "2026-12-30", false},
		{"two days earlier", "2026-12-28", "2026-12-26", false},
		{"missing", "2026-12-28", "", false},
		{"invalid", "2026-12-28", "2026-02-30", false},
		{"timestamp", "2026-12-28", "2026-12-28T00:00:00Z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := benchmarkProvenanceRow(t, tc.left, identity)
			right := benchmarkProvenanceRow(t, tc.right, identity)
			for _, pair := range [][2]benchmarkResult{{left, right}, {right, left}} {
				_, err := compareBenchmarkResults(
					[]benchmarkResult{pair[0]},
					[]benchmarkResult{pair[1]},
				)
				if (err == nil) != tc.accept {
					t.Errorf("accepted = %t, want %t", err == nil, tc.accept)
				}
			}
		})
	}
}

func TestSearchBenchmarkInputIdentityPairing(t *testing.T) {
	identity := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, other string
		accept      bool
	}{
		{"same", identity, true},
		{"different", strings.Repeat("b", 64), false},
		{"missing", "", false},
		{"short", "abc", false},
		{"nonhex", strings.Repeat("z", 64), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := benchmarkProvenanceRow(t, "2026-12-28", identity)
			right := benchmarkProvenanceRow(t, "2026-12-28", tc.other)
			for _, pair := range [][2]benchmarkResult{{left, right}, {right, left}} {
				_, err := compareBenchmarkResults(
					[]benchmarkResult{pair[0]},
					[]benchmarkResult{pair[1]},
				)
				if (err == nil) != tc.accept {
					t.Errorf("accepted = %t, want %t", err == nil, tc.accept)
				}
			}
		})
	}
}

func TestSearchBenchmarkParsedInputIdentity(t *testing.T) {
	set := benchmarkSummaryFixture()
	answers := benchmarkAnswers{benchmarkIdentity("one"): {Web: []string{set.Documents[0].URL}}}
	encodedSet, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	encodedAnswers, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append(encodedSet, encodedAnswers...))
	original := benchmarkInputIdentity(t, set, answers)
	if original != hex.EncodeToString(sum[:]) {
		t.Errorf("identity does not hash the encoded inputs")
	}
	if got := benchmarkInputIdentity(t, set, answers); got != original {
		t.Errorf("equal inputs changed identity: %s != %s", got, original)
	}
	set.Documents[0].Text = "changed document"
	if benchmarkInputIdentity(t, set, answers) == original {
		t.Error("document text did not change identity")
	}
	set.Documents[0].Text = ""
	set.Queries[0].Query = "changed query"
	if benchmarkInputIdentity(t, set, answers) == original {
		t.Error("query did not change identity")
	}
	set.Queries[0].Query = "amber compass"
	set.Queries[0].Judgments[set.Documents[0].URL] = 2
	if benchmarkInputIdentity(t, set, answers) == original {
		t.Error("label did not change identity")
	}
	set.Queries[0].Judgments[set.Documents[0].URL] = 1
	answers[benchmarkIdentity("one")] = benchmarkAnswer{
		Web: []string{"https://other.example.test/"},
	}
	if benchmarkInputIdentity(t, set, answers) == original {
		t.Error("recorded answer did not change identity")
	}
	answers[benchmarkIdentity("one")] = benchmarkAnswer{Web: []string{set.Documents[0].URL}}
	if got := benchmarkInputIdentity(t, set, answers); got != original {
		t.Errorf("restored inputs changed identity: %s != %s", got, original)
	}
}

func TestSearchBenchmarkInputProvenance(t *testing.T) {
	benchmarkProvenanceFiles(t)
	set := loadBenchmarkSet(t)
	answers := loadBenchmarkAnswers(t, set)
	encodedSet, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	encodedAnswers, err := json.Marshal(answers)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append(encodedSet, encodedAnswers...))
	benchmarkVerifyProvenanceRun(t, hex.EncodeToString(sum[:]))
}

func benchmarkVerifyProvenanceRun(t *testing.T, want string) {
	t.Helper()
	before := time.Now().UTC().Format(time.DateOnly)
	TestSearchBenchmarkRun(t)
	after := time.Now().UTC().Format(time.DateOnly)
	data, err := os.ReadFile(os.Getenv("YAGO_SEARCH_BENCHMARK_OUTPUT"))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil || len(rows) != 3 {
		t.Fatalf("rows = %d, error = %v", len(rows), err)
	}
	for _, row := range rows {
		if row["run_date"] != before && row["run_date"] != after {
			t.Errorf("run date = %v, want %s or %s", row["run_date"], before, after)
		}
		if row["input_identity"] != want {
			t.Errorf("input identity = %v, want %s", row["input_identity"], want)
		}
	}
}

func benchmarkProvenanceFiles(t *testing.T) {
	t.Helper()
	set := benchmarkSummaryFixture()
	set.Documents[0].Text = loadBenchmarkSet(t).Documents[0].Text
	directory := t.TempDir()
	paths := []string{
		filepath.Join(directory, "corpus"),
		filepath.Join(directory, "queries"),
		filepath.Join(directory, "answers"),
	}
	corpus, err := json.Marshal(set.Documents[0])
	if err != nil {
		t.Fatal(err)
	}
	query, err := json.Marshal(struct {
		ID, Query, Language, Origin string
		Judgments                   map[string]int
	}{"one", "amber compass", "en", "human", set.Queries[0].Judgments})
	if err != nil {
		t.Fatal(err)
	}
	answers := []byte(fmt.Sprintf(`{"%s":{}}`, benchmarkIdentity("one")))
	inputs := [][]byte{append(corpus, '\n'), append(query, '\n'), answers}
	for index := range paths {
		if err := os.WriteFile(paths[index], inputs[index], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("YAGO_SEARCH_BENCHMARK_CORPUS", paths[0])
	t.Setenv("YAGO_SEARCH_BENCHMARK_QUERIES", paths[1])
	t.Setenv("YAGO_SEARCH_BENCHMARK_ANSWERS", paths[2])
	t.Setenv("YAGO_SEARCH_BENCHMARK_OUTPUT", filepath.Join(directory, "rows"))
}
