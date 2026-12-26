package metrics

import "github.com/prometheus/client_golang/prometheus"

type qualityOutcomes struct {
	refusals  *prometheus.CounterVec
	demotions *prometheus.CounterVec
}

func newQualityOutcomes(registry prometheus.Registerer) qualityOutcomes {
	outcomes := qualityOutcomes{
		refusals: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crawl_ingest_quality_refusals_total",
			Help: "Crawl ingest documents refused by quality rule.",
		}, []string{"rule"}),
		demotions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crawl_ingest_quality_demotions_total",
			Help: "Absorbed documents with a content-quality reduction by cause.",
		}, []string{"cause"}),
	}
	registry.MustRegister(outcomes.refusals, outcomes.demotions)
	return outcomes
}

func (m *CrawlMetrics) ObserveQualityRefusal(reason string) {
	switch reason {
	case "empty", "lorem-ipsum", "repeated-ngram":
	default:
		reason = "other"
	}
	m.qualityOutcomes.refusals.WithLabelValues(reason).Inc()
}

func (m *CrawlMetrics) ObserveQualityDemotion(reason string) {
	switch reason {
	case "function-words", "symbols", "alphabetic", "repetition":
	default:
		reason = "other"
	}
	m.qualityOutcomes.demotions.WithLabelValues(reason).Inc()
}
