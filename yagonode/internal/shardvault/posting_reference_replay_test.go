package shardvault

import (
	"context"
	"errors"
	"fmt"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/urlreferences"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type replayURLDirectory struct{}

func (replayURLDirectory) RowsByHash(
	context.Context,
	[]yagomodel.Hash,
) ([]yagomodel.URIMetadataRow, error) {
	return nil, nil
}

func (replayURLDirectory) MissingURLs(context.Context, []yagomodel.Hash) ([]yagomodel.Hash, error) {
	return nil, nil
}

func (replayURLDirectory) Count(context.Context) (int, error) { return 0, nil }

func TestIdenticalPostingRetryRepairsShardReferences(t *testing.T) {
	storage, shards := openCollectionLengthTestVault(t)
	references, err := urlreferences.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, intake, _, err := rwi.Open(storage, replayURLDirectory{}, rwi.Config{}, references)
	if err != nil {
		t.Fatal(err)
	}
	word := yagomodel.WordHash("replay-word")
	var url yagomodel.Hash
	var referenceShard int
	for candidate := range 4096 {
		url = yagomodel.WordHash(fmt.Sprintf("replay-url-%d", candidate))
		postingKey := append(append(vault.Key{}, []byte(word)...), []byte(url)...)
		wordKey := append(append(vault.Key{}, []byte(url)...), []byte(word)...)
		postingShard := shards.route(rwi.PostingsBucket, postingKey)
		referenceShard = shards.route("urlreferences_words", wordKey)
		markerShard := shards.route("rwi_refs", vault.Key(url))
		if postingShard != referenceShard && postingShard != markerShard &&
			referenceShard == markerShard {
			break
		}
		if candidate == 4095 {
			t.Fatal("could not find separate posting and reference shards")
		}
	}
	entry := yagomodel.RWIPosting{WordHash: word, Properties: map[string]string{
		yagomodel.ColURLHash:        url.String(),
		yagomodel.ColLocalLinkCount: "1",
		yagomodel.ColHitCount:       "1",
	}}
	failure := errors.New("reference shard commit refused")
	savedCommit := commitTx
	t.Cleanup(func() { commitTx = savedCommit })
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == shards.shards[referenceShard] {
			return failure
		}
		return savedCommit(tx)
	}
	if _, err := intake.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{entry},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("partial receive = %v, want %v", err, failure)
	}
	commitTx = savedCommit
	assertPostingState(t, index, word, url)
	assertReferenceState(t, shards, references, [2]yagomodel.Hash{word, url}, false)
	for range 2 {
		receipt, err := intake.Receive(t.Context(), []yagomodel.RWIPosting{entry})
		if err != nil || receipt.Busy {
			t.Fatalf("retry = %+v, %v", receipt, err)
		}
		assertPostingState(t, index, word, url)
		assertReferenceState(t, shards, references, [2]yagomodel.Hash{word, url}, true)
	}
}

func TestIdenticalPostingRetryRepairsWordReferenceWhenMarkerExists(t *testing.T) {
	storage, shards := openCollectionLengthTestVault(t)
	references, err := urlreferences.Open(storage)
	if err != nil {
		t.Fatal(err)
	}
	index, intake, _, err := rwi.Open(storage, replayURLDirectory{}, rwi.Config{}, references)
	if err != nil {
		t.Fatal(err)
	}
	word := yagomodel.WordHash("split-replay-word")
	url, referenceShard := splitReplayReferenceShard(t, shards, word)
	entry := yagomodel.RWIPosting{WordHash: word, Properties: map[string]string{
		yagomodel.ColURLHash:        url.String(),
		yagomodel.ColLocalLinkCount: "1",
		yagomodel.ColHitCount:       "1",
	}}
	restoreCommit, failure := refuseReplayReferenceCommit(t, shards, referenceShard)
	if _, err := intake.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{entry},
	); !errors.Is(
		err,
		failure,
	) {
		t.Fatalf("partial receive = %v, want %v", err, failure)
	}
	restoreCommit()
	assertPostingState(t, index, word, url)
	if count, err := references.ReferencedURLCount(t.Context()); err != nil || count != 1 {
		t.Fatalf("partial marker count = %d, %v, want 1", count, err)
	}
	assertReferenceRecord(t, shards, "rwi_refs", vault.Key(url), true)
	assertReplayWords(t, storage, references, [2]yagomodel.Hash{word, url}, false)
	for range 2 {
		receipt, err := intake.Receive(t.Context(), []yagomodel.RWIPosting{entry})
		if err != nil || receipt.Busy {
			t.Fatalf("retry = %+v, %v", receipt, err)
		}
		assertPostingState(t, index, word, url)
		assertReferenceState(t, shards, references, [2]yagomodel.Hash{word, url}, true)
		assertReplayWords(t, storage, references, [2]yagomodel.Hash{word, url}, true)
	}
}

