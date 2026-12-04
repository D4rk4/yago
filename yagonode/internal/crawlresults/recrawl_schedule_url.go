package crawlresults

import "github.com/D4rk4/yago/yagocrawlcontract"

func recrawlScheduleURL(batch yagocrawlcontract.IngestBatch) string {
	if batch.RedirectSourceURL != "" {
		return batch.RedirectSourceURL
	}

	return batch.SourceURL
}

func redirectObservationURL(batch yagocrawlcontract.IngestBatch) string {
	if batch.Removed || batch.NotModified != nil || !hasDocument(batch.Document) ||
		batch.RedirectSourceURL == batch.SourceURL {
		return ""
	}

	return batch.RedirectSourceURL
}
