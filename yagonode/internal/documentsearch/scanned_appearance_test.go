package documentsearch

import (
	"errors"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
)

func TestScanTermReportsAFailedPlainScan(t *testing.T) {
	failure := errors.New("scan failed")
	s := searcher{index: fakeScanner{err: failure}}
	if _, _, err := s.scanTerm(
		t.Context(), hashFor("w1"), termAppearanceCriteria{}, false,
	); !errors.Is(err, failure) {
		t.Fatalf("scan error = %v", err)
	}
	if _, err := s.excludedDocuments(
		t.Context(), []yagomodel.Hash{hashFor("w1")},
	); !errors.Is(err, failure) {
		t.Fatalf("excluded scan error = %v", err)
	}
}
