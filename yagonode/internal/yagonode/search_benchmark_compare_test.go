package yagonode

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand" // nosemgrep: go.lang.security.audit.crypto.math_random.math-random-used -- seeded PRNG for a reproducible bootstrap, not security-sensitive
	"net/http"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
)

type benchmarkSummary struct {
	Queries             int            `json:"queries"`
	JudgedQueries       int            `json:"judged_queries"`
	RecallQueries       int            `json:"recall_queries"`
	NavigationalQueries int            `json:"navigational_queries"`
	ResultsAt10         int            `json:"results_at_10"`
	LabeledAt10         int            `json:"labeled_at_10"`
	IntakeAdmitted      int            `json:"intake_admitted"`
	IntakeTotal         int            `json:"intake_total"`
	Coverage            *float64       `json:"coverage"`
	Recall              *float64       `json:"public_recall_at_100"`
	NDCG                *float64       `json:"ndcg_at_10"`
	MRR                 *float64       `json:"navigational_mrr"`
	Empty               float64        `json:"empty_share"`
	Failed              float64        `json:"failed_share"`
	IncompleteEmpty     float64        `json:"incomplete_empty_share"`
	FailureNames        map[string]int `json:"failure_names"`
	WalkFailed          float64        `json:"walk_failed_share"`
	Partial             *float64       `json:"partial_share"`
	LowerBound          *float64       `json:"lower_bound_share"`
	LostSource          float64        `json:"lost_source_share"`
	LostWebEmpty        *float64       `json:"lost_source_share_recorded_web_empty"`
	LostWebNonempty     *float64       `json:"lost_source_share_recorded_web_nonempty"`
	WebEmptyQueries     int            `json:"recorded_web_empty_queries"`
	WebNonemptyQueries  int            `json:"recorded_web_nonempty_queries"`
	PartialFailures     float64        `json:"partial_failures_share"`
	DuplicateURL        float64        `json:"duplicate_url_share_at_10"`
	DuplicateContent    *float64       `json:"duplicate_content_or_cluster_share_at_10"`
	Spam                *float64       `json:"spam_share_at_10"`
	LatencyP50          int64          `json:"latency_p50_ns"`
	LatencyP95          int64          `json:"latency_p95_ns"`
	HeapP95             uint64         `json:"heap_in_use_p95_bytes"`
	VmHWM               *uint64        `json:"vm_hwm_max_bytes"`
	ReadsP95            int64          `json:"document_reads_p95"`
	ReadBytesP95        *uint64        `json:"read_bytes_p95"`
}

type benchmarkTable struct {
	Scope               string                           `json:"scope"`
	Class               string                           `json:"class"`
	Language            string                           `json:"language"`
	Origin              string                           `json:"origin"`
	JudgmentSummary     *searchbenchmark.JudgmentSummary `json:"judgment_summary"`
	Baseline            benchmarkSummary                 `json:"baseline"`
	Candidate           benchmarkSummary                 `json:"candidate"`
	NDCGInterval        *[2]float64                      `json:"ndcg_difference_95_percent"`
	RecallInterval      *[2]float64                      `json:"public_recall_difference_95_percent"`
	PairedJudgedQueries int                              `json:"paired_judged_queries"`
	PairedRecallQueries int                              `json:"paired_recall_queries"`
	PreRerankRecall     string                           `json:"pre_rerank_recall"`
	SpamAvailability    string                           `json:"spam_availability"`
}

type (
	benchmarkGroup struct{ scope, class, language, origin string }
	benchmarkPair  struct{ baseline, candidate benchmarkResult }
)

