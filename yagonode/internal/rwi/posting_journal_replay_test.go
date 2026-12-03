package rwi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const replayReferencesBucket vault.Name = "replay_test_references"

type replayPresenceCodec struct{}

func (replayPresenceCodec) Encode(struct{}) ([]byte, error) { return []byte{1}, nil }
func (replayPresenceCodec) Decode([]byte) (struct{}, error) { return struct{}{}, nil }

type replayReferences struct {
	words *vault.Collection[struct{}]
}

func (r replayReferences) PostingStored(tx *vault.Txn, word, owner yagomodel.Hash) error {
	if err := r.words.Put(tx, postingKey(owner, word), struct{}{}); err != nil {
		return fmt.Errorf("store reference: %w", err)
	}
	return nil
}

func (r replayReferences) PostingPurged(tx *vault.Txn, word, owner yagomodel.Hash) error {
	if _, err := r.words.Delete(tx, postingKey(owner, word)); err != nil {
		return fmt.Errorf("delete reference: %w", err)
	}
	return nil
}

func (r replayReferences) StaleWords(
	ctx context.Context,
	tx *vault.Txn,
	owner yagomodel.Hash,
	live map[yagomodel.Hash]struct{},
	limit int,
) ([]yagomodel.Hash, error) {
	var words []yagomodel.Hash
	err := r.words.Scan(tx, vault.Key(owner), func(key vault.Key, _ struct{}) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, fmt.Errorf("scan references: %w", err)
		}
		word := yagomodel.Hash(string(key[yagomodel.HashLength:]))
		if _, found := live[word]; !found {
			words = append(words, word)
		}
		return len(words) < limit, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan references: %w", err)
	}
	return words, nil
}

func newReplayTest(
	t *testing.T,
	limits postingJournalLimits,
) (*postingJournalReplay, *journalTestEngine) {
	t.Helper()
	journal, engine := newJournalTest(t, limits)
	return replayForJournalTest(t, journal), engine
}

func replayForJournalTest(t *testing.T, journal *PostingJournal) *postingJournalReplay {
	t.Helper()
	postings, err := registerPostings(journal.vault)
	if err != nil {
		t.Fatal(err)
	}
	outbound, err := registerOutboundSelectedPostings(journal.vault)
	if err != nil {
		t.Fatal(err)
	}
	words, err := vault.Register(journal.vault, replayReferencesBucket, replayPresenceCodec{})
	if err != nil {
		t.Fatal(err)
	}
	references := replayReferences{words: words}
	return &postingJournalReplay{
		journal: journal,
		directory: postingDirectory{
			vault: journal.vault, postings: postings, outboundSelected: outbound,
			observers: postingObservers{references},
		},
		stale: references,
	}
}

func replayStepTest(t *testing.T, replay *postingJournalReplay, owner yagomodel.Hash, want bool) {
	t.Helper()
	progressed, err := replay.step(context.Background(), owner)
	if err != nil || progressed != want {
		t.Fatalf("replay step = %t, %v; want %t, nil", progressed, err, want)
	}
}

