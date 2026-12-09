// Package redirectpurge sweeps already-indexed search-engine click-tracking
// documents out of the live corpus (SEARCH-29). SEARCH-28 stopped new
// bing.com/ck/a redirect targets from being indexed, but documents ingested
// before that fix keep polluting results until removed; the sweep runs once
// in the background at startup in bounded batches and deletes them from both
// the search index and the document vault. A durable checkpoint resumes an
// interrupted pass and skips the sweep after a complete pass of the current
// rule version.
package redirectpurge

import (
	"context"
	"net/url"
	"strings"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

// Sweeper walks the stored corpus once and removes tracking-redirect pages.
type Sweeper struct {
	batches     documentstore.StoredDocumentBatchReader
	checkpoints SweepCheckpoints
	purge       func(context.Context, []string, []yagomodel.Hash) error
	hashURL     func(string) (yagomodel.URLHash, error)
}

// New wires a sweeper; any nil dependency disables it.
func New(
	batches documentstore.StoredDocumentBatchReader,
	checkpoints SweepCheckpoints,
	purge func(context.Context, []string, []yagomodel.Hash) error,
) *Sweeper {
	if batches == nil || checkpoints == nil || purge == nil {
		return nil
	}

	return &Sweeper{
		batches:     batches,
		checkpoints: checkpoints,
		purge:       purge,
		hashURL:     yagomodel.HashURL,
	}
}

// IsTrackingRedirect reports whether rawURL is a search-engine click-tracking
// address rather than a destination page. Today that means Bing's /ck/
// redirects — the family SEARCH-28 decodes at ingest; a tracking URL is junk
// in the corpus regardless of whether its destination can be recovered.
func IsTrackingRedirect(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "bing.com" && !strings.HasSuffix(host, ".bing.com") {
		return false
	}

	return strings.HasPrefix(parsed.EscapedPath(), "/ck/")
}
