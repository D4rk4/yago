package yagonode

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchlocal"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type countedOriginReceiver struct {
	documentstore.DocumentLineageReceiver
	writes int
}

func (r *countedOriginReceiver) Receive(
	ctx context.Context,
	docs []documentstore.Document,
) (documentstore.Receipt, error) {
	r.writes++
	receipt, err := r.DocumentLineageReceiver.Receive(ctx, docs)
	if err != nil {
		return receipt, fmt.Errorf("receive counted documents: %w", err)
	}
	return receipt, nil
}

type countedOriginIndex struct {
	searchindex.SearchIndex
	writes int
}

func (i *countedOriginIndex) Index(ctx context.Context, doc documentstore.Document) error {
	i.writes++
	if err := i.SearchIndex.Index(ctx, doc); err != nil {
		return fmt.Errorf("index counted document: %w", err)
	}
	return nil
}

type originDiskNode struct {
	vault     *vault.Vault
	directory documentstore.DocumentDirectory
	receiver  *countedOriginReceiver
	index     *searchindex.BleveDiskIndex
	counted   *countedOriginIndex
	cache     remoteIndexCache
}

func openOriginDiskNode(t *testing.T, root string) *originDiskNode {
	t.Helper()
	storage, err := boltvault.Open(filepath.Join(root, "documents.db"), 0)
	if err != nil {
		t.Fatal(err)
	}
	directory, receiver, err := documentstore.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, err := searchindex.NewBleveDiskIndex(
		t.Context(),
		filepath.Join(root, "index"),
		directory,
		directory.(documentstore.StoredDocuments),
	)
	if err != nil {
		t.Fatal(err)
	}
	node := &originDiskNode{
		vault:     storage,
		directory: directory,
		receiver:  &countedOriginReceiver{DocumentLineageReceiver: receiver},
		index:     index,
	}
	node.counted = &countedOriginIndex{SearchIndex: index}
	node.cache = remoteIndexCache{
		directory: directory,
		receiver:  node.receiver,
		index:     node.counted,
		now:       func() time.Time { return time.Unix(1, 0) },
	}
	return node
}

