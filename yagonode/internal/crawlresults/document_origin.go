package crawlresults

import (
	"github.com/D4rk4/yago/yagocrawlcontract"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func downloadedDocumentOrigin(document yagocrawlcontract.DocumentIngest) string {
	if !document.FetchedAt.IsZero() {
		return documentstore.ContentOriginPage
	}
	return ""
}