func replayStoreTest(t *testing.T, replay *postingJournalReplay, entries ...yagomodel.RWIPosting) {
	t.Helper()
	err := replay.journal.vault.Update(context.Background(), func(tx *vault.Txn) error {
		for _, entry := range entries {
			owner, err := entry.URLHash()
			if err != nil {
				return fmt.Errorf("posting owner: %w", err)
			}
			if err := replay.directory.postings.Put(
				tx,
				postingKey(entry.WordHash, owner.Hash()),
				entry,
			); err != nil {
				return fmt.Errorf("store posting: %w", err)
			}
			if err := replay.directory.observers.stored(
				tx,
				entry.WordHash,
				owner.Hash(),
			); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func replayHasPostingTest(
	t *testing.T,
	replay *postingJournalReplay,
	word, owner yagomodel.Hash,
) bool {
	t.Helper()
	var found bool
	err := replay.journal.vault.View(context.Background(), func(tx *vault.Txn) error {
		_, present, err := replay.directory.postings.Get(tx, postingKey(word, owner))
		found = present
		if err != nil {
			return fmt.Errorf("read posting: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestPostingJournalReplayPreservesStaleIntentAndProgress(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	owner := yagomodel.Hash("AAAAAAAAAAAA")
	other := yagomodel.Hash("CCCCCCCCCCCC")
	live := yagomodel.Hash("BBBBBBBBBBBB")
	stale := yagomodel.Hash("DDDDDDDDDDDD")
	revision := journalRevision(1, owner, 1, "a")
	replayStoreTest(
		t,
		replay,
		postingWithHashes(live, owner),
		postingWithHashes(stale, owner),
		postingWithHashes(stale, other),
	)
	appendJournalTest(t, replay.journal, revision, true)
	before, err := replay.journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	replayStepTest(t, replay, owner, true)
	entry := journalRecordTest(t, replay.journal, owner).Revisions[0]
	if entry.Phase != postingJournalStalePrepared ||
		!slices.Equal(entry.Stale, []yagomodel.Hash{stale}) {
		t.Fatalf("prepared intent = %+v", entry)
	}
	if !replayHasPostingTest(t, replay, stale, owner) {
		t.Fatal("stale posting was deleted before intent was persisted")
	}
	replayStepTest(t, replay, owner, true)
	entry = journalRecordTest(t, replay.journal, owner).Revisions[0]
	if entry.Phase != postingJournalPending || len(entry.Stale) != 0 {
		t.Fatalf("after stale application = %+v", entry)
	}
	if replayHasPostingTest(t, replay, stale, owner) ||
		!replayHasPostingTest(t, replay, live, owner) ||
		!replayHasPostingTest(t, replay, stale, other) {
		t.Fatal("stale deletion changed the wrong postings")
	}
	for range 3 {
		replayStepTest(t, replay, owner, true)
	}
	replayStepTest(t, replay, owner, false)
	entry = journalRecordTest(t, replay.journal, owner).Revisions[0]
	if entry.Phase != postingJournalCompleted || entry.Offset != 1 {
		t.Fatalf("completed entry = %+v", entry)
	}
	after, err := replay.journal.Status()
	if err != nil || after != before {
		t.Fatalf("progress changed charge = %+v, %v; want %+v", after, err, before)
	}
}

func TestPostingJournalReplayPreparationFailurePreservesPostings(t *testing.T) {
	cases := []struct {
		name   string
		inject func(*journalTestEngine)
		phase  postingJournalPhase
	}{
		{"stale query", func(engine *journalTestEngine) {
			engine.scanErrors[replayReferencesBucket] = errJournalInjected
		}, postingJournalPending},
		{"intent write", func(engine *journalTestEngine) {
			engine.putErrors[postingJournalBucket] = errJournalInjected
		}, postingJournalPending},
		{"intent commit", func(engine *journalTestEngine) {
			engine.after = errJournalInjected
		}, postingJournalStalePrepared},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			assertReplayPreparationFailure(t, test.inject, test.phase)
		})
	}
}

func assertReplayPreparationFailure(
	t *testing.T,
	inject func(*journalTestEngine),
	phase postingJournalPhase,
) {
	t.Helper()
	replay, engine := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	stale := yagomodel.Hash("DDDDDDDDDDDD")
	replayStoreTest(t, replay, postingWithHashes(stale, revision.Identity.Owner))
	appendJournalTest(t, replay.journal, revision, true)
	before, err := replay.journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	inject(engine)
	progressed, err := replay.step(context.Background(), revision.Identity.Owner)
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, errJournalInjected) {
		t.Fatalf("preparation failure = %t, %v", progressed, err)
	}
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Phase != phase || !replayHasPostingTest(t, replay, stale, revision.Identity.Owner) {
		t.Fatalf("preparation failure changed intent or postings = %+v", entry)
	}
	if phase == postingJournalStalePrepared && !slices.Equal(entry.Stale, []yagomodel.Hash{stale}) {
		t.Fatalf("committed intent = %v", entry.Stale)
	}
	after, err := replay.journal.Status()
	if !errors.Is(err, ErrPostingJournalFault) || after != before {
		t.Fatalf("preparation fault changed charge = %+v, %v; want %+v", after, err, before)
	}
}

func TestPostingJournalReplayEmptyRevisionDoesNotSweep(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	owner := yagomodel.Hash("AAAAAAAAAAAA")
	word := yagomodel.Hash("DDDDDDDDDDDD")
	replayStoreTest(t, replay, postingWithHashes(word, owner))
	revision := journalRevision(1, owner, 1, "a")
	revision.Postings = nil
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, owner, true)
	replayStepTest(t, replay, owner, false)
	entry := journalRecordTest(t, replay.journal, owner).Revisions[0]
	if entry.Phase != postingJournalCompleted || !replayHasPostingTest(t, replay, word, owner) {
		t.Fatalf("empty revision changed postings or progress: %+v", entry)
	}
}

func TestPostingJournalReplayRefusesCanceledStep(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	progressed, err := replay.step(ctx, revision.Identity.Owner)
	if progressed || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled step = %t, %v", progressed, err)
	}
	if _, err := replay.journal.Status(); err != nil {
		t.Fatalf("cancellation faulted journal: %v", err)
	}
	replayStepTest(t, replay, revision.Identity.Owner, true)
}

func TestPostingJournalReplayRefusesMalformedPhaseOrder(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, "AAAAAAAAAAAA", 2, "b")
	for _, phases := range [][2]postingJournalPhase{
		{postingJournalPending, postingJournalApplying},
		{postingJournalApplying, postingJournalCompleted},
		{postingJournalStalePrepared, postingJournalApplying},
	} {
		entries := []postingJournalEntry{
			{Revision: first, Phase: phases[0]},
			{Revision: second, Phase: phases[1]},
		}
		for index := range entries {
			if entries[index].Phase == postingJournalStalePrepared {
				entries[index].Stale = []yagomodel.Hash{"DDDDDDDDDDDD"}
			}
			if entries[index].Phase == postingJournalCompleted {
				entries[index].Offset = len(entries[index].Revision.Postings)
			}
		}
		if _, err := codec.Encode(
			postingJournalRecord{Revisions: entries},
		); !errors.Is(
			err,
			ErrPostingJournalMalformed,
		) {
			t.Fatalf("accepted phase order %v: %v", phases, err)
		}
	}
	valid := postingJournalRecord{Revisions: []postingJournalEntry{
		{Revision: first, Phase: postingJournalCompleted, Offset: 1},
		{Revision: second, Phase: postingJournalApplying},
	}}
	raw, err := codec.Encode(valid)
	if err != nil {
		t.Fatalf("refused completed prefix: %v", err)
	}
	if _, err := codec.Decode(raw); err != nil {
		t.Fatalf("refused valid encoded phase order: %v", err)
	}
	phase := 2 + len(
		first.Identity.Source,
	) + yagomodel.HashLength + 8 + 1 + 1 + len(
		first.Identity.ObservationID,
	) + len(
		first.Fingerprint,
	)
	raw[phase] = byte(postingJournalPending)
	raw[phase+1] = 0
	if _, err := codec.Decode(raw); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("decoded invalid phase order: %v", err)
	}
}

func replayWord(index int) yagomodel.Hash {
	return yagomodel.Hash(fmt.Sprintf("%012d", index))
}

func TestPostingJournalReplayCountChunksAndCompletedPrefix(t *testing.T) {
	replay, engine := newReplayTest(t, journalLimitsForTest())
	engine.replay = true
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	first.Postings = nil
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	second.Postings = nil
	for index := range 129 {
		second.Postings = append(
			second.Postings,
			postingWithHashes(replayWord(index), first.Identity.Owner),
		)
	}
	appendJournalTest(t, replay.journal, first, true)
	appendJournalTest(t, replay.journal, second, true)
	before, err := replay.journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	record := journalRecordTest(t, replay.journal, first.Identity.Owner)
	if record.Revisions[0].Phase != postingJournalCompleted || record.Revisions[1].Offset != 128 {
		t.Fatalf("first application chunk = %+v", record.Revisions)
	}
	if !replayHasPostingTest(t, replay, replayWord(127), first.Identity.Owner) ||
		replayHasPostingTest(t, replay, replayWord(128), first.Identity.Owner) {
		t.Fatal("first chunk did not stop at 128 postings")
	}
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	replayStepTest(t, replay, first.Identity.Owner, false)
	record = journalRecordTest(t, replay.journal, first.Identity.Owner)
	if record.Revisions[1].Phase != postingJournalCompleted || record.Revisions[1].Offset != 129 ||
		!replayHasPostingTest(t, replay, replayWord(128), first.Identity.Owner) {
		t.Fatalf("second application chunk = %+v", record.Revisions[1])
	}
	after, err := replay.journal.Status()
	if err != nil || after != before {
		t.Fatalf("replayed callback changed charge = %+v, %v; want %+v", after, err, before)
	}
}

func TestPostingJournalReplayByteChunkBoundary(t *testing.T) {
	limits := journalLimitsForTest()
	limits.recordBytes = 8 << 20
	limits.bytes = 16 << 20
	replay, _ := newReplayTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings[0].Properties["x"] = string(make([]byte, (4<<20)-46))
	revision.Postings = append(
		revision.Postings,
		postingWithHashes("CCCCCCCCCCCC", revision.Identity.Owner),
	)
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Offset != 1 ||
		!replayHasPostingTest(t, replay, revision.Postings[0].WordHash, revision.Identity.Owner) ||
		replayHasPostingTest(t, replay, revision.Postings[1].WordHash, revision.Identity.Owner) {
		t.Fatalf("byte-limited chunk offset = %d", entry.Offset)
	}
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replayStepTest(t, replay, revision.Identity.Owner, false)
}

func TestPostingJournalReplayStaleChunksDropWaitingRows(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	owner := yagomodel.Hash("AAAAAAAAAAAA")
	other := yagomodel.Hash("CCCCCCCCCCCC")
	for index := range 129 {
		replayStoreTest(t, replay, postingWithHashes(replayWord(index), owner))
	}
	revision := journalRevision(1, owner, 1, "a")
	revision.Postings[0].WordHash = replayWord(200)
	waiting := postingWithHashes(replayWord(0), owner)
	otherWaiting := postingWithHashes(replayWord(0), other)
	if err := replay.journal.vault.Update(context.Background(), func(tx *vault.Txn) error {
		if err := replay.directory.outboundSelected.Put(
			tx,
			postingKey(waiting.WordHash, owner),
			waiting,
		); err != nil {
			return fmt.Errorf("store waiting posting: %w", err)
		}
		if err := replay.directory.outboundSelected.Put(
			tx,
			postingKey(otherWaiting.WordHash, other),
			otherWaiting,
		); err != nil {
			return fmt.Errorf("store other waiting posting: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, owner, true)
	entry := journalRecordTest(t, replay.journal, owner).Revisions[0]
	if len(entry.Stale) != 128 || entry.Stale[0] != replayWord(0) ||
		entry.Stale[127] != replayWord(127) {
		t.Fatalf("first stale chunk = %v", entry.Stale)
	}
	replayStepTest(t, replay, owner, true)
	if err := replay.journal.vault.View(context.Background(), func(tx *vault.Txn) error {
		if replay.directory.outboundSelected.Contains(tx, postingKey(waiting.WordHash, owner)) ||
			!replay.directory.outboundSelected.Contains(
				tx,
				postingKey(otherWaiting.WordHash, other),
			) {
			return errors.New("waiting rows did not follow stale deletion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	replayStepTest(t, replay, owner, true)
	entry = journalRecordTest(t, replay.journal, owner).Revisions[0]
	if !slices.Equal(entry.Stale, []yagomodel.Hash{replayWord(128)}) {
		t.Fatalf("second stale chunk = %v", entry.Stale)
	}
	replayStepTest(t, replay, owner, true)
	for range 3 {
		replayStepTest(t, replay, owner, true)
	}
	replayStepTest(t, replay, owner, false)
}

type replayAfterUpdateEngine struct {
	*journalTestEngine
	afterUpdate func()
}

func (e *replayAfterUpdateEngine) Update(
	ctx context.Context,
	fn func(vault.EngineTxn) error,
) error {
	err := e.journalTestEngine.Update(ctx, fn)
	if err == nil && e.afterUpdate != nil {
		after := e.afterUpdate
		e.afterUpdate = nil
		after()
	}
	if err != nil {
		return fmt.Errorf("replay test update: %w", err)
	}
	return nil
}

type replayGatedObserver struct {
	PostingObserver
	entered chan struct{}
	release chan struct{}
	blocked atomic.Bool
}

func (o *replayGatedObserver) PostingStored(tx *vault.Txn, word, owner yagomodel.Hash) error {
	if o.blocked.CompareAndSwap(false, true) {
		close(o.entered)
		<-o.release
	}
	if err := o.PostingObserver.PostingStored(tx, word, owner); err != nil {
		return fmt.Errorf("store gated reference: %w", err)
	}
	return nil
}

type replayCancelQuery struct {
	cancel context.CancelFunc
}

func (q replayCancelQuery) StaleWords(
	context.Context,
	*vault.Txn,
	yagomodel.Hash,
	map[yagomodel.Hash]struct{},
	int,
) ([]yagomodel.Hash, error) {
	q.cancel()
	return nil, nil
}

type replayCancelObserver struct {
	PostingObserver
	cancel context.CancelFunc
}

func (o replayCancelObserver) PostingStored(tx *vault.Txn, word, owner yagomodel.Hash) error {
	if err := o.PostingObserver.PostingStored(tx, word, owner); err != nil {
		return fmt.Errorf("store reference before cancellation: %w", err)
	}
	o.cancel()
	return nil
}

func TestPostingJournalReplayPreservesAppendedTailOnProgressFailure(t *testing.T) {
	engine := &replayAfterUpdateEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(context.Background(), storage, journalLimitsForTest())
	if err != nil {
		t.Fatal(err)
	}
	replay := replayForJournalTest(t, journal)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	second.Postings[0].Properties["extra"] = "tail"
	appendJournalTest(t, journal, first, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	var appendErr error
	engine.afterUpdate = func() {
		var inserted bool
		inserted, appendErr = journal.Append(context.Background(), second)
		if appendErr == nil && !inserted {
			appendErr = errors.New("tail was not appended")
		}
		engine.putErrors[postingJournalBucket] = errJournalInjected
	}
	progressed, err := replay.step(context.Background(), first.Identity.Owner)
	if appendErr != nil {
		t.Fatal(appendErr)
	}
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, errJournalInjected) {
		t.Fatalf("progress failure = %t, %v", progressed, err)
	}
	record := journalRecordTest(t, journal, first.Identity.Owner)
	if len(record.Revisions) != 2 || record.Revisions[0].Phase != postingJournalApplying ||
		record.Revisions[0].Offset != 0 ||
		record.Revisions[1].Revision.Postings[0].Properties["extra"] != "tail" {
		t.Fatalf("progress failure lost intent or tail = %+v", record.Revisions)
	}
}

func TestPostingJournalReplayPreservesConcurrentTail(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	second.Postings[0].Properties["extra"] = "newer"
	appendJournalTest(t, replay.journal, first, true)
	replayStepTest(t, replay, first.Identity.Owner, true)
	gate := &replayGatedObserver{
		PostingObserver: replay.directory.observers[0],
		entered:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	replay.directory.observers[0] = gate
	applied := make(chan error, 1)
	go func() {
		progressed, err := replay.step(context.Background(), first.Identity.Owner)
		if err == nil && !progressed {
			err = errors.New("application did not progress")
		}
		applied <- err
	}()
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("posting application did not start")
	}
	locked := make(chan struct{})
	go func() {
		replay.journal.mu.Lock()
		close(locked)
		replay.journal.mu.Unlock()
	}()
	select {
	case <-locked:
	case <-time.After(5 * time.Second):
		close(gate.release)
		t.Fatal("posting application held journal lock")
	}
	appended := make(chan error, 1)
	go func() {
		inserted, err := replay.journal.Append(context.Background(), second)
		if err == nil && !inserted {
			err = errors.New("new revision was not appended")
		}
		appended <- err
	}()
	close(gate.release)
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
	if err := <-appended; err != nil {
		t.Fatal(err)
	}
	record := journalRecordTest(t, replay.journal, first.Identity.Owner)
	if len(record.Revisions) != 2 || record.Revisions[0].Offset != 1 ||
		record.Revisions[1].Revision.Postings[0].Properties["extra"] != "newer" {
		t.Fatalf("concurrent tail = %+v", record.Revisions)
	}
	for range 4 {
		replayStepTest(t, replay, first.Identity.Owner, true)
	}
	replayStepTest(t, replay, first.Identity.Owner, false)
}

func TestPostingJournalReplayCancellationDuringPreparationDoesNotFault(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	ctx, cancel := context.WithCancel(context.Background())
	original := replay.stale
	replay.stale = replayCancelQuery{cancel: cancel}
	progressed, err := replay.step(ctx, revision.Identity.Owner)
	if progressed || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation = %t, %v", progressed, err)
	}
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Phase != postingJournalPending {
		t.Fatalf("cancellation changed pending intent = %+v", entry)
	}
	if _, err := replay.journal.Status(); err != nil {
		t.Fatalf("pre-mutation cancellation faulted journal: %v", err)
	}
	replay.stale = original
	replayStepTest(t, replay, revision.Identity.Owner, true)
}

func TestPostingJournalReplayRetriesAfterInterruptedProgress(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	ctx, cancel := context.WithCancel(context.Background())
	original := replay.directory.observers[0]
	replay.directory.observers[0] = replayCancelObserver{PostingObserver: original, cancel: cancel}
	progressed, err := replay.step(ctx, revision.Identity.Owner)
	if progressed || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted progress = %t, %v", progressed, err)
	}
	if _, err := replay.journal.Status(); err != nil {
		t.Fatalf("interruption faulted journal: %v", err)
	}
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Phase != postingJournalApplying || entry.Offset != 0 ||
		!replayHasPostingTest(t, replay, revision.Postings[0].WordHash, revision.Identity.Owner) {
		t.Fatalf("interrupted application = %+v", entry)
	}
	replay.directory.observers[0] = original
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	replayStepTest(t, replay, revision.Identity.Owner, false)
}

func TestPostingJournalReplayFaultsOnPartialApplication(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(fmt.Sprintf("stale-%t", stale), func(t *testing.T) {
			assertReplayPartialApplication(t, stale)
		})
	}
}

func assertReplayPartialApplication(t *testing.T, stale bool) {
	t.Helper()
	replay, engine := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	if stale {
		replayStoreTest(t, replay, postingWithHashes("DDDDDDDDDDDD", revision.Identity.Owner))
	}
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	before := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if stale {
		engine.deleteErrors[replayReferencesBucket] = errJournalInjected
	} else {
		engine.putErrors[replayReferencesBucket] = errJournalInjected
	}
	progressed, err := replay.step(context.Background(), revision.Identity.Owner)
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, errJournalInjected) {
		t.Fatalf("partial application = %t, %v", progressed, err)
	}
	after := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if after.Phase != before.Phase || after.Offset != before.Offset ||
		!slices.Equal(after.Stale, before.Stale) {
		t.Fatalf("partial application lost intent = %+v", after)
	}
	word := before.Revision.Postings[0].WordHash
	if stale {
		word = "DDDDDDDDDDDD"
	}
	if replayHasPostingTest(t, replay, word, revision.Identity.Owner) == stale {
		t.Fatal("fixture did not leave the posting mutation visible")
	}
	delete(engine.deleteErrors, replayReferencesBucket)
	delete(engine.putErrors, replayReferencesBucket)
	if progressed, err := replay.step(
		context.Background(),
		revision.Identity.Owner,
	); progressed ||
		!errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("faulted retry = %t, %v", progressed, err)
	}
}

func TestPostingJournalReplayFaultsOnProgressFailure(t *testing.T) {
	replay, engine := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	before, err := replay.journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	engine.putErrors[postingJournalBucket] = errJournalInjected
	progressed, err := replay.step(context.Background(), revision.Identity.Owner)
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, errJournalInjected) {
		t.Fatalf("progress failure = %t, %v", progressed, err)
	}
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Offset != 0 ||
		!replayHasPostingTest(t, replay, revision.Postings[0].WordHash, revision.Identity.Owner) {
		t.Fatalf("progress failure lost intent = %+v", entry)
	}
	after, err := replay.journal.Status()
	if !errors.Is(err, ErrPostingJournalFault) || after != before {
		t.Fatalf("fault changed charge = %+v, %v; want %+v", after, err, before)
	}
}

func TestPostingJournalReplayAbsentOwnerAndCleanupFailure(t *testing.T) {
	replay, engine := newReplayTest(t, journalLimitsForTest())
	replayStepTest(t, replay, "AAAAAAAAAAAA", false)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	replayStoreTest(t, replay, postingWithHashes("DDDDDDDDDDDD", revision.Identity.Owner))
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	engine.putErrors[postingJournalBucket] = errJournalInjected
	progressed, err := replay.step(context.Background(), revision.Identity.Owner)
	if progressed || !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("cleanup failure = %t, %v", progressed, err)
	}
	entry := journalRecordTest(t, replay.journal, revision.Identity.Owner).Revisions[0]
	if entry.Phase != postingJournalStalePrepared ||
		!slices.Equal(entry.Stale, []yagomodel.Hash{"DDDDDDDDDDDD"}) {
		t.Fatalf("cleanup failure lost stale intent = %+v", entry)
	}
	if replayHasPostingTest(t, replay, "DDDDDDDDDDDD", revision.Identity.Owner) {
		t.Fatal("cleanup fixture did not delete the stale posting")
	}
}

func TestPostingJournalReplayEligibilityDoesNotDependOnCapacity(t *testing.T) {
	limits := journalLimitsForTest()
	limits.revisions = 1
	journal, _ := newJournalTest(t, limits)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(2, "CCCCCCCCCCCC", 1, "b")
	appendJournalTest(t, journal, first, true)
	if err := journal.Eligible(second); err != nil {
		t.Fatalf("capacity changed eligibility: %v", err)
	}
	if inserted, err := journal.Append(
		context.Background(),
		second,
	); inserted ||
		!errors.Is(err, ErrPostingJournalFull) {
		t.Fatalf("occupied capacity = %t, %v", inserted, err)
	}
}

func TestPostingJournalReplayChecksFaultAtMutationBoundary(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, replay.journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	gate := &replayGatedObserver{
		PostingObserver: replay.directory.observers[0],
		entered:         make(chan struct{}),
		release:         make(chan struct{}),
	}
	replay.directory.observers[0] = gate
	applied := make(chan error, 1)
	go func() {
		_, err := replay.step(context.Background(), revision.Identity.Owner)
		applied <- err
	}()
	<-gate.entered
	replay.journal.mu.Lock()
	_ = replay.journal.latch(errJournalInjected)
	replay.journal.mu.Unlock()
	close(gate.release)
	if err := <-applied; !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("application after fault = %v", err)
	}
}

func TestPostingJournalReplayMatchesFirstIncompleteProgress(t *testing.T) {
	for _, mismatch := range []string{"none", "later", "fingerprint", "phase", "missing"} {
		t.Run(mismatch, func(t *testing.T) {
			assertReplayProgressMatch(t, mismatch)
		})
	}
}

func assertReplayProgressMatch(t *testing.T, mismatch string) {
	t.Helper()
	replay, _ := newReplayTest(t, journalLimitsForTest())
	journal := replay.journal
	owner := yagomodel.Hash("AAAAAAAAAAAA")
	completed := journalRevision(1, owner, 1, "a")
	completed.Postings = nil
	first := journalRevision(1, owner, 2, "b")
	later := journalRevision(1, owner, 3, "c")
	appendJournalTest(t, journal, completed, true)
	appendJournalTest(t, journal, first, true)
	appendJournalTest(t, journal, later, true)
	replayStepTest(t, replay, owner, true)
	before := journalRecordTest(t, journal, owner)
	usage, err := journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	expected := before.Revisions[1]
	switch mismatch {
	case "later":
		expected = before.Revisions[2]
	case "fingerprint":
		expected.Revision.Fingerprint[0]++
	case "phase":
		expected.Phase = postingJournalApplying
	case "missing":
		owner = "CCCCCCCCCCCC"
	}
	next := expected
	next.Phase = postingJournalApplying
	progressed, err := journal.replayProgress(context.Background(), owner, expected, next)
	after := journalRecordTest(t, journal, first.Identity.Owner)
	afterUsage, statusErr := journal.Status()
	if mismatch == "none" {
		before.Revisions[1] = next
		if !progressed || err != nil || statusErr != nil || afterUsage != usage ||
			!reflect.DeepEqual(after, before) {
			t.Fatalf(
				"matching progress = %t, %v; record %+v; status %+v, %v",
				progressed,
				err,
				after,
				afterUsage,
				statusErr,
			)
		}
		return
	}
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, vault.ErrCorruptValue) ||
		!errors.Is(statusErr, ErrPostingJournalFault) ||
		afterUsage != usage ||
		!reflect.DeepEqual(after, before) {
		t.Fatalf(
			"mismatched progress = %t, %v; record %+v; status %+v, %v",
			progressed,
			err,
			after,
			afterUsage,
			statusErr,
		)
	}
}