func compareBenchmarkResults(baseline, candidate []benchmarkResult) ([]benchmarkTable, error) {
	if len(baseline) == 0 || len(baseline) != len(candidate) {
		return nil, errors.New("benchmark rows are missing")
	}
	candidates := make(map[string]benchmarkResult, len(candidate))
	for _, row := range candidate {
		key := row.ID + "\x00" + row.Scope
		if row.ID == "" || candidates[key].ID != "" {
			return nil, errors.New("candidate row identity is invalid")
		}
		candidates[key] = row
	}
	summary := baseline[0].JudgmentSummary
	groups, seen := map[benchmarkGroup][]benchmarkPair{}, map[string]bool{}
	for _, row := range baseline {
		key := row.ID + "\x00" + row.Scope
		other, found := candidates[key]
		if !found || seen[key] || !benchmarkRowsPair(row, other) ||
			!benchmarkSummariesEqual(summary, row.JudgmentSummary) ||
			!benchmarkSummariesEqual(summary, other.JudgmentSummary) {
			return nil, errors.New("benchmark rows do not pair")
		}
		seen[key] = true
		for _, class := range append(slices.Clone(row.Classes), "all") {
			for _, language := range []string{row.Language, "all"} {
				group := benchmarkGroup{row.Scope, class, language, row.Origin}
				groups[group] = append(groups[group], benchmarkPair{row, other})
			}
		}
	}
	keys := make([]benchmarkGroup, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		return a.scope+"\x00"+a.class+"\x00"+a.language+"\x00"+a.origin < b.scope+"\x00"+b.class+"\x00"+b.language+"\x00"+b.origin
	})
	tables := make([]benchmarkTable, 0, len(keys))
	for _, key := range keys {
		table, err := benchmarkCompareGroup(key, groups[key])
		if err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	return tables, nil
}

func benchmarkSummariesEqual(left, right *searchbenchmark.JudgmentSummary) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.SharedDocuments == right.SharedDocuments &&
		maps.Equal(
			left.HumanByClass,
			right.HumanByClass,
		) && maps.Equal(left.MissingByClass, right.MissingByClass)
}

func benchmarkRowsPair(row, other benchmarkResult) bool {
	return benchmarkProvenancePairs(row, other) &&
		row.Query == other.Query && row.Labels == other.Labels && row.Origin == other.Origin &&
		row.Language == other.Language && row.Split == other.Split && slices.Equal(row.Classes, other.Classes) &&
		row.RecordedWebEmpty == other.RecordedWebEmpty &&
		row.Judgment.Navigational == other.Judgment.Navigational &&
		maps.Equal(row.Judgment.RelevantClusters, other.Judgment.RelevantClusters)
}

func benchmarkProvenancePairs(left, right benchmarkResult) bool {
	first, err := time.Parse(time.DateOnly, left.RunDate)
	if err != nil {
		return false
	}
	second, err := time.Parse(time.DateOnly, right.RunDate)
	if err != nil || first.Sub(second) > 24*time.Hour || second.Sub(first) > 24*time.Hour {
		return false
	}
	identity, err := hex.DecodeString(left.InputIdentity)
	return err == nil && len(identity) == 32 && left.InputIdentity == right.InputIdentity
}

func benchmarkCompareGroup(key benchmarkGroup, pairs []benchmarkPair) (benchmarkTable, error) {
	first, second := make([]benchmarkResult, len(pairs)), make([]benchmarkResult, len(pairs))
	for i, pair := range pairs {
		first[i], second[i] = pair.baseline, pair.candidate
	}
	baseline, a, err := benchmarkSummarize(first)
	if err != nil {
		return benchmarkTable{}, err
	}
	candidate, b, err := benchmarkSummarize(second)
	if err != nil {
		return benchmarkTable{}, err
	}
	var ndcg, recall []float64
	for i := range a {
		if a[i] != nil && b[i] != nil {
			ndcg = append(ndcg, b[i].NDCGAt10-a[i].NDCGAt10)
			recall = append(recall, b[i].RecallAt100-a[i].RecallAt100)
		}
	}
	spam := "available: synthetic document labels"
	if key.origin != "synthetic" {
		spam = "not available: no spam labels"
	}
	return benchmarkTable{
		Scope:           key.scope,
		Class:           key.class,
		Language:        key.language,
		Origin:          key.origin,
		JudgmentSummary: pairs[0].baseline.JudgmentSummary,
		Baseline:        baseline,
		Candidate:       candidate,
		NDCGInterval:    benchmarkBootstrap(ndcg),
		RecallInterval: benchmarkBootstrap(
			recall,
		),
		PairedJudgedQueries: len(ndcg),
		PairedRecallQueries: len(recall),
		PreRerankRecall:     "not available: retrieval stage is not exposed",
		SpamAvailability:    spam,
	}, nil
}

type benchmarkTotals struct {
	summary                             benchmarkSummary
	metrics                             []*searcheval.QueryMetrics
	latencies, reads                    []int64
	heaps, readBytes, highWater         []uint64
	partial, lower, urls, content, spam int
	lostWebEmpty, lostWebNonempty       int
	partialKnown, lowerKnown            bool
	ndcg, recall, mrr                   float64
}