func (n *originDiskNode) close(t *testing.T) {
	t.Helper()
	if err := n.index.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.vault.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteOriginSurvivesRestartAndRepeatedSearch(t *testing.T) {
	root := t.TempDir()
	node := openOriginDiskNode(t, root)
	const url = "https://example.test/amber"
	urlHash, err := yagomodel.HashURL(url)
	if err != nil {
		t.Fatal(err)
	}
	row := searchcore.Result{
		URL:            url,
		URLHash:        urlHash.String(),
		Title:          "live title",
		Snippet:        "amber live words",
		Source:         searchcore.SourceRemote,
		PeerIdentities: []string{"hash:AAAAAAAAAAAA"},
	}
	node.cache.store(t.Context(), []searchcore.Result{row})
	if node.receiver.writes != 1 || node.counted.writes != 1 {
		t.Fatalf("first document/index writes = %d/%d", node.receiver.writes, node.counted.writes)
	}
	node.cache.store(t.Context(), []searchcore.Result{row})
	if node.receiver.writes != 1 || node.counted.writes != 1 {
		t.Fatalf("repeat document/index writes = %d/%d", node.receiver.writes, node.counted.writes)
	}
	node.close(t)

	node = openOriginDiskNode(t, root)
	defer node.close(t)
	document, found, err := node.directory.Document(t.Context(), url)
	if err != nil || !found || document.Origin != documentstore.ContentOriginPeer ||
		!reflect.DeepEqual(document.PeerIdentities, row.PeerIdentities) {
		t.Fatalf("reopened document = %#v, found = %t, error = %v", document, found, err)
	}
	local := searchlocal.NewSearcher(node.index)
	for _, tc := range []struct {
		name        string
		identities  []string
		wantSources float64
	}{
		{"same supplier", []string{"hash:AAAAAAAAAAAA"}, 1},
		{"new supplier", []string{"hash:BBBBBBBBBBBB"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := row
			live.Title = "current live title"
			live.PeerIdentities = tc.identities
			remote := &fakeSearcher{resp: searchcore.Response{Results: []searchcore.Result{live}}}
			response, err := searchcore.NewFederatedSearcher(local, remote).
				Search(t.Context(), searchcore.Request{Query: "amber", Source: searchcore.SourceGlobal, Limit: 10})
			if err != nil || len(response.Results) != 1 {
				t.Fatalf("response = %#v, error = %v", response, err)
			}
			result := response.Results[0]
			sources, known := result.Evidence.Value(searchcore.SignalSourceCount)
			wantScore := tc.wantSources * searchcore.ReciprocalRankContribution(1)
			if !known || sources != tc.wantSources || result.Score != wantScore ||
				result.Title != live.Title {
				t.Fatalf(
					"result = %#v, sources = %v/%t, want score %v",
					result,
					sources,
					known,
					wantScore,
				)
			}
			node.cache.store(t.Context(), []searchcore.Result{live})
		})
	}
	if node.receiver.writes != 0 || node.counted.writes != 0 {
		t.Fatalf(
			"reopened repeat document/index writes = %d/%d",
			node.receiver.writes,
			node.counted.writes,
		)
	}
	assertOriginOldCopyUnchanged(t, node)
	assertOriginCrawlSeedAdmission(t, node, url, document)
}

func assertOriginOldCopyUnchanged(t *testing.T, node *originDiskNode) {
	t.Helper()
	oldCopy := documentstore.Document{
		NormalizedURL: "https://example.test/old-copy",
		Title:         "Old copy",
		ExtractedText: "old peer text",
	}
	if _, err := node.receiver.DocumentLineageReceiver.Receive(
		t.Context(),
		[]documentstore.Document{oldCopy},
	); err != nil {
		t.Fatal(err)
	}
	if err := node.index.Index(t.Context(), oldCopy); err != nil {
		t.Fatal(err)
	}
	node.cache.store(
		t.Context(),
		[]searchcore.Result{
			{
				URL:     oldCopy.NormalizedURL,
				Title:   "New live title",
				Snippet: "new peer text",
				Source:  searchcore.SourceRemote,
			},
		},
	)
	oldStored, oldFound, err := node.directory.Document(t.Context(), oldCopy.NormalizedURL)
	if err != nil || !oldFound || oldStored.Title != oldCopy.Title || node.receiver.writes != 0 ||
		node.counted.writes != 0 {
		t.Fatalf(
			"old copy = %#v, found = %t, writes = %d/%d, error = %v",
			oldStored,
			oldFound,
			node.receiver.writes,
			node.counted.writes,
			err,
		)
	}
}

func assertOriginCrawlSeedAdmission(
	t *testing.T,
	node *originDiskNode,
	url string,
	document documentstore.Document,
) {
	t.Helper()
	queue := &fakeCrawlQueue{}
	seeder := newWebCrawlSeeder(queue, node.directory, yagomodel.Hash("node"), webCrawlSeedProfile{
		fallback: webFallbackConfig{SeedMaxPages: 1},
	})
	seeder.Seed(t.Context(), []string{url})
	keys, _ := queue.snapshot()
	if len(keys) != 1 || keys[0] != url {
		t.Fatalf("peer copy seed keys = %v", keys)
	}
	document.Origin = documentstore.ContentOriginPage
	document.PeerIdentities = nil
	document.FetchedAt = time.Unix(2, 0)
	if _, err := node.receiver.Receive(
		t.Context(),
		[]documentstore.Document{document},
	); err != nil {
		t.Fatal(err)
	}
	seeder.Seed(t.Context(), []string{url})
	keys, _ = queue.snapshot()
	if len(keys) != 1 {
		t.Fatalf("downloaded page seed keys = %v", keys)
	}
}
