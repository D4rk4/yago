package rwi

import (
	"maps"
	"testing"

	"github.com/D4rk4/yago/yagomodel"
)

func everyColumnStoredPosting(tb testing.TB) (yagomodel.RWIPosting, []byte) {
	tb.Helper()
	properties := make(map[string]string, len(storedPostingColumns))
	for position, column := range storedPostingColumns {
		properties[column] = yagomodel.FormatRWICardinal(uint64(1000 + position))
	}
	properties[yagomodel.ColURLHash] = "MNOPQRSTUVWX"
	properties[yagomodel.ColLanguage] = "en"
	properties[yagomodel.ColFlags] = "AAAAAA"
	entry := yagomodel.RWIPosting{WordHash: "ABCDEFGHIJKL", Properties: properties}

	return entry, encodeStoredPosting(entry)
}

func TestDecodeStoredPostingKeepsItsAllocationBudget(t *testing.T) {
	entry, encoded := everyColumnStoredPosting(t)
	allocations := testing.AllocsPerRun(50, func() {
		decoded, err := decodeStoredPosting(entry.WordHash, encoded)
		if err != nil || !maps.Equal(decoded.Properties, entry.Properties) {
			t.Fatalf("decoded = %v, %v; want %v", decoded.Properties, err, entry.Properties)
		}
	})
	if allocations > 28 {
		t.Fatalf("decoding every column allocated %.0f times, want at most 28", allocations)
	}
}

func BenchmarkDecodeStoredPosting(b *testing.B) {
	entry, encoded := everyColumnStoredPosting(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := decodeStoredPosting(entry.WordHash, encoded); err != nil {
			b.Fatal(err)
		}
	}
}
