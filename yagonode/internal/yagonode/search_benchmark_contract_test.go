package yagonode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/shardvault"
	"github.com/D4rk4/yago/yagonode/internal/yacysearch"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
)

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

func TestSearchBenchmarkFailedRequestsAreMeasured(t *testing.T) {
	row := benchmarkResult{
		ID: "failed", Scope: "local", Origin: "synthetic", Classes: []string{"short"},
		Language: "en", Status: http.StatusServiceUnavailable,
		Judgment: searcheval.CanonicalJudgment{RelevantClusters: map[string]int{"positive": 1}},
	}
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
	tables, err := compareBenchmarkResults([]benchmarkResult{row}, []benchmarkResult{row})
	if err != nil || len(tables) != 4 {
		t.Fatalf("groups = %d, error = %v", len(tables), err)
	}
	other := row
	other.Judgment.RelevantClusters = map[string]int{"different": 1}
	for _, pair := range [][2]benchmarkResult{{row, other}, {other, row}} {
		if _, err := compareBenchmarkResults(
			[]benchmarkResult{pair[0]},
			[]benchmarkResult{pair[1]},
		); err != nil {
			t.Fatal("version-dependent judgments did not pair")
		}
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
		if row.Scope == "global" && row.ID == benchmarkIdentity("answer") &&
			!slices.ContainsFunc(
				row.Results,
				func(candidate benchmarkCandidate) bool { return candidate.ID == benchmarkIdentity(doc.URL) },
			) {
			t.Fatal("recorded web answer missing after empty answer")
		}
	}
	checkBenchmarkWebAnswers(t, queries, answers, doc)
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