func benchmarkSummarize(
	rows []benchmarkResult,
) (benchmarkSummary, []*searcheval.QueryMetrics, error) {
	totals := benchmarkTotals{
		summary:      benchmarkSummary{Queries: len(rows), FailureNames: map[string]int{}},
		metrics:      make([]*searcheval.QueryMetrics, len(rows)),
		partialKnown: true,
		lowerKnown:   true,
	}
	for i, row := range rows {
		if row.Status != http.StatusOK {
			row.Results, row.DeepResults = nil, nil
		}
		if row.Status != http.StatusOK || row.WalkFailed {
			totals.summary.Failed++
		}
		totals.addResources(row)
		if len(row.Judgment.RelevantClusters) == 0 {
			continue
		}
		first, err := searcheval.EvaluateHeldout(
			[]searcheval.QueryObservation{benchmarkObservation(row, row.Results)},
		)
		if err != nil {
			return benchmarkSummary{}, nil, fmt.Errorf("evaluate benchmark first page: %w", err)
		}
		if row.WalkFailed {
			row.DeepResults = nil
		}
		deep, err := searcheval.EvaluateHeldout(
			[]searcheval.QueryObservation{benchmarkObservation(row, row.DeepResults)},
		)
		if err != nil {
			return benchmarkSummary{}, nil, fmt.Errorf("evaluate benchmark page walk: %w", err)
		}
		value := first.Queries[0]
		value.RecallAt100 = deep.Queries[0].RecallAt100
		totals.metrics[i] = &value
		totals.summary.JudgedQueries++
		totals.summary.RecallQueries++
		totals.ndcg += value.NDCGAt10
		totals.recall += value.RecallAt100
		if value.Navigational {
			totals.summary.NavigationalQueries++
			totals.mrr += value.NavigationalReciprocalRank
		}
	}
	totals.finish(rows[0].Origin)
	return totals.summary, totals.metrics, nil
}

func (totals *benchmarkTotals) addResources(row benchmarkResult) {
	s := &totals.summary
	s.IntakeTotal += row.IntakeTotal
	s.IntakeAdmitted += row.IntakeAdmitted
	if len(row.Results) == 0 {
		s.Empty++
		if row.Status == http.StatusOK && (row.LostSource || row.PartialFailures) {
			s.IncompleteEmpty++
		}
	}
	for _, failure := range row.FailureNames {
		s.FailureNames[failure.Source+"/"+failure.Stage+"/"+failure.Cause]++
	}
	if row.WalkFailed {
		s.WalkFailed++
	}
	if row.RecordedWebEmpty {
		s.WebEmptyQueries++
		if row.LostSource {
			totals.lostWebEmpty++
		}
	} else {
		s.WebNonemptyQueries++
		if row.LostSource {
			totals.lostWebNonempty++
		}
	}
	if row.LostSource {
		s.LostSource++
	}
	if row.PartialFailures {
		s.PartialFailures++
	}
	if row.Partial == nil {
		totals.partialKnown = false
	} else if *row.Partial {
		totals.partial++
	}
	if row.LowerBound == nil {
		totals.lowerKnown = false
	} else if *row.LowerBound {
		totals.lower++
	}
	totals.latencies = append(totals.latencies, row.LatencyNanos)
	totals.reads = append(totals.reads, row.Reads)
	totals.heaps = append(totals.heaps, row.HeapBytes)
	if row.ReadBytes != nil {
		totals.readBytes = append(totals.readBytes, *row.ReadBytes)
	}
	if row.VmHWMBytes != nil {
		totals.highWater = append(totals.highWater, *row.VmHWMBytes)
	}
	urls, content, spam, count, labeled := benchmarkDuplicates(row.Results)
	totals.urls += urls
	totals.content += content
	totals.spam += spam
	s.ResultsAt10 += count
	s.LabeledAt10 += labeled
}

