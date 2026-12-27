package hostrank

import (
	"encoding/json"
	"fmt"
	"testing"
)

func BenchmarkCitationScale(b *testing.B) {
	for _, size := range []int{100_000, 1_000_000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			citations := make([]Citation, size)
			for index := range citations {
				citations[index] = Citation{
					SourceURL:  fmt.Sprintf("https://source-%06d.example/page", index),
					TargetURL:  fmt.Sprintf("https://target-%06d.test/", index),
					Confidence: 1,
				}
			}
			b.ResetTimer()
			for range b.N {
				sample := NewCitationSample()
				for _, citation := range citations {
					sample.Add(citation)
				}
				retained := sample.Citations()
				table, err := ComputeDomainAuthority(b.Context(), retained, DomainOptions{})
				if err != nil {
					b.Fatal(err)
				}
				checkpoint, err := json.Marshal(struct {
					Citations []Citation
					Authority AuthorityTable
				}{retained, table})
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(len(retained)), "retained-votes")
				b.ReportMetric(float64(table.Len()), "domains")
				b.ReportMetric(float64(len(checkpoint)), "checkpoint-bytes")
			}
		})
	}
}