type replayCancelEngine struct {
	*journalTestEngine
	cancel context.CancelFunc
}

func (e *replayCancelEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if e.cancel != nil {
		cancel := e.cancel
		e.cancel = nil
		return e.journalTestEngine.Update(ctx, func(tx vault.EngineTxn) error {
			cancel()
			return fn(tx)
		})
	}
	return e.journalTestEngine.Update(ctx, fn)
}

func TestPostingJournalReplayCancellationAtMutationBoundary(t *testing.T) {
	for _, afterFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("after-first-%t", afterFirst), func(t *testing.T) {
			assertReplayCancellationBoundary(t, afterFirst)
		})
	}
}

func assertReplayCancellationBoundary(t *testing.T, afterFirst bool) {
	t.Helper()
	engine := &replayCancelEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(context.Background(), storage, journalLimitsForTest())
	if err != nil {
		t.Fatal(err)
	}
	replay := replayForJournalTest(t, journal)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings = append(
		revision.Postings,
		postingWithHashes("CCCCCCCCCCCC", revision.Identity.Owner),
	)
	appendJournalTest(t, journal, revision, true)
	replayStepTest(t, replay, revision.Identity.Owner, true)
	before, err := journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if afterFirst {
		replay.directory.observers[0] = replayCancelObserver{
			PostingObserver: replay.directory.observers[0],
			cancel:          cancel,
		}
	} else {
		engine.cancel = cancel
	}
	progressed, err := replay.step(ctx, revision.Identity.Owner)
	entry := journalRecordTest(t, journal, revision.Identity.Owner).Revisions[0]
	after, statusErr := journal.Status()
	if progressed || !errors.Is(err, context.Canceled) || entry.Phase != postingJournalApplying ||
		entry.Offset != 0 || after != before {
		t.Fatalf(
			"canceled application = %t, %v; entry %+v; status %+v, %v",
			progressed,
			err,
			entry,
			after,
			statusErr,
		)
	}
	if afterFirst && !errors.Is(err, ErrPostingJournalFault) {
		t.Fatalf("partial cancellation did not fault: %v", err)
	}
	assertReplayCanceledApplication(t, replay, revision, statusErr, afterFirst)
}

