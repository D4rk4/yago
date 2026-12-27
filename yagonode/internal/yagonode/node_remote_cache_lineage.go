package yagonode

import (
	"context"
	"strings"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

func remoteResultOrigin(result searchcore.Result) string {
	if len(result.PeerIdentities) > 0 {
		return documentstore.ContentOriginPeer
	}
	return ""
}

func reservableRemoteResults(results []searchcore.Result) []searchcore.Result {
	filtered := make([]searchcore.Result, 0, len(results))
	for _, result := range results {
		if len(strings.TrimSpace(result.URL)) <= yagomodel.MaximumURLIdentityBytes {
			filtered = append(filtered, result)
		}
	}
	return filtered
}

func (c remoteIndexCache) reserveRemoteLineages(
	ctx context.Context,
	results []searchcore.Result,
) (documentstore.DocumentLineageReservation, bool) {
	urls := make([]string, 0, len(results))
	for _, result := range results {
		if url := strings.TrimSpace(result.URL); url != "" {
			urls = append(urls, url)
		}
	}
	reservation, err := c.receiver.ReserveDocumentLineages(ctx, urls)
	return reservation, err == nil
}
