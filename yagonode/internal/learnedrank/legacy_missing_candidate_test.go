package learnedrank

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func TestLegacySnapshotKeepsUnmeasuredTextNeutralDuringRanking(t *testing.T) {
	coverage, found := rankingFeatureIndex(searchcore.SignalTermCoverage.Name())
	if !found {
		t.Fatal("coverage feature is missing")
	}
	original := mustSnapshot(t, "legacy", mustLinearModel(t, linearWeights(map[int]float64{
		coverage: 1,
	})))
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	legacyJSON := strings.Replace(
		string(encoded),
		"yago-linear-lambdarank-v2",
		"yago-linear-lambdarank-v1",
		1,
	)
	legacy, err := ParseSnapshot([]byte(legacyJSON))
	if err != nil {
		t.Fatal(err)
	}
	ranker, err := NewRanker(3)
	if err != nil {
		t.Fatal(err)
	}
	if err := ranker.Activate(legacy); err != nil {
		t.Fatal(err)
	}
	results := []searchcore.Result{
		{URL: "https://example.test/unknown", Evidence: retrievalEvidence(3)},
		{
			URL:      "https://example.test/low",
			Evidence: retrievalEvidence(2).With(searchcore.SignalTermCoverage, 0.4),
		},
		{
			URL:      "https://example.test/high",
			Evidence: retrievalEvidence(1).With(searchcore.SignalTermCoverage, 0.8),
		},
	}
	outcome, err := ranker.Rerank(searchcore.Request{Query: "amber", Explain: true}, results)
	if err != nil {
		t.Fatal(err)
	}
	checkLegacyLinearExplanations(t, outcome, coverage)
	predicted, err := ranker.Rerank(searchcore.Request{Query: "amber"}, results)
	if err != nil {
		t.Fatal(err)
	}
	if predicted.Results[1].URL != "https://example.test/unknown" {
		t.Fatalf("unmeasured candidate position = %v", resultURLs(predicted.Results))
	}
	results[1].Evidence = retrievalEvidence(2).With(searchcore.SignalTermCoverage, 0)
	zeroOutcome, err := ranker.Rerank(searchcore.Request{Query: "amber", Explain: true}, results)
	if err != nil {
		t.Fatal(err)
	}
	zeroFound := false
	for _, explanation := range zeroOutcome.Explanations {
		if explanation.Identity == "url:https://example.test/low" {
			zeroFound = true
			signal := explanation.Signals[coverage]
			if !signal.Known || !signal.Used || signal.Contribution == 0 {
				t.Fatalf("measured zero coverage = %#v", signal)
			}
		}
	}
	if !zeroFound {
		t.Fatal("measured zero candidate explanation is missing")
	}
	encodedAgain, err := json.Marshal(legacy)
	if err != nil || string(encodedAgain) != legacyJSON {
		t.Fatalf("legacy snapshot changed: %s, %v", encodedAgain, err)
	}
}

func checkLegacyLinearExplanations(t *testing.T, outcome Outcome, coverage int) {
	t.Helper()
	seen := 0
	for _, explanation := range outcome.Explanations {
		signal := explanation.Signals[coverage]
		switch explanation.Identity {
		case "url:https://example.test/unknown":
			if signal.Known || signal.Used || signal.Contribution != 0 {
				t.Fatalf("unmeasured coverage = %#v", signal)
			}
			seen++
		case "url:https://example.test/low":
			if !signal.Known || !signal.Used || signal.Contribution == 0 {
				t.Fatalf("measured low coverage = %#v", signal)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("candidate explanations found = %d", seen)
	}
}

func TestLegacyHistogramKeepsUnmeasuredTextNeutralDuringRanking(t *testing.T) {
	coverage, found := rankingFeatureIndex(searchcore.SignalTermCoverage.Name())
	if !found {
		t.Fatal("coverage feature is missing")
	}
	definitions, err := json.Marshal(FeatureDefinitions())
	if err != nil {
		t.Fatal(err)
	}
	model := fmt.Sprintf(
		`{"format":"yago-histogram-lambdamart-v1","features":%s,"learning_rate":1,`+
			`"trees":[{"interaction_group":"coverage","allowed_feature_indices":[%d],`+
			`"root":{"feature":%d,"threshold":0,"left":{"leaf":-1},"right":{"leaf":1}}}]}`,
		definitions, coverage, coverage,
	)
	legacyJSON := snapshotDocumentJSON(
		t,
		SnapshotJSONFormat,
		"legacy-tree",
		ModelHistogramLambdaMART,
		model,
	)
	legacy, err := ParseSnapshot(legacyJSON)
	if err != nil {
		t.Fatal(err)
	}
	ranker, err := NewRanker(3)
	if err != nil {
		t.Fatal(err)
	}
	if err := ranker.Activate(legacy); err != nil {
		t.Fatal(err)
	}
	results := []searchcore.Result{
		{URL: "https://example.test/unknown", Evidence: retrievalEvidence(3)},
		{
			URL:      "https://example.test/low",
			Evidence: retrievalEvidence(2).With(searchcore.SignalTermCoverage, 0.4),
		},
		{
			URL:      "https://example.test/high",
			Evidence: retrievalEvidence(1).With(searchcore.SignalTermCoverage, 0.8),
		},
	}
	outcome, err := ranker.Rerank(searchcore.Request{Query: "amber", Explain: true}, results)
	if err != nil {
		t.Fatal(err)
	}
	checkLegacyHistogramExplanations(t, outcome)
	predicted, err := ranker.Rerank(searchcore.Request{Query: "amber"}, results)
	if err != nil {
		t.Fatal(err)
	}
	if predicted.Results[1].URL != "https://example.test/unknown" {
		t.Fatalf("unmeasured candidate position = %v", resultURLs(predicted.Results))
	}
	results[1].Evidence = retrievalEvidence(2).With(searchcore.SignalTermCoverage, 0)
	zeroOutcome, err := ranker.Rerank(searchcore.Request{Query: "amber", Explain: true}, results)
	if err != nil {
		t.Fatal(err)
	}
	zeroFound := false
	for _, explanation := range zeroOutcome.Explanations {
		if explanation.Identity == "url:https://example.test/low" {
			zeroFound = true
			decision := explanation.Trees[0].Decisions[0]
			if !decision.Known || decision.TerminatedMissing ||
				explanation.Trees[0].Contribution == 0 {
				t.Fatalf("measured zero coverage decision = %#v", explanation.Trees[0])
			}
		}
	}
	if !zeroFound {
		t.Fatal("measured zero candidate explanation is missing")
	}
	encodedAgain, err := json.Marshal(legacy)
	if err != nil || string(encodedAgain) != string(legacyJSON) {
		t.Fatalf("legacy snapshot changed: %s, %v", encodedAgain, err)
	}
}

func checkLegacyHistogramExplanations(t *testing.T, outcome Outcome) {
	t.Helper()
	seen := 0
	for _, explanation := range outcome.Explanations {
		decision := explanation.Trees[0].Decisions[0]
		switch explanation.Identity {
		case "url:https://example.test/unknown":
			if decision.Known || !decision.TerminatedMissing ||
				explanation.Trees[0].Contribution != 0 {
				t.Fatalf("unmeasured coverage decision = %#v", explanation.Trees[0])
			}
			seen++
		case "url:https://example.test/low":
			if !decision.Known || decision.TerminatedMissing ||
				explanation.Trees[0].Contribution == 0 {
				t.Fatalf("measured low coverage decision = %#v", explanation.Trees[0])
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("candidate explanations found = %d", seen)
	}
}
