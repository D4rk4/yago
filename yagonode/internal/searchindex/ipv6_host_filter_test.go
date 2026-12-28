package searchindex

import (
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestHostFiltersAcceptEachSpellingOfAnIPv6Address(t *testing.T) {
	const (
		longPage  = "https://[2001:0db8:0:0:0:0:0:1]/first"
		shortPage = "https://[2001:db8::1]/second"
		otherPage = "https://[2001:db8::2]/third"
	)
	documents := make([]documentstore.Document, 0, 3)
	for _, address := range []string{longPage, shortPage, otherPage} {
		documents = append(documents, documentstore.Document{
			NormalizedURL: address, Title: "amber lantern", ExtractedText: "amber lantern",
		})
	}
	samePages := []string{longPage, shortPage}
	for backend, index := range memoryAndDiskIndexes(t, documents) {
		for _, spelling := range []string{"2001:db8::1", "2001:0db8:0:0:0:0:0:1"} {
			for name, check := range map[string]struct {
				request SearchRequest
				want    []string
			}{
				"site":            {SearchRequest{SiteHost: spelling}, samePages},
				"included domain": {SearchRequest{IncludeDomain: []string{spelling}}, samePages},
				"included domains": {
					SearchRequest{IncludeDomain: []string{"example.org", spelling}}, samePages,
				},
				"excluded domain": {
					SearchRequest{ExcludeDomain: []string{spelling}}, []string{otherPage},
				},
			} {
				t.Run(backend+"/"+name+"/"+spelling, func(t *testing.T) {
					requireInternationalHostPages(t, index, check.request, check.want)
				})
			}
		}
	}
}