func assertReplayCanceledApplication(
	t *testing.T,
	replay *postingJournalReplay,
	revision PostingJournalRevision,
	statusErr error,
	afterFirst bool,
) {
	t.Helper()
	owner := revision.Identity.Owner
	firstPresent := replayHasPostingTest(t, replay, revision.Postings[0].WordHash, owner)
	secondPresent := replayHasPostingTest(t, replay, revision.Postings[1].WordHash, owner)
	if afterFirst {
		if !errors.Is(statusErr, ErrPostingJournalFault) || !firstPresent || secondPresent {
			t.Fatalf(
				"partial cancellation status = %v; postings %t, %t",
				statusErr,
				firstPresent,
				secondPresent,
			)
		}
		if progressed, retryErr := replay.step(context.Background(), owner); progressed ||
			!errors.Is(retryErr, ErrPostingJournalFault) {
			t.Fatalf("faulted retry = %t, %v", progressed, retryErr)
		}
		return
	}
	if statusErr != nil || firstPresent || secondPresent {
		t.Fatalf(
			"pre-mutation cancellation = %v; postings %t, %t",
			statusErr,
			firstPresent,
			secondPresent,
		)
	}
	replayStepTest(t, replay, owner, true)
	replayStepTest(t, replay, owner, true)
	replayStepTest(t, replay, owner, false)
}