func (totals *benchmarkTotals) finish(origin string) {
	s := &totals.summary
	if s.IntakeTotal > 0 {
		s.Coverage = benchmarkFloat(float64(s.IntakeAdmitted) / float64(s.IntakeTotal))
	}
	if s.JudgedQueries > 0 {
		s.NDCG = benchmarkFloat(totals.ndcg / float64(s.JudgedQueries))
	}
	if s.RecallQueries > 0 {
		s.Recall = benchmarkFloat(totals.recall / float64(s.RecallQueries))
	}
	if s.NavigationalQueries > 0 {
		s.MRR = benchmarkFloat(totals.mrr / float64(s.NavigationalQueries))
	}
	n := float64(s.Queries)
	s.Empty, s.Failed, s.WalkFailed = s.Empty/n, s.Failed/n, s.WalkFailed/n
	s.IncompleteEmpty /= n
	s.LostSource, s.PartialFailures = s.LostSource/n, s.PartialFailures/n
	if s.WebEmptyQueries > 0 {
		s.LostWebEmpty = benchmarkFloat(float64(totals.lostWebEmpty) / float64(s.WebEmptyQueries))
	}
	if s.WebNonemptyQueries > 0 {
		s.LostWebNonempty = benchmarkFloat(
			float64(totals.lostWebNonempty) / float64(s.WebNonemptyQueries),
		)
	}
	if totals.partialKnown {
		s.Partial = benchmarkFloat(float64(totals.partial) / n)
	}
	if totals.lowerKnown {
		s.LowerBound = benchmarkFloat(float64(totals.lower) / n)
	}
	if s.ResultsAt10 > 0 {
		s.DuplicateURL = float64(totals.urls) / float64(s.ResultsAt10)
	}
	if s.LabeledAt10 > 0 {
		s.DuplicateContent = benchmarkFloat(float64(totals.content) / float64(s.LabeledAt10))
		if origin == "synthetic" {
			s.Spam = benchmarkFloat(float64(totals.spam) / float64(s.LabeledAt10))
		}
	}
	s.LatencyP50, s.LatencyP95 = benchmarkPercentile(
		totals.latencies,
		.5,
	), benchmarkPercentile(
		totals.latencies,
		.95,
	)
	s.ReadsP95, s.HeapP95 = benchmarkPercentile(
		totals.reads,
		.95,
	), benchmarkPercentile(
		totals.heaps,
		.95,
	)
	if len(totals.readBytes) == s.Queries {
		v := benchmarkPercentile(totals.readBytes, .95)
		s.ReadBytesP95 = &v
	}
	if len(totals.highWater) == s.Queries {
		v := benchmarkPercentile(totals.highWater, 1)
		s.VmHWM = &v
	}
}

func benchmarkDuplicates(results []benchmarkCandidate) (int, int, int, int, int) {
	urls, contents, clusters := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var duplicateURL, duplicateContent, spam, labeled int
	for _, row := range results[:min(10, len(results))] {
		if urls[row.ID] {
			duplicateURL++
		}
		urls[row.ID] = true
		if row.Content == "" {
			continue
		}
		labeled++
		if contents[row.Content] || row.Cluster != "" && clusters[row.Cluster] {
			duplicateContent++
		}
		contents[row.Content] = true
		if row.Cluster != "" {
			clusters[row.Cluster] = true
		}
		if row.Spam {
			spam++
		}
	}
	return duplicateURL, duplicateContent, spam, min(10, len(results)), labeled
}

func benchmarkFloat(value float64) *float64 { return &value }

func benchmarkPercentile[T ~int64 | ~uint64](values []T, fraction float64) T {
	slices.Sort(values)
	return values[max(0, int(math.Ceil(fraction*float64(len(values))))-1)]
}

func benchmarkBootstrap(differences []float64) *[2]float64 {
	if len(differences) == 0 {
		return nil
	}
	random := rand.New(rand.NewSource(20261228))
	means := make([]float64, 10000)
	for i := range means {
		for range differences {
			means[i] += differences[random.Intn(len(differences))]
		}
		means[i] /= float64(len(differences))
	}
	slices.Sort(means)
	interval := [2]float64{means[249], means[9749]}
	return &interval
}

func TestSearchBenchmarkCompare(t *testing.T) {
	baselinePath, candidatePath, output := os.Getenv(
		"YAGO_SEARCH_BENCHMARK_BASELINE",
	), os.Getenv(
		"YAGO_SEARCH_BENCHMARK_CANDIDATE",
	), os.Getenv(
		"YAGO_SEARCH_BENCHMARK_COMPARISON",
	)
	if baselinePath == "" && candidatePath == "" && output == "" {
		return
	}
	if baselinePath == "" || candidatePath == "" || output == "" {
		t.Fatal("all comparison paths are required")
	}
	read := func(path string) []benchmarkResult {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal("read benchmark rows")
		}
		var rows []benchmarkResult
		if json.Unmarshal(data, &rows) != nil {
			t.Fatal("decode benchmark rows")
		}
		return rows
	}
	tables, err := compareBenchmarkResults(read(baselinePath), read(candidatePath))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(tables, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, data, 0o600); err != nil {
		t.Fatal("write comparison")
	}
}
