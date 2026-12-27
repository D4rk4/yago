package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestQualityOutcomeLabelsAreBounded(t *testing.T) {
	registry := prometheus.NewRegistry()
	metrics := NewCrawlMetrics(registry)
	for _, reason := range []string{"empty", "lorem-ipsum", "repeated-ngram", "https://example.org/private"} {
		metrics.ObserveQualityRefusal(reason)
	}
	for _, reason := range []string{"function-words", "symbols", "alphabetic", "repetition", "https://example.org/private"} {
		metrics.ObserveQualityDemotion(reason)
	}
	for _, reason := range []string{"empty", "lorem-ipsum", "repeated-ngram", "other"} {
		if got := testutil.ToFloat64(
			metrics.qualityOutcomes.refusals.WithLabelValues(reason),
		); got != 1 {
			t.Fatalf("refusal %q = %v, want 1", reason, got)
		}
	}
	for _, reason := range []string{"function-words", "symbols", "alphabetic", "repetition", "other"} {
		if got := testutil.ToFloat64(
			metrics.qualityOutcomes.demotions.WithLabelValues(reason),
		); got != 1 {
			t.Fatalf("demotion %q = %v, want 1", reason, got)
		}
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if label.GetValue() == "https://example.org/private" {
					t.Fatal("unbounded refusal label was exposed")
				}
			}
		}
	}
}
