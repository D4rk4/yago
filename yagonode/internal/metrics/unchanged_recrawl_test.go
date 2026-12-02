package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCrawlMetricsCountUnchangedRecrawlsApartFromAbsorbedBatches(t *testing.T) {
	registry := prometheus.NewRegistry()
	crawl := NewCrawlMetrics(registry)

	crawl.ObserveAbsorbed(10, 1, 2)

	if unchanged := testutil.ToFloat64(crawl.unchangedRecrawls); unchanged != 0 {
		t.Fatalf("unchanged recrawls after a full ingest = %v, want 0", unchanged)
	}

	crawl.ObserveUnchangedRecrawl()

	if unchanged := testutil.ToFloat64(crawl.unchangedRecrawls); unchanged != 1 {
		t.Fatalf("unchanged recrawls = %v, want 1", unchanged)
	}
	if absorbed := testutil.ToFloat64(crawl.absorbed); absorbed != 1 {
		t.Fatalf("absorbed batches = %v, want 1", absorbed)
	}
	count, err := testutil.GatherAndCount(registry, "crawl_ingest_unchanged_recrawls_total")
	if err != nil || count != 1 {
		t.Fatalf("registered unchanged recrawl series = %d, %v, want 1", count, err)
	}
}
