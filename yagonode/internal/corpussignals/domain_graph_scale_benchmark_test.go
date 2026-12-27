package corpussignals

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
)

func BenchmarkDomainGraphScale(b *testing.B) {
	for _, size := range []int{100_000, 1_000_000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			sources := make([]string, size)
			targets := make([]string, size)
			for index := range sources {
				sources[index] = fmt.Sprintf("https://source-%06d.example/page", index)
				targets[index] = fmt.Sprintf("https://target-%06d.test/", index)
			}
			b.ResetTimer()
			for range b.N {
				benchmarkDomainGraphBuild(b, sources, targets)
			}
		})
	}
}

func benchmarkDomainGraphBuild(b *testing.B, sources, targets []string) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "graph.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		b.Fatal(err)
	}
	repository, err := Open(storage)
	if err != nil {
		b.Fatal(err)
	}
	builder, err := repository.BeginDomainGraph(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	for index, source := range sources {
		if err := builder.AddPage(
			b.Context(),
			source,
			[]hostrank.Citation{{TargetURL: targets[index], Confidence: 1}},
		); err != nil {
			b.Fatal(err)
		}
	}
	graph, err := builder.Finish(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	authority, err := hostrank.ComputeGraphAuthority(
		b.Context(),
		graph,
		hostrank.DomainOptions{},
	)
	if err != nil {
		b.Fatal(err)
	}
	checkpoint := validCheckpoint()
	checkpoint.Graph = graph
	checkpoint.Authority = authority
	if err := repository.Replace(b.Context(), checkpoint); err != nil {
		b.Fatal(err)
	}
	used, err := storage.UsedBytes(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	if err := storage.Close(); err != nil {
		b.Fatal(err)
	}
	file, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(graph.Edges)), "retained-edges")
	b.ReportMetric(float64(authority.Len()), "domains")
	b.ReportMetric(float64(used), "vault-live-bytes")
	b.ReportMetric(float64(file.Size()), "vault-file-bytes")
}
