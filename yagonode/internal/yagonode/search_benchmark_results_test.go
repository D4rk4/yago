package yagonode

import (
	"encoding/json"
	"slices"

	"github.com/D4rk4/yago/yagonode/internal/searcheval"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
)

type benchmarkCandidate struct {
	ID      string `json:"id"`
	Content string `json:"content,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	Spam    bool   `json:"spam,omitempty"`
}

type benchmarkFailure struct {
	Source string `json:"source"`
	Stage  string `json:"stage"`
	Cause  string `json:"cause"`
}

type benchmarkResult struct {
	RunDate          string                           `json:"run_date"`
	InputIdentity    string                           `json:"input_identity"`
	ID               string                           `json:"id"`
	Query            string                           `json:"query_identity"`
	Labels           string                           `json:"label_identity"`
	Scope            string                           `json:"scope"`
	Origin           string                           `json:"origin"`
	Split            string                           `json:"split"`
	Classes          []string                         `json:"classes"`
	Language         string                           `json:"language"`
	JudgmentSummary  *searchbenchmark.JudgmentSummary `json:"judgment_summary"`
	Judgment         searcheval.CanonicalJudgment     `json:"judgment"`
	Results          []benchmarkCandidate             `json:"results"`
	DeepResults      []benchmarkCandidate             `json:"deep_results"`
	WalkFailed       bool                             `json:"walk_failed"`
	IntakeTotal      int                              `json:"intake_total"`
	IntakeAdmitted   int                              `json:"intake_admitted"`
	Status           int                              `json:"status"`
	LatencyNanos     int64                            `json:"latency_ns"`
	Reads            int64                            `json:"document_reads"`
	Partial          *bool                            `json:"partial"`
	LowerBound       *bool                            `json:"lower_bound"`
	LostSource       bool                             `json:"lost_source"`
	RecordedWebEmpty bool                             `json:"recorded_web_empty"`
	PartialFailures  bool                             `json:"partial_failures"`
	FailureNames     []benchmarkFailure               `json:"failure_names"`
	HeapBytes        uint64                           `json:"heap_in_use_bytes"`
	VmHWMBytes       *uint64                          `json:"vm_hwm_bytes"`
	ReadBytes        *uint64                          `json:"read_bytes"`
}

func benchmarkMakeResult(
	query searchbenchmark.JudgedQuery,
	scope string,
	urls []string,
	docs map[string]searchbenchmark.Document,
) benchmarkResult {
	labels, _ := json.Marshal(query.Judgments)
	row := benchmarkResult{
		ID:       benchmarkIdentity(query.ID),
		Query:    benchmarkIdentity(query.Query),
		Labels:   benchmarkIdentity(string(labels)),
		Scope:    scope,
		Origin:   query.Origin,
		Split:    query.Split,
		Classes:  slices.Clone(query.Classes),
		Language: query.Language,
	}
	row.Judgment = searcheval.CanonicalJudgment{
		RelevantClusters: map[string]int{},
		Navigational:     slices.Contains(query.Classes, "navigational"),
	}
	for rawURL, grade := range query.Judgments {
		if grade <= 0 || scope == "local" && !benchmarkLocal(rawURL) {
			continue
		}
		row.IntakeTotal++
		if benchmarkAdmissionRule(docs[rawURL]) == "" {
			row.IntakeAdmitted++
		}
		cluster := benchmarkIdentity(rawURL)
		if docs[rawURL].Cluster != "" {
			cluster = benchmarkIdentity(docs[rawURL].Cluster)
		}
		row.Judgment.RelevantClusters[cluster] = max(row.Judgment.RelevantClusters[cluster], grade)
	}
	row.Results = benchmarkCandidates(query.Origin, urls, docs)
	return row
}

func benchmarkCandidates(
	origin string,
	urls []string,
	docs map[string]searchbenchmark.Document,
) []benchmarkCandidate {
	if len(urls) == 0 {
		return nil
	}
	candidates := make([]benchmarkCandidate, 0, len(urls))
	for _, rawURL := range urls {
		candidate := benchmarkCandidate{ID: benchmarkIdentity(rawURL)}
		if doc, found := docs[rawURL]; found {
			candidate.Content = benchmarkIdentity(doc.Text)
			if doc.Cluster != "" {
				candidate.Cluster = benchmarkIdentity(doc.Cluster)
			}
			candidate.Spam = origin == "synthetic" && doc.Spam
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

func benchmarkObservation(
	row benchmarkResult,
	candidates []benchmarkCandidate,
) searcheval.QueryObservation {
	observation := searcheval.QueryObservation{ID: row.ID, Judgment: row.Judgment}
	for _, candidate := range candidates {
		observation.Candidates = append(
			observation.Candidates,
			searcheval.RankedCandidate{URL: candidate.ID, CanonicalCluster: candidate.Cluster},
		)
	}
	return observation
}
