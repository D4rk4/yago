package searchindex

import (
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestHostFiltersAcceptBothSpellingsOfAnInternationalName(t *testing.T) {
	const (
		unicodePage = "https://bücher.example/first"
		asciiPage   = "https://docs.xn--bcher-kva.example/second"
		otherPage   = "https://evilbücher.example/third"
	)
	documents := make([]documentstore.Document, 0, 3)
	for _, address := range []string{unicodePage, asciiPage, otherPage} {
		documents = append(documents, documentstore.Document{
			NormalizedURL: address, Title: "amber lantern", ExtractedText: "amber lantern",
		})
	}
	memory, err := NewBleveMemoryIndex(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memory.Close() })
	disk, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(documents...),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	for backend, index := range map[string]SearchIndex{"memory": memory, "disk": disk} {
		for _, document := range documents {
			if err := index.Index(t.Context(), document); err != nil {
				t.Fatal(err)
			}
		}
		for _, spelling := range []string{"bücher.example", "xn--bcher-kva.example"} {
			for name, check := range map[string]struct {
				request SearchRequest
				want    []string
			}{
				"site":     {SearchRequest{SiteHost: spelling}, []string{unicodePage}},
				"www site": {SearchRequest{SiteHost: "www." + spelling}, []string{unicodePage}},
				"included domain": {
					SearchRequest{IncludeDomain: []string{spelling}},
					[]string{unicodePage, asciiPage},
				},
				"excluded domain": {
					SearchRequest{ExcludeDomain: []string{spelling}},
					[]string{otherPage},
				},
				"suffix": {SearchRequest{TLD: spelling}, []string{unicodePage, asciiPage}},
			} {
				t.Run(backend+"/"+name+"/"+spelling, func(t *testing.T) {
					requireInternationalHostPages(t, index, check.request, check.want)
				})
			}
		}
	}
}

func requireInternationalHostPages(
	t *testing.T,
	index SearchIndex,
	request SearchRequest,
	want []string,
) {
	t.Helper()
	request.Query = "amber lantern"
	request.MaxResults = 10
	answer, err := index.Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(answer.Results))
	for _, result := range answer.Results {
		got = append(got, result.URL)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || answer.Total != len(want) {
		t.Fatalf("pages = %v, total %d, want %v", got, answer.Total, want)
	}
}
