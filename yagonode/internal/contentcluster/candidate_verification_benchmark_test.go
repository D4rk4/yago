package contentcluster

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func BenchmarkCandidateVerification(b *testing.B) {
	b.Run("legacy", benchmarkCandidateVerification)
}

func benchmarkCandidateVerification(b *testing.B) {
	ctx := context.Background()
	index, prepared, urls, recordBytes := benchmarkCandidateCorpus(b)
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		if err := index.vault.View(ctx, func(tx *vault.Txn) error {
			_, found, err := index.bestCandidate(tx, ctx, prepared, urls, false)
			if err == nil && !found {
				return fmt.Errorf("matching candidate was not found")
			}
			return err
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(recordBytes)/float64(len(urls)), "record-B/candidate")
	b.ReportMetric(float64(recordBytes*2), "fingerprint-read-B/op")
}

func benchmarkCandidateCorpus(b *testing.B) (*Index, preparedEvidence, []string, int) {
	b.Helper()
	storage, err := memvault.Open(0)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = storage.Close() })
	index, err := Open(storage, DefaultLimits())
	if err != nil {
		b.Fatal(err)
	}
	random := &syntheticSequence{state: 42}
	base := make([]uint64, 900)
	for position := range base {
		base[position] = random.nextValue()
	}
	slices.Sort(base)
	prepared := preparedEvidence{
		URL: "https://query.example/page", ContentHash: "query",
		Fingerprint: 0x123456789abcdef0, Shingles: base,
	}
	urls := make([]string, 128)
	var recordBytes int
	err = storage.Update(context.Background(), func(tx *vault.Txn) error {
		for position := range urls {
			record := benchmarkCandidateRecord(position, prepared, random)
			urls[position] = record.URL
			raw, err := json.Marshal(record)
			if err != nil {
				return fmt.Errorf("encode legacy benchmark fingerprint: %w", err)
			}
			if err := index.fingerprints.entries.Put(tx, vault.Key(record.URL), raw); err != nil {
				return fmt.Errorf("store legacy benchmark fingerprint: %w", err)
			}
			raw, _, err = index.fingerprints.entries.Get(tx, vault.Key(record.URL))
			if err != nil {
				return fmt.Errorf("read benchmark fingerprint: %w", err)
			}
			recordBytes += len(raw)
			if err := index.clusters.Put(tx, vault.Key(record.ClusterID), clusterRecord{
				ID: record.ClusterID, Members: []string{record.URL},
			}); err != nil {
				return fmt.Errorf("store benchmark cluster: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}

	return index, prepared, urls, recordBytes
}

func benchmarkCandidateRecord(
	position int,
	prepared preparedEvidence,
	random *syntheticSequence,
) fingerprintRecord {
	shared := 0
	switch {
	case position < 16:
		shared = 850
	case position < 48:
		shared = 700
	}
	shingles := make([]uint64, 900)
	copy(shingles, prepared.Shingles[:shared])
	for offset := shared; offset < len(shingles); offset++ {
		shingles[offset] = random.nextValue()
	}
	slices.Sort(shingles)

	return fingerprintRecord{
		URL:         fmt.Sprintf("https://candidate-%03d.example/page", position),
		ContentHash: fmt.Sprintf("hash-%03d", position),
		Fingerprint: prepared.Fingerprint ^ (random.nextValue() & 0x00ffffffffffffff),
		Shingles:    shingles, ClusterID: fmt.Sprintf("cluster-%03d", position),
		Quality: float64(position) / 128,
	}
}