func TestPostingJournalReplayPreservesLateMutationFailure(t *testing.T) {
	replay, _ := newReplayTest(t, journalLimitsForTest())
	earlier := errors.New("earlier storage failure")
	later := errors.New("later storage failure")
	err := replay.mutate(context.Background(), func(_ *vault.Txn, attempted *bool) error {
		*attempted = true
		replay.journal.mu.Lock()
		_ = replay.journal.latch(earlier)
		replay.journal.mu.Unlock()
		return later
	})
	if !errors.Is(err, ErrPostingJournalFault) || !errors.Is(err, later) {
		t.Fatalf("late mutation failure = %v", err)
	}
}

func oversizedStoredPostingTest(
	t *testing.T,
	codec postingJournalCodec,
	record postingJournalRecord,
) []byte {
	t.Helper()
	raw, err := codec.Encode(record)
	if err != nil {
		t.Fatalf("encode exact-size record: %v", err)
	}
	entries := record.Revisions
	postings := entries[len(entries)-1].Revision.Postings
	value := postings[len(postings)-1].Properties["x"]
	var exact, oversized [binary.MaxVarintLen64]byte
	exactLength := binary.PutUvarint(exact[:], uint64(len(value)))
	oversizedLength := binary.PutUvarint(oversized[:], uint64(len(value)+1))
	position := len(raw) - len(value) - exactLength
	if position < 0 || !bytes.Equal(raw[position:position+exactLength], exact[:exactLength]) ||
		!bytes.Equal(raw[position+exactLength:], []byte(value)) {
		t.Fatal("exact-size value is not the final encoded field")
	}
	result := append([]byte(nil), raw[:position]...)
	result = append(result, oversized[:oversizedLength]...)
	result = append(result, raw[position+exactLength:]...)
	return append(result, 'x')
}

