package searchremote

import (
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
)

func TestPeerRowDateAcceptsYaCyShortDay(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	for _, day := range []struct{ raw, want string }{
		{raw: "20260702", want: "20260702"},
		{raw: " 20260711 ", want: "20260711"},
	} {
		row := yagomodel.URIMetadataRow{
			Properties: map[string]string{yagomodel.ColModDate: day.raw},
		}
		if got := peerRowDate(row, now); got != day.want {
			t.Errorf("peerRowDate(%q) = %q, want %q", day.raw, got, day.want)
		}
	}
}

func TestPeerRowDateIgnoresMalformedAndFutureDays(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	for _, raw := range []string{"", "2026-07-02", "20261340", "202607021200", "20260712"} {
		row := yagomodel.URIMetadataRow{Properties: map[string]string{yagomodel.ColModDate: raw}}
		if got := peerRowDate(row, now); got != "" {
			t.Errorf("peerRowDate(%q) = %q, want empty", raw, got)
		}
	}
	if got := peerRowDate(yagomodel.URIMetadataRow{}, now); got != "" {
		t.Errorf("peerRowDate(no properties) = %q, want empty", got)
	}
}

func TestSearchResultCarriesPeerModificationDay(t *testing.T) {
	row := metadataRow(t, hashFor("dated-row"), "https://example.org/dated", "Dated")
	row.Properties[yagomodel.ColModDate] = "20260702"
	result, err := searchResult(t.Context(), row)
	if err != nil || result.Date != "20260702" {
		t.Fatalf("result date = %q, err = %v", result.Date, err)
	}
}
