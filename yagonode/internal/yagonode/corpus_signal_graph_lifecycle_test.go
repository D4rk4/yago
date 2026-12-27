package yagonode

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/corpussignals"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/hostrank"
	"github.com/D4rk4/yago/yagonode/internal/hosttrust"
)

func TestCorpusSignalGraphRebuildRepeatDeleteAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signals.db")
	storage, err := boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	repository, err := corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &countedCorpus{documents: []documentstore.Document{
		{NormalizedURL: "https://source.example/a", Outlinks: []string{"https://target.test/", "https://target.test/second"}},
		{NormalizedURL: "https://second.example/a", OutboundAnchorEvidenceKnown: true, OutboundAnchors: []documentstore.OutboundAnchor{{TargetURL: "https://target.test/"}, {TargetURL: "https://ignored.test/", NoFollow: true}}},
	}}
	holder := hostrank.NewHolder()
	refresh := &corpusSignalRefresh{documents: corpus, hostRank: holder, checkpoints: repository}
	refresh.scanAndPublish(t.Context())
	first := holder.Current()
	if len(first) != 3 || first.Confidence("target.test") <= 0 {
		t.Fatalf("initial authority = %#v", first)
	}
	refresh.scanAndPublish(t.Context())
	if !reflect.DeepEqual(first, holder.Current()) {
		t.Fatalf("repeat changed authority: %#v", holder.Current())
	}
	corpus.documents = corpus.documents[:1]
	corpus.documents[0].Outlinks = []string{"https://replacement.test/"}
	refresh.scanAndPublish(t.Context())
	updated := holder.Current()
	if len(updated) != 2 || updated.Confidence("replacement.test") <= 0 || updated.Confidence("target.test") != 0 {
		t.Fatalf("replacement authority = %#v", updated)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	refresh.scanAndPublish(canceled)
	if !reflect.DeepEqual(updated, holder.Current()) {
		t.Fatal("cancellation replaced authority")
	}
	if err := storage.Close(); err != nil {
		t.Fatal(err)
	}
	storage, err = boltvault.Open(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	repository, err = corpussignals.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	restarted := hostrank.NewHolder()
	trust := &mutableHostTrustPolicy{policy: hosttrust.Policy{Domains: []string{"source.example"}, Blend: 0.5}}
	restored := &corpusSignalRefresh{documents: corpus, hostRank: restarted, checkpoints: repository, trust: trust}
	restored.restoreCheckpoint(t.Context())
	if len(restarted.Current()) != 2 || restarted.Current().Confidence("replacement.test") <= 0 {
		t.Fatalf("restored authority = %#v", restarted.Current())
	}
	if corpus.scans.Load() != 3 {
		t.Fatalf("restart scanned documents: %d", corpus.scans.Load())
	}
}
