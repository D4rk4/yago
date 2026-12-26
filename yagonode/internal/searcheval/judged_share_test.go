package searcheval

import (
	"math"
	"testing"
)

func TestJudgedShareDistinguishesZeroFromAbsent(t *testing.T) {
	judgment := CanonicalJudgment{RelevantClusters: map[string]int{"positive": 3, "zero": 0}}
	candidates := []RankedCandidate{
		{URL: "positive"}, {URL: "zero"}, {URL: "absent"},
	}
	if got := judgedShare(candidates, judgment, 10); got != 2.0/3 {
		t.Fatalf("judged share = %v, want 2/3", got)
	}
	if got := judgedShare(candidates, judgment, 1); got != 1 {
		t.Fatalf("judged first result = %v, want 1", got)
	}
	if got := judgedShare(candidates[2:], judgment, 10); got != 0 {
		t.Fatalf("unjudged result = %v, want 0", got)
	}
	if got := judgedShare(nil, judgment, 10); got != 0 {
		t.Fatalf("empty results = %v, want 0", got)
	}
	observations := []QueryObservation{
		{ID: "mixed", Judgment: judgment, Candidates: candidates},
		{ID: "judged", Judgment: judgment, Candidates: candidates[:1]},
	}
	report, err := EvaluateHeldout(observations)
	if err != nil || math.Abs(report.Metrics.JudgedShareAt10-5.0/6) > 1e-12 {
		t.Fatalf("mean judged share = %v, err=%v", report.Metrics.JudgedShareAt10, err)
	}
	if report.Queries[0].NDCGAt10 != 1 {
		t.Fatalf("judged result changed: %+v", report.Queries[0])
	}
	unjudgedFirst, err := EvaluateHeldout([]QueryObservation{{
		ID: "unjudged-first", Judgment: judgment,
		Candidates: []RankedCandidate{{URL: "absent"}, {URL: "positive"}},
	}})
	if err != nil || math.Abs(unjudgedFirst.Metrics.NDCGAt10-1/math.Log2(3)) > 1e-12 {
		t.Fatalf("unjudged zero gain handling = %+v, %v", unjudgedFirst.Metrics, err)
	}
}

func TestDeepObservationSeparatesMetricsAndRejectsMissingIdentity(t *testing.T) {
	observation := QueryObservation{
		ID: "synthetic",
		Judgment: CanonicalJudgment{
			RelevantClusters: map[string]int{"serving": 3}, Navigational: true,
		},
		Candidates: []RankedCandidate{{URL: "serving"}},
		Deep: &DeepRanking{
			Judgment: CanonicalJudgment{RelevantClusters: map[string]int{"deep": 3}},
			Candidates: []RankedCandidate{
				{URL: "other"}, {URL: "deep", Unsafe: true},
			},
		},
	}
	metrics, err := MeasureObservation(observation)
	if err != nil || metrics.NDCGAt10 != 1 || metrics.JudgedShareAt10 != 1 ||
		metrics.RecallAt100 != 1 || metrics.RecallAt200 != 1 ||
		metrics.NavigationalReciprocalRank != 0.5 || metrics.UnsafeErrors != 1 ||
		metrics.UnsafeExposureAt10 != 0 {
		t.Fatalf("separate metrics = %+v, %v", metrics, err)
	}
	observation.Deep.Candidates[0] = RankedCandidate{}
	if _, err := MeasureObservation(observation); err == nil {
		t.Fatal("deep candidate without identity was accepted")
	}
}