func TestPostingJournalCodecRejectsOversizedStoredPosting(t *testing.T) {
	limits := journalLimitsForTest()
	limits.recordBytes = 8 << 20
	limits.bytes = 16 << 20
	codec := postingJournalCodec{limits: limits}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	large := revision.Postings[0]
	large.WordHash = "CCCCCCCCCCCC"
	large.Properties["x"] = string(make([]byte, postingJournalChunkBytes-46))
	revision.Postings = []yagomodel.RWIPosting{
		postingWithHashes("BBBBBBBBBBBB", revision.Identity.Owner), large,
	}
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	raw := oversizedStoredPostingTest(t, codec, record)
	if _, err := codec.Decode(raw); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Errorf("oversized stored posting decode = %v", err)
	}
	revision.Postings[1].Properties["x"] += "x"
	if _, err := codec.Encode(record); !errors.Is(err, ErrPostingJournalIneligible) {
		t.Errorf("oversized posting encode = %v", err)
	}
}

func replayWaitingPostingTest(
	t *testing.T,
	replay *postingJournalReplay,
	word, owner yagomodel.Hash,
) bool {
	t.Helper()
	var found bool
	if err := replay.journal.vault.View(context.Background(), func(tx *vault.Txn) error {
		found = replay.directory.outboundSelected.Contains(tx, postingKey(word, owner))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return found
}

func replayStoreWaitingTest(
	t *testing.T,
	replay *postingJournalReplay,
	word, owner yagomodel.Hash,
) {
	t.Helper()
	if err := replay.journal.vault.Update(context.Background(), func(tx *vault.Txn) error {
		return replay.directory.outboundSelected.Put(
			tx,
			postingKey(word, owner),
			postingWithHashes(word, owner),
		)
	}); err != nil {
		t.Fatal(err)
	}
}

func replayStoredLimitFixture(
	t *testing.T,
) (*postingJournalReplay, *journalTestEngine, PostingJournalRevision) {
	t.Helper()
	limits := journalLimitsForTest()
	limits.recordBytes = 8 << 20
	limits.bytes = 16 << 20
	replay, engine := newReplayTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings[0].Properties["x"] = string(make([]byte, postingJournalChunkBytes-46))
	stale := yagomodel.Hash("DDDDDDDDDDDD")
	replayStoreTest(t, replay, postingWithHashes(stale, revision.Identity.Owner))
	replayStoreWaitingTest(t, replay, stale, revision.Identity.Owner)
	appendJournalTest(t, replay.journal, revision, true)
	return replay, engine, revision
}

func corruptReplayStoredPosting(
	t *testing.T,
	replay *postingJournalReplay,
	engine *journalTestEngine,
	owner yagomodel.Hash,
) {
	t.Helper()
	record := journalRecordTest(t, replay.journal, owner)
	engine.buckets[postingJournalBucket][owner.String()] = oversizedStoredPostingTest(
		t, postingJournalCodec{limits: replay.journal.limits}, record,
	)
}

func assertReplayStaleAndWaiting(t *testing.T, replay *postingJournalReplay, owner yagomodel.Hash) {
	t.Helper()
	stale := yagomodel.Hash("DDDDDDDDDDDD")
	if !replayHasPostingTest(t, replay, stale, owner) ||
		!replayWaitingPostingTest(t, replay, stale, owner) {
		t.Error("oversized stored posting deleted a stale posting or waiting row")
	}
}

func TestPostingJournalReplayStoredPostingLimit(t *testing.T) {
	for _, phase := range []string{"exact", "reopen", "pending", "prepared"} {
		t.Run(phase, func(t *testing.T) {
			replay, engine, revision := replayStoredLimitFixture(t)
			if phase == "exact" || phase == "reopen" {
				assertReplayStoredLimitReopen(t, replay, engine, revision, phase == "exact")
				return
			}
			assertReplayStoredLimitMutation(t, replay, engine, revision, phase == "prepared")
		})
	}
}

func assertReplayStoredLimitReopen(
	t *testing.T,
	replay *postingJournalReplay,
	engine *journalTestEngine,
	revision PostingJournalRevision,
	exact bool,
) {
	t.Helper()
	owner := revision.Identity.Owner
	if !exact {
		corruptReplayStoredPosting(t, replay, engine, owner)
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(context.Background(), storage, replay.journal.limits)
	if !exact {
		if !errors.Is(err, vault.ErrCorruptValue) || !errors.Is(err, ErrPostingJournalMalformed) {
			t.Errorf("oversized record reopen = %v", err)
		}
		assertReplayStaleAndWaiting(t, replay, owner)
		return
	}
	if err != nil {
		t.Fatalf("reopen exact-size record: %v", err)
	}
	replay = replayForJournalTest(t, journal)
	for range 5 {
		replayStepTest(t, replay, owner, true)
	}
	replayStepTest(t, replay, owner, false)
	stale := yagomodel.Hash("DDDDDDDDDDDD")
	if !replayHasPostingTest(t, replay, revision.Postings[0].WordHash, owner) ||
		replayHasPostingTest(
			t,
			replay,
			stale,
			owner,
		) || replayWaitingPostingTest(t, replay, stale, owner) {
		t.Fatal("exact-size replay did not apply the revision")
	}
}

func assertReplayStoredLimitMutation(
	t *testing.T,
	replay *postingJournalReplay,
	engine *journalTestEngine,
	revision PostingJournalRevision,
	prepared bool,
) {
	t.Helper()
	owner := revision.Identity.Owner
	before, err := replay.journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	if prepared {
		replayStepTest(t, replay, owner, true)
	}
	corruptReplayStoredPosting(t, replay, engine, owner)
	progressed, err := replay.step(context.Background(), owner)
	if progressed || !errors.Is(err, ErrPostingJournalFault) ||
		!errors.Is(err, vault.ErrCorruptValue) || !errors.Is(err, ErrPostingJournalMalformed) {
		t.Errorf("oversized stored posting replay = %t, %v", progressed, err)
	}
	after, statusErr := replay.journal.Status()
	if after != before || !errors.Is(statusErr, ErrPostingJournalFault) {
		t.Errorf(
			"oversized record changed charge or did not fault = %+v, %v; want %+v",
			after,
			statusErr,
			before,
		)
	}
	assertReplayStaleAndWaiting(t, replay, owner)
}

type replayProgressCancelEngine struct {
	*journalTestEngine
	cancel     context.CancelFunc
	afterFirst bool
}

func (e *replayProgressCancelEngine) Update(
	ctx context.Context,
	fn func(vault.EngineTxn) error,
) error {
	if e.cancel == nil {
		return e.journalTestEngine.Update(ctx, fn)
	}
	cancel := e.cancel
	e.cancel = nil
	return e.journalTestEngine.Update(ctx, func(tx vault.EngineTxn) error {
		if e.afterFirst {
			if err := fn(journalDiscardTxn{EngineTxn: tx}); err != nil {
				return err
			}
		}
		cancel()
		return fn(tx)
	})
}

func TestPostingJournalReplayProgressCallbackCancellation(t *testing.T) {
	for _, prepare := range []bool{false, true} {
		for _, afterFirst := range []bool{false, true} {
			t.Run(
				fmt.Sprintf("prepare-%t-after-attempt-%t", prepare, afterFirst),
				func(t *testing.T) {
					assertReplayProgressCallbackCancellation(t, prepare, afterFirst)
				},
			)
		}
	}
}

func assertReplayProgressCallbackCancellation(t *testing.T, prepare, afterFirst bool) {
	t.Helper()
	engine := &replayProgressCancelEngine{
		journalTestEngine: &journalTestEngine{scriptedEngine: newScriptedEngine()},
	}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	journal, err := openPostingJournal(t.Context(), storage, journalLimitsForTest())
	if err != nil {
		t.Fatal(err)
	}
	replay := replayForJournalTest(t, journal)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	before := journalRecordTest(t, journal, revision.Identity.Owner)
	usage := journalStatusTest(t, journal)
	expected := before.Revisions[0]
	next := expected
	next.Phase = postingJournalApplying
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	engine.cancel = cancel
	engine.afterFirst = afterFirst
	var progressed bool
	if prepare {
		progressed, err = replay.step(ctx, revision.Identity.Owner)
	} else {
		progressed, err = journal.replayProgress(ctx, revision.Identity.Owner, expected, next)
	}
	after, statusErr := journal.Status()
	if progressed || !errors.Is(err, context.Canceled) || after != usage ||
		!reflect.DeepEqual(journalRecordTest(t, journal, revision.Identity.Owner), before) {
		t.Fatalf("canceled progress = %t, %v; status %+v, %v", progressed, err, after, statusErr)
	}
	if afterFirst {
		if !errors.Is(err, ErrPostingJournalFault) ||
			!errors.Is(statusErr, ErrPostingJournalFault) {
			t.Fatalf("uncertain progress did not fault: %v; %v", err, statusErr)
		}
		if progressed, err := replay.step(t.Context(), revision.Identity.Owner); progressed ||
			!errors.Is(err, ErrPostingJournalFault) {
			t.Fatalf("retry after uncertain progress = %t, %v", progressed, err)
		}
		return
	}
	if statusErr != nil {
		t.Fatalf("pre-mutation cancellation faulted: %v", statusErr)
	}
	replayStepTest(t, replay, revision.Identity.Owner, true)
}

func TestPostingJournalReplayRejectsInvalidStaleQuery(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("invalid-%t", invalid), func(t *testing.T) {
			replay, _ := newReplayTest(t, journalLimitsForTest())
			revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
			appendJournalTest(t, replay.journal, revision, true)
			before := journalRecordTest(t, replay.journal, revision.Identity.Owner)
			usage := journalStatusTest(t, replay.journal)
			word := yagomodel.Hash("DDDDDDDDDDDD")
			if invalid {
				word = "bad"
			}
			replay.stale = replayFixedStaleQuery{word: word}
			progressed, err := replay.step(t.Context(), revision.Identity.Owner)
			after, statusErr := replay.journal.Status()
			record := journalRecordTest(t, replay.journal, revision.Identity.Owner)
			if !invalid {
				if !progressed || err != nil || statusErr != nil || after != usage ||
					record.Revisions[0].Phase != postingJournalStalePrepared ||
					!slices.Equal(record.Revisions[0].Stale, []yagomodel.Hash{word}) {
					t.Fatalf(
						"valid stale query = %t, %v; status %+v, %v",
						progressed,
						err,
						after,
						statusErr,
					)
				}
				return
			}
			if progressed || !errors.Is(err, ErrPostingJournalFault) ||
				!errors.Is(
					err,
					ErrPostingJournalMalformed,
				) || !errors.Is(statusErr, ErrPostingJournalFault) ||
				after != usage || !reflect.DeepEqual(record, before) {
				t.Fatalf(
					"invalid stale query = %t, %v; status %+v, %v",
					progressed,
					err,
					after,
					statusErr,
				)
			}
		})
	}
}

type replayFixedStaleQuery struct{ word yagomodel.Hash }

func (q replayFixedStaleQuery) StaleWords(
	context.Context,
	*vault.Txn,
	yagomodel.Hash,
	map[yagomodel.Hash]struct{},
	int,
) ([]yagomodel.Hash, error) {
	return []yagomodel.Hash{q.word}, nil
}

func TestPostingJournalReplayChunkEligibility(t *testing.T) {
	limits := journalLimitsForTest()
	limits.recordBytes = 8 << 20
	limits.bytes = 16 << 20
	journal, _ := newJournalTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings[0].Properties["x"] = string(make([]byte, (4<<20)-46))
	if err := journal.Eligible(revision); err != nil {
		t.Fatalf("exact-size posting refused: %v", err)
	}
	revision.Postings[0].Properties["x"] += "x"
	if err := journal.Eligible(revision); !errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("oversized posting eligibility = %v", err)
	}
	if inserted, err := journal.Append(
		context.Background(),
		revision,
	); inserted ||
		!errors.Is(err, ErrPostingJournalIneligible) {
		t.Fatalf("oversized append = %t, %v", inserted, err)
	}
	if status, err := journal.Status(); err != nil || status != (PostingJournalStatus{}) {
		t.Fatalf("eligibility changed journal = %+v, %v", status, err)
	}
}
