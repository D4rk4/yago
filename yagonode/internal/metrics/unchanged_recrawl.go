package metrics

import "github.com/prometheus/client_golang/prometheus"

func newUnchangedRecrawls(registry prometheus.Registerer) prometheus.Counter {
	unchangedRecrawls := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_unchanged_recrawls_total",
		Help: "Absorbed crawl ingest batches whose page equals the stored " +
			"document, so the node wrote no document, metadata, or postings.",
	})
	registry.MustRegister(unchangedRecrawls)

	return unchangedRecrawls
}

func (m *CrawlMetrics) ObserveUnchangedRecrawl() {
	m.unchangedRecrawls.Inc()
}
