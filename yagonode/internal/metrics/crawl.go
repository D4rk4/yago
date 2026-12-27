package metrics

import "github.com/prometheus/client_golang/prometheus"

type CrawlMetrics struct {
	absorbed           prometheus.Counter
	deferred           prometheus.Counter
	rejected           prometheus.Counter
	lowQuality         prometheus.Counter
	scheduleFailures   prometheus.Counter
	bytes              prometheus.Counter
	urls               prometheus.Counter
	postings           prometheus.Counter
	conditionalRecrawl conditionalRecrawlOutcomes
	unchangedRecrawls  prometheus.Counter
	qualityOutcomes    qualityOutcomes
}

func NewCrawlMetrics(registry prometheus.Registerer) *CrawlMetrics {
	absorbed := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_batches_total",
		Help: "Crawl ingest batches absorbed into the index.",
	})
	deferred := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_deferrals_total",
		Help: "Crawl ingest batches deferred back to the queue.",
	})
	rejected := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_rejections_total",
		Help: "Malformed crawl ingest batches dropped without absorbing.",
	})
	bytes := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_content_bytes_total",
		Help: "Extracted content bytes absorbed from crawl ingest.",
	})
	urls := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_urls_total",
		Help: "URL metadata rows absorbed from crawl ingest.",
	})
	postings := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_postings_total",
		Help: "Postings absorbed from crawl ingest.",
	})
	lowQuality := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_low_quality_total",
		Help: "Crawl ingest batches rejected by the content-quality gate.",
	})
	scheduleFailures := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crawl_ingest_schedule_failures_total",
		Help: "Stored pages whose durable crawl profile or recrawl entry could " +
			"not be written, so they stay searchable but unscheduled for refresh " +
			"until a later dispatch supplies one.",
	})
	registry.MustRegister(
		absorbed, deferred, rejected, lowQuality, bytes, urls, postings,
		scheduleFailures,
	)

	return &CrawlMetrics{
		absorbed:           absorbed,
		deferred:           deferred,
		scheduleFailures:   scheduleFailures,
		rejected:           rejected,
		lowQuality:         lowQuality,
		bytes:              bytes,
		urls:               urls,
		postings:           postings,
		conditionalRecrawl: newConditionalRecrawlOutcomes(registry),
		unchangedRecrawls:  newUnchangedRecrawls(registry),
		qualityOutcomes:    newQualityOutcomes(registry),
	}
}

func (m *CrawlMetrics) ObserveAbsorbed(contentBytes, urls, postings int) {
	m.absorbed.Inc()
	m.bytes.Add(float64(contentBytes))
	m.urls.Add(float64(urls))
	m.postings.Add(float64(postings))
}

func (m *CrawlMetrics) ObserveDeferred() {
	m.deferred.Inc()
}

func (m *CrawlMetrics) ObserveRejected() {
	m.rejected.Inc()
}

func (m *CrawlMetrics) ObserveLowQuality() {
	m.lowQuality.Inc()
}

func (m *CrawlMetrics) ObserveScheduleFailure() {
	m.scheduleFailures.Inc()
}