func splitReplayReferenceShard(
	t *testing.T,
	shards *engine,
	word yagomodel.Hash,
) (yagomodel.Hash, int) {
	t.Helper()
	for candidate := range 4096 {
		url := yagomodel.WordHash(fmt.Sprintf("split-replay-url-%d", candidate))
		postingKey := append(append(vault.Key{}, []byte(word)...), []byte(url)...)
		wordKey := append(append(vault.Key{}, []byte(url)...), []byte(word)...)
		postingShard := shards.route(rwi.PostingsBucket, postingKey)
		referenceShard := shards.route("urlreferences_words", wordKey)
		markerShard := shards.route("rwi_refs", vault.Key(url))
		if postingShard != referenceShard && postingShard != markerShard &&
			referenceShard != markerShard {
			return url, referenceShard
		}
	}
	t.Fatal("could not find three distinct posting and reference shards")

	return "", 0
}

func refuseReplayReferenceCommit(t *testing.T, shards *engine, shard int) (func(), error) {
	t.Helper()
	failure := errors.New("reference shard commit refused")
	savedCommit := commitTx
	restore := func() { commitTx = savedCommit }
	t.Cleanup(restore)
	commitTx = func(tx *bolt.Tx) error {
		if tx.DB() == shards.shards[shard] {
			return failure
		}
		return savedCommit(tx)
	}

	return restore, failure
}

func assertReplayWords(
	t *testing.T,
	storage *vault.Vault,
	references urlreferences.ReferenceProjection,
	identity [2]yagomodel.Hash,
	present bool,
) {
	t.Helper()
	err := storage.View(t.Context(), func(tx *vault.Txn) error {
		words, err := references.WordsReferencing(tx, identity[1])
		if err != nil {
			return fmt.Errorf("read word references: %w", err)
		}
		if len(words) != boolCount(present) || (present && words[0] != identity[0]) {
			return fmt.Errorf("word references = %v, want present %t", words, present)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertPostingState(t *testing.T, index rwi.PostingIndex, word, url yagomodel.Hash) {
	t.Helper()
	if count, err := index.RWICount(t.Context()); err != nil || count != 1 {
		t.Fatalf("posting count = %d, %v, want 1", count, err)
	}
	if count, err := index.RWIURLCount(t.Context(), word); err != nil || count != 1 {
		t.Fatalf("word posting count = %d, %v, want 1", count, err)
	}
	var postings int
	if err := index.ScanWord(t.Context(), word, func(posting yagomodel.RWIPosting) (bool, error) {
		postings++
		if posting.WordHash != word || posting.Properties[yagomodel.ColURLHash] != url.String() {
			return false, fmt.Errorf("unexpected posting %v", posting)
		}
		return true, nil
	}); err != nil || postings != 1 {
		t.Fatalf("stored postings = %d, %v", postings, err)
	}
}

func assertReferenceState(
	t *testing.T,
	shards *engine,
	references urlreferences.ReferenceProjection,
	identity [2]yagomodel.Hash,
	present bool,
) {
	t.Helper()
	count, err := references.ReferencedURLCount(t.Context())
	if err != nil || count != boolCount(present) {
		t.Fatalf("reference marker count = %d, %v", count, err)
	}
	assertReferenceLengthChanges(t, shards, present)
	assertReferenceRecords(t, shards, identity[0], identity[1], present)
}

func assertReferenceLengthChanges(t *testing.T, shards *engine, present bool) {
	t.Helper()
	if err := shards.View(t.Context(), func(tx vault.EngineTxn) error {
		partitioned := tx.(*shardTxn)
		for _, bucket := range []vault.Name{"urlreferences_words", "rwi_refs"} {
			additions, removals, err := partitioned.CollectionLengthChanges(bucket)
			if err != nil {
				return fmt.Errorf("read %s length changes: %w", bucket, err)
			}
			if additions != boolCount(present) || removals != 0 {
				return fmt.Errorf("%s additions = %d, removals = %d", bucket, additions, removals)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertReferenceRecords(t *testing.T, shards *engine, word, url yagomodel.Hash, present bool) {
	t.Helper()
	wordKey := append(append(vault.Key{}, []byte(url)...), []byte(word)...)
	assertReferenceRecord(t, shards, "urlreferences_words", wordKey, present)
	assertReferenceRecord(t, shards, "rwi_refs", vault.Key(url), present)
}

func assertReferenceRecord(
	t *testing.T,
	shards *engine,
	name vault.Name,
	key vault.Key,
	present bool,
) {
	t.Helper()
	shard := shards.shards[shards.route(name, key)]
	if err := shard.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(name))
		if bucket == nil {
			return fmt.Errorf("missing bucket %s", name)
		}
		if found := bucket.Get(key) != nil; found != present {
			return fmt.Errorf("reference %s present = %t, want %t", name, found, present)
		}
		var records int
		cursor := bucket.Cursor()
		for current, _ := cursor.First(); current != nil; current, _ = cursor.Next() {
			records++
		}
		if records != boolCount(present) {
			return fmt.Errorf(
				"reference %s records = %d, want %d",
				name,
				records,
				boolCount(present),
			)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func boolCount(value bool) int {
	if value {
		return 1
	}
	return 0
}
