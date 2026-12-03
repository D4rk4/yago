package rwi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

var errJournalInjected = errors.New("injected journal storage failure")

type journalTestEngine struct {
	*scriptedEngine
	replay    bool
	before    error
	after     error
	view      error
	syncError error
	syncCalls int
}

func (e *journalTestEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if e.before != nil {
		return e.before
	}
	err := e.scriptedEngine.Update(ctx, func(tx vault.EngineTxn) error {
		if e.replay {
			if err := fn(journalDiscardTxn{EngineTxn: tx}); err != nil {
				return err
			}
		}
		return fn(tx)
	})
	if err != nil {
		return err
	}
	return e.after
}

func (e *journalTestEngine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if e.view != nil {
		return e.view
	}
	return e.scriptedEngine.View(ctx, fn)
}

func (e *journalTestEngine) SetDeferredFsync(bool)      {}
func (e *journalTestEngine) DeferredFsyncEnabled() bool { return false }
func (e *journalTestEngine) SyncShards(context.Context) error {
	e.syncCalls++
	return e.syncError
}

type journalDiscardTxn struct{ vault.EngineTxn }

func (tx journalDiscardTxn) Bucket(name vault.Name) vault.EngineBucket {
	return journalDiscardBucket{EngineBucket: tx.EngineTxn.Bucket(name)}
}

type journalDiscardBucket struct{ vault.EngineBucket }

func (journalDiscardBucket) Put(vault.Key, []byte) error { return nil }
func (journalDiscardBucket) Delete(vault.Key) error      { return nil }

func journalLimitsForTest() postingJournalLimits {
	return postingJournalLimits{
		revisions:     16,
		bytes:         1 << 20,
		recordBytes:   1 << 18,
		identityBytes: 256,
		pageSize:      2,
	}
}

func openJournalTest(
	t *testing.T,
	engine *journalTestEngine,
	limits postingJournalLimits,
) *PostingJournal {
	t.Helper()
	v, err := vault.New(engine)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	journal, err := openPostingJournal(context.Background(), v, limits)
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	return journal
}

func newJournalTest(
	t *testing.T,
	limits postingJournalLimits,
) (*PostingJournal, *journalTestEngine) {
	t.Helper()
	engine := &journalTestEngine{scriptedEngine: newScriptedEngine()}
	return openJournalTest(t, engine, limits), engine
}

func journalRevision(
	source byte,
	owner yagomodel.Hash,
	second int64,
	id string,
) PostingJournalRevision {
	return PostingJournalRevision{
		Identity: PostingJournalIdentity{
			Source: [32]byte{source}, Owner: owner,
			ObservedAt: time.Unix(second, 123).UTC(), ObservationID: id,
		},
		Fingerprint: [32]byte{source, byte(second)},
		Postings: []yagomodel.RWIPosting{{
			WordHash:   "BBBBBBBBBBBB",
			Properties: map[string]string{yagomodel.ColURLHash: owner.String(), "extra": "value"},
		}},
	}
}

func appendJournalTest(
	t *testing.T,
	journal *PostingJournal,
	revision PostingJournalRevision,
	want bool,
) {
	t.Helper()
	inserted, err := journal.Append(context.Background(), revision)
	if err != nil || inserted != want {
		t.Fatalf("append = %t, %v; want %t, nil", inserted, err, want)
	}
}

func journalRecordTest(
	t *testing.T,
	journal *PostingJournal,
	owner yagomodel.Hash,
) postingJournalRecord {
	t.Helper()
	var record postingJournalRecord
	err := journal.vault.View(context.Background(), func(tx *vault.Txn) error {
		var found bool
		var readErr error
		var decoded postingJournalDecoded
		decoded, found, readErr = journal.records.GetWithinSize(
			tx,
			vault.Key(owner),
			journal.limits.recordBytes,
		)
		record = decoded.record
		if readErr != nil {
			return fmt.Errorf("read test journal record: %w", readErr)
		}
		if !found {
			return errors.New("journal record missing")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestPostingJournalFIFOIdentityAndImmutability(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	first := journalRevision(1, "AAAAAAAAAAAA", 10, "a")
	second := journalRevision(1, "AAAAAAAAAAAA", 10, "b")
	third := journalRevision(1, "AAAAAAAAAAAA", 11, "a")
	appendJournalTest(t, journal, first, true)
	appendJournalTest(t, journal, second, true)
	appendJournalTest(t, journal, third, true)
	before, err := journal.Status()
	if err != nil || before.Revisions != 3 || before.Bytes == 0 {
		t.Fatalf("usage = %+v, %v", before, err)
	}
	appendJournalTest(t, journal, first, false)
	after, err := journal.Status()
	if err != nil || after != before {
		t.Fatalf("duplicate changed usage: %+v -> %+v, %v", before, after, err)
	}
	found, err := journal.Lookup(context.Background(), first.Identity, first.Fingerprint)
	if err != nil || !found {
		t.Fatalf("lookup = %t, %v", found, err)
	}
	assertPostingJournalConflicts(t, journal, first)
	older := journalRevision(1, "AAAAAAAAAAAA", 9, "z")
	if _, err := journal.Append(
		context.Background(),
		older,
	); !errors.Is(
		err,
		ErrPostingJournalOutOfOrder,
	) {
		t.Fatalf("older revision = %v", err)
	}
	otherSource := journalRevision(2, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, otherSource, true)
	first.Postings[0].Properties["extra"] = "mutated"
	record := journalRecordTest(t, journal, "AAAAAAAAAAAA")
	if len(record.Revisions) != 4 {
		t.Fatalf("pending revisions = %d", len(record.Revisions))
	}
	for index, want := range []string{"a", "b", "a", "a"} {
		if got := record.Revisions[index].Revision.Identity.ObservationID; got != want {
			t.Fatalf("revision %d identity = %q, want %q", index, got, want)
		}
	}
	if got := record.Revisions[0].Revision.Postings[0].Properties["extra"]; got != "value" {
		t.Fatalf("stored payload changed to %q", got)
	}
}

func assertPostingJournalConflicts(
	t *testing.T,
	journal *PostingJournal,
	revision PostingJournalRevision,
) {
	t.Helper()
	changed := revision
	changed.Fingerprint = [32]byte{9}
	if _, err := journal.Lookup(
		context.Background(),
		changed.Identity,
		changed.Fingerprint,
	); !errors.Is(
		err,
		ErrPostingJournalConflict,
	) {
		t.Fatalf("lookup conflict = %v", err)
	}
	if _, err := journal.Append(
		context.Background(),
		changed,
	); !errors.Is(
		err,
		ErrPostingJournalConflict,
	) {
		t.Fatalf("append fingerprint conflict = %v", err)
	}
	changed = revision
	changed.Postings = []yagomodel.RWIPosting{
		{
			WordHash:   "CCCCCCCCCCCC",
			Properties: map[string]string{yagomodel.ColURLHash: "AAAAAAAAAAAA"},
		},
	}
	if _, err := journal.Append(
		context.Background(),
		changed,
	); !errors.Is(
		err,
		ErrPostingJournalConflict,
	) {
		t.Fatalf("append payload conflict = %v", err)
	}
}

func TestPostingJournalCodecRoundTripAndCorruption(t *testing.T) {
	limits := journalLimitsForTest()
	codec := postingJournalCodec{limits: limits}
	revision := journalRevision(7, "AAAAAAAAAAAA", 10, "id")
	revision.Postings[0].Properties["bytes"] = string([]byte{0xff, 0, 0xfe})
	want := postingJournalRecord{
		Revisions: []postingJournalEntry{
			{
				Revision: revision,
				Phase:    postingJournalStalePrepared,
				Stale:    []yagomodel.Hash{"CCCCCCCCCCCC"},
			},
		},
	}
	raw, err := codec.Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := codec.Decode(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %#v, %v; want %#v", got, err, want)
	}
	for cut := 0; cut < len(raw); cut++ {
		if _, err := codec.Decode(raw[:cut]); err == nil {
			t.Fatalf("accepted truncated record at %d/%d", cut, len(raw))
		}
	}
	wrongVersion := append([]byte(nil), raw...)
	wrongVersion[0] = 0xff
	if _, err := codec.Decode(wrongVersion); err == nil {
		t.Fatal("accepted unknown codec version")
	}
	if _, err := codec.Decode(append(append([]byte(nil), raw...), 0)); err == nil {
		t.Fatal("accepted trailing record data")
	}
	bad := want
	bad.Revisions = append([]postingJournalEntry(nil), want.Revisions...)
	bad.Revisions[0].Stale = make([]yagomodel.Hash, 128)
	for index := range bad.Revisions[0].Stale {
		bad.Revisions[0].Stale[index] = "CCCCCCCCCCCC"
	}
	if _, err := codec.Encode(bad); err != nil {
		t.Fatalf("refused 128-word stale chunk: %v", err)
	}
	bad.Revisions[0].Stale = append(bad.Revisions[0].Stale, "CCCCCCCCCCCC")
	if _, err := codec.Encode(bad); err == nil {
		t.Fatal("accepted stale chunk over 128 words")
	}
}

func TestPostingJournalCodecCanonicalBytesAndOwnerProperty(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	const canonical = "01010100000000000000000000000000000000000000000000000000000000000000" +
		"41414141414141414141414100000000000000017b016101010000000000000000000000" +
		"0000000000000000000000000000000000000000000001424242424242424242424242" +
		"030565787472610576616c756501680c414141414141414141414141"
	raw, err := codec.Encode(record)
	if err != nil || hex.EncodeToString(raw) != canonical {
		t.Fatalf("canonical encoding = %x, %v; want %s", raw, err, canonical)
	}
	decoded, err := codec.Decode(raw)
	if err != nil || !reflect.DeepEqual(decoded, record) {
		t.Fatalf("canonical decoding = %+v, %v; want %+v", decoded, err, record)
	}
	for _, properties := range []map[string]string{nil, {}, {"extra": "value"}} {
		invalid := journalRevision(1, revision.Identity.Owner, 1, "a")
		invalid.Postings[0].Properties = properties
		if _, err := codec.Encode(postingJournalRecord{
			Revisions: []postingJournalEntry{{Revision: invalid}},
		}); !errors.Is(err, ErrPostingJournalMalformed) {
			t.Fatalf("posting without owner accepted: %v", err)
		}
	}
	withoutOwner := append([]byte(nil), raw[:len(raw)-28]...)
	withoutOwner = append(withoutOwner, 0)
	if _, err := codec.Decode(withoutOwner); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("stored posting without owner accepted: %v", err)
	}
}

func TestPostingJournalCodecRejectsMixedOwnerAndOrder(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	record := postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: first}, {Revision: second}},
	}
	raw, err := codec.Encode(record)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := codec.Decode(raw)
	if err != nil || !reflect.DeepEqual(decoded, record) {
		t.Fatalf("valid revisions = %+v, %v", decoded, err)
	}
	other := journalRevision(1, "CCCCCCCCCCCC", 2, "b")
	firstRaw, err := codec.Encode(postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: first}},
	})
	if err != nil {
		t.Fatal(err)
	}
	otherRaw, err := codec.Encode(postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: other}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mixed := append([]byte{postingJournalVersion, 2}, firstRaw[2:]...)
	mixed = append(mixed, otherRaw[2:]...)
	if _, err := codec.Decode(mixed); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("mixed stored owners accepted: %v", err)
	}
	record.Revisions[1].Revision = other
	if _, err := codec.Encode(record); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("mixed owners accepted: %v", err)
	}
	outOfOrder := append([]byte{postingJournalVersion, 2}, firstRaw[2:]...)
	outOfOrder = append(outOfOrder, firstRaw[2:]...)
	if _, err := codec.Decode(outOfOrder); !errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("duplicate stored observation accepted: %v", err)
	}
}

func TestPostingJournalCodecRefusesRegressingRevisionProgress(t *testing.T) {
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	valid := []postingJournalEntry{
		{Revision: revision, Phase: postingJournalPending},
		{
			Revision: revision,
			Phase:    postingJournalStalePrepared,
			Stale:    []yagomodel.Hash{"CCCCCCCCCCCC"},
		},
		{Revision: revision, Phase: postingJournalApplying, Offset: 1},
		{Revision: revision, Phase: postingJournalCompleted, Offset: 1},
	}
	for _, entry := range valid {
		if _, err := codec.Encode(
			postingJournalRecord{Revisions: []postingJournalEntry{entry}},
		); err != nil {
			t.Fatalf("valid phase %d offset %d: %v", entry.Phase, entry.Offset, err)
		}
	}
	invalid := []postingJournalEntry{
		{Revision: revision, Phase: postingJournalPending, Offset: 1},
		{Revision: revision, Phase: postingJournalStalePrepared},
		{
			Revision: revision,
			Phase:    postingJournalStalePrepared,
			Offset:   1,
			Stale:    []yagomodel.Hash{"CCCCCCCCCCCC"},
		},
		{Revision: revision, Phase: postingJournalCompleted},
	}
	for _, entry := range invalid {
		if _, err := codec.Encode(
			postingJournalRecord{Revisions: []postingJournalEntry{entry}},
		); err == nil {
			t.Fatalf("accepted phase %d offset %d", entry.Phase, entry.Offset)
		}
	}
}

func TestPostingJournalCodecBoundsDeclaredCountAllocations(t *testing.T) {
	const declared = 32768
	var count [binary.MaxVarintLen64]byte
	prefix := binary.PutUvarint(count[:], declared+1)
	posting := append([]byte("AAAAAAAAAAAA"), count[:prefix]...)
	posting = append(posting, make([]byte, declared)...)
	assertJournalDecodeAllocation(t, func() error {
		_, err := decodePostingJournalPosting(bytes.NewReader(posting))
		return err
	})

	prefix = binary.PutUvarint(count[:], declared)
	postings := append([]byte(nil), count[:prefix]...)
	postings = append(postings, make([]byte, declared*yagomodel.HashLength)...)
	assertJournalDecodeAllocation(t, func() error {
		_, _, err := decodePostingJournalPostings(bytes.NewReader(postings), 0)
		return err
	})
}

func assertJournalDecodeAllocation(t *testing.T, decode func() error) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := decode()
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("accepted malformed declared count")
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 128<<10 {
		t.Fatalf("malformed count allocated %d bytes", used)
	}
}

func TestPostingJournalCodecRejectsNoncanonicalLengths(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	raw, err := codec.Encode(
		postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codec.Decode(raw); err != nil {
		t.Fatalf("refused canonical record: %v", err)
	}
	noncanonical := append([]byte{raw[0], 0x81, 0x00}, raw[2:]...)
	if _, err := codec.Decode(noncanonical); err == nil {
		t.Fatal("accepted noncanonical record length")
	}
}

func TestPostingJournalCodecSizeAtExactBoundary(t *testing.T) {
	limits := journalLimitsForTest()
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings = nil
	revision.Identity.ObservationID = string(make([]byte, 125))
	codec := postingJournalCodec{limits: limits}
	record := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
	raw, err := codec.Encode(record)
	if err != nil {
		t.Fatal(err)
	}
	codec.limits.recordBytes = len(raw)
	if exact, err := codec.Encode(record); err != nil || len(exact) != len(raw) {
		t.Fatalf("encode exact size = %d, %v; want %d", len(exact), err, len(raw))
	}
	codec.limits.recordBytes--
	if _, err := codec.Encode(record); err == nil {
		t.Fatal("accepted record one byte over limit")
	}
}

func TestPostingJournalAdmissionAndFaultBoundaries(t *testing.T) {
	limits := journalLimitsForTest()
	limits.revisions = 2
	limits.identityBytes = 3
	journal, _ := newJournalTest(t, limits)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "abc")
	appendJournalTest(t, journal, first, true)
	differentPayload := first
	differentPayload.Fingerprint = [32]byte{99}
	tooLong := journalRevision(2, "CCCCCCCCCCCC", 2, "abcd")
	if _, err := journal.Append(
		context.Background(),
		tooLong,
	); !errors.Is(
		err,
		ErrPostingJournalIneligible,
	) {
		t.Fatalf("long identity = %v", err)
	}
	second := journalRevision(2, "CCCCCCCCCCCC", 2, "abc")
	appendJournalTest(t, journal, second, true)
	third := journalRevision(3, "DDDDDDDDDDDD", 3, "abc")
	if _, err := journal.Append(
		context.Background(),
		third,
	); !errors.Is(
		err,
		ErrPostingJournalFull,
	) {
		t.Fatalf("full revision budget = %v", err)
	}
	appendJournalTest(t, journal, first, false)
	if _, err := journal.Append(
		context.Background(),
		differentPayload,
	); !errors.Is(
		err,
		ErrPostingJournalConflict,
	) {
		t.Fatalf("conflict at capacity = %v", err)
	}
	usage, err := journal.Status()
	if err != nil || usage.Revisions != 2 {
		t.Fatalf("admission refusal changed status: %+v, %v", usage, err)
	}
}

func TestPostingJournalByteAndOwnerCapacity(t *testing.T) {
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	baseline, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, baseline, first, true)
	unit, err := baseline.Status()
	if err != nil || unit.Bytes == 0 {
		t.Fatalf("baseline usage = %+v, %v", unit, err)
	}
	limits := journalLimitsForTest()
	limits.bytes = unit.Bytes
	journal, _ := newJournalTest(t, limits)
	appendJournalTest(t, journal, first, true)
	second := journalRevision(2, "CCCCCCCCCCCC", 2, "a")
	if _, err := journal.Append(
		context.Background(),
		second,
	); !errors.Is(
		err,
		ErrPostingJournalFull,
	) {
		t.Fatalf("full byte budget = %v", err)
	}
	appendJournalTest(t, journal, first, false)
	limits.bytes = unit.Bytes - 1
	journal, _ = newJournalTest(t, limits)
	if _, err := journal.Append(
		context.Background(),
		first,
	); !errors.Is(
		err,
		ErrPostingJournalFull,
	) {
		t.Fatalf("one byte below budget = %v", err)
	}
	assertPostingJournalOwnerCapacity(t, unit.Bytes)
}

func assertPostingJournalOwnerCapacity(t *testing.T, unitBytes int) {
	t.Helper()
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	second := journalRevision(2, "CCCCCCCCCCCC", 2, "a")
	limits := journalLimitsForTest()
	limits.recordBytes = unitBytes
	journal, _ := newJournalTest(t, limits)
	appendJournalTest(t, journal, first, true)
	limits.recordBytes = unitBytes - 1
	shortJournal, _ := newJournalTest(t, limits)
	if _, err := shortJournal.Append(
		context.Background(),
		first,
	); !errors.Is(
		err,
		ErrPostingJournalIneligible,
	) {
		t.Fatalf("single record one byte over limit = %v", err)
	}
	next := journalRevision(1, "AAAAAAAAAAAA", 2, "a")
	if _, err := journal.Append(
		context.Background(),
		next,
	); !errors.Is(
		err,
		ErrPostingJournalFull,
	) {
		t.Fatalf("occupied owner record = %v", err)
	}
	appendJournalTest(t, journal, second, true)
	oversized := journalRevision(3, "DDDDDDDDDDDD", 3, "a")
	oversized.Postings[0].Properties["large"] = string(make([]byte, unitBytes))
	if _, err := journal.Append(
		context.Background(),
		oversized,
	); !errors.Is(
		err,
		ErrPostingJournalIneligible,
	) {
		t.Fatalf("inherent record overflow = %v", err)
	}
	occupiedOversized := journalRevision(1, "AAAAAAAAAAAA", 3, "b")
	occupiedOversized.Postings[0].Properties["large"] = string(make([]byte, unitBytes))
	if _, err := journal.Append(
		context.Background(),
		occupiedOversized,
	); !errors.Is(
		err,
		ErrPostingJournalIneligible,
	) {
		t.Fatalf("inherent overflow with occupied owner = %v", err)
	}
}

func TestPostingJournalRejectsMalformedWithoutPoisoning(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	valid := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	invalid := []PostingJournalRevision{valid, valid, valid, valid}
	invalid[0].Identity.Owner = "bad"
	invalid[1].Identity.ObservationID = ""
	invalid[2].Postings = []yagomodel.RWIPosting{
		{WordHash: "bad", Properties: map[string]string{yagomodel.ColURLHash: "AAAAAAAAAAAA"}},
	}
	invalid[3].Postings = []yagomodel.RWIPosting{
		{
			WordHash:   "BBBBBBBBBBBB",
			Properties: map[string]string{yagomodel.ColURLHash: "CCCCCCCCCCCC"},
		},
	}
	for index, revision := range invalid {
		if _, err := journal.Append(
			context.Background(),
			revision,
		); !errors.Is(
			err,
			ErrPostingJournalMalformed,
		) {
			t.Fatalf("invalid revision %d = %v", index, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := journal.Append(ctx, valid); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled append = %v", err)
	}
	if _, err := journal.Lookup(
		ctx,
		valid.Identity,
		valid.Fingerprint,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("canceled lookup = %v", err)
	}
	appendJournalTest(t, journal, valid, true)
}

func TestPostingJournalCancellationBeforeUpdateDoesNotLatch(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	engine.before = context.Canceled
	if _, err := journal.Append(context.Background(), revision); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled before update = %v", err)
	}
	usage, err := journal.Status()
	if err != nil || usage.Revisions != 0 || usage.Bytes != 0 {
		t.Fatalf("pre-update cancellation changed state: %+v, %v", usage, err)
	}
	engine.before = nil
	appendJournalTest(t, journal, revision, true)
}

func TestPostingJournalCancellationDuringReadDoesNotLatch(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	engine.view = context.Canceled
	if _, err := journal.Append(context.Background(), revision); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read = %v", err)
	}
	engine.view = nil
	appendJournalTest(t, journal, revision, true)
}

func TestPostingJournalReopenRebuildsAccountingAcrossPages(t *testing.T) {
	limits := journalLimitsForTest()
	journal, engine := newJournalTest(t, limits)
	for i, owner := range []yagomodel.Hash{"AAAAAAAAAAAA", "CCCCCCCCCCCC", "DDDDDDDDDDDD", "EEEEEEEEEEEE", "FFFFFFFFFFFF"} {
		appendJournalTest(t, journal, journalRevision(byte(i+1), owner, int64(i+1), "a"), true)
	}
	before, err := journal.Status()
	if err != nil || before.Revisions != 5 {
		t.Fatalf("before reopen = %+v, %v", before, err)
	}
	reopened := openJournalTest(t, engine, limits)
	after, err := reopened.Status()
	if err != nil || after != before {
		t.Fatalf("reopen accounting = %+v, %v; want %+v", after, err, before)
	}
	appendJournalTest(t, reopened, journalRevision(1, "AAAAAAAAAAAA", 1, "a"), false)
	appendJournalTest(t, reopened, journalRevision(1, "AAAAAAAAAAAA", 2, "b"), true)
}

func TestPostingJournalReplayedCallbackDoesNotDoubleCharge(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	engine.replay = true
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	usage, err := journal.Status()
	if err != nil || usage.Revisions != 1 {
		t.Fatalf("replay accounting = %+v, %v", usage, err)
	}
	reopened := openJournalTest(t, engine, journalLimitsForTest())
	recovered, err := reopened.Status()
	if err != nil || recovered != usage {
		t.Fatalf("replay recovery = %+v, %v; want %+v", recovered, err, usage)
	}
}

func TestPostingJournalAmbiguousCommitLatchesFault(t *testing.T) {
	for _, commitErr := range []error{errJournalInjected, context.Canceled} {
		t.Run(commitErr.Error(), func(t *testing.T) {
			journal, engine := newJournalTest(t, journalLimitsForTest())
			revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
			engine.after = commitErr
			engine.syncError = errJournalInjected
			if _, err := journal.Append(
				context.Background(),
				revision,
			); !errors.Is(err, ErrPostingJournalFault) ||
				!errors.Is(err, commitErr) {
				t.Fatalf("ambiguous append = %v", err)
			}
			usage, err := journal.Status()
			if !errors.Is(err, ErrPostingJournalFault) || usage.Revisions != 1 || usage.Bytes == 0 {
				t.Fatalf("fault accounting = %+v, %v", usage, err)
			}
			assertPostingJournalFaultPersists(t, journal, engine, revision, usage)
		})
	}
}

func assertPostingJournalFaultPersists(
	t *testing.T,
	journal *PostingJournal,
	engine *journalTestEngine,
	revision PostingJournalRevision,
	usage PostingJournalStatus,
) {
	t.Helper()
	engine.after = nil
	engine.syncError = nil
	newRevision := journalRevision(2, "CCCCCCCCCCCC", 2, "b")
	for attempt := range 3 {
		for _, candidate := range []PostingJournalRevision{revision, newRevision} {
			inserted, err := journal.Append(context.Background(), candidate)
			if inserted || !errors.Is(err, ErrPostingJournalFault) {
				t.Fatalf("faulted append attempt %d = %t, %v", attempt, inserted, err)
			}
			found, err := journal.Lookup(
				context.Background(),
				candidate.Identity,
				candidate.Fingerprint,
			)
			if found || !errors.Is(err, ErrPostingJournalFault) {
				t.Fatalf("faulted lookup attempt %d = %t, %v", attempt, found, err)
			}
		}
		got, err := journal.Status()
		if got != usage || !errors.Is(err, ErrPostingJournalFault) {
			t.Fatalf("faulted status attempt %d = %+v, %v; want %+v", attempt, got, err, usage)
		}
	}
	if engine.syncCalls != 0 {
		t.Fatalf("retried sync %d times after ambiguous commit", engine.syncCalls)
	}
}

func TestPostingJournalFailedMutationAndUnreadableRecordLatchFault(t *testing.T) {
	t.Run("mutation", func(t *testing.T) {
		journal, engine := newJournalTest(t, journalLimitsForTest())
		revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
		engine.putErrors[postingJournalBucket] = errJournalInjected
		if _, err := journal.Append(
			context.Background(),
			revision,
		); !errors.Is(
			err,
			ErrPostingJournalFault,
		) {
			t.Fatalf("failed mutation = %v", err)
		}
		usage, err := journal.Status()
		if !errors.Is(err, ErrPostingJournalFault) || usage.Revisions != 1 || usage.Bytes == 0 {
			t.Fatalf("failed mutation usage = %+v, %v", usage, err)
		}
		delete(engine.putErrors, postingJournalBucket)
		if _, err := journal.Append(
			context.Background(),
			revision,
		); !errors.Is(
			err,
			ErrPostingJournalFault,
		) {
			t.Fatalf("mutation retry after failure = %v", err)
		}
	})
	t.Run("read", func(t *testing.T) {
		journal, engine := newJournalTest(t, journalLimitsForTest())
		revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
		appendJournalTest(t, journal, revision, true)
		before, _ := journal.Status()
		engine.view = errJournalInjected
		if _, err := journal.Lookup(
			context.Background(),
			revision.Identity,
			revision.Fingerprint,
		); !errors.Is(
			err,
			ErrPostingJournalFault,
		) {
			t.Fatalf("unreadable record = %v", err)
		}
		engine.view = nil
		after, err := journal.Status()
		if !errors.Is(err, ErrPostingJournalFault) || after != before {
			t.Fatalf("unreadable accounting = %+v, %v; want %+v", after, err, before)
		}
		if _, err := journal.Append(
			context.Background(),
			revision,
		); !errors.Is(
			err,
			ErrPostingJournalFault,
		) {
			t.Fatalf("retry after read failure = %v", err)
		}
	})
}

func TestPostingJournalRejectsNoncanonicalOwnerHistory(t *testing.T) {
	codec := postingJournalCodec{limits: journalLimitsForTest()}
	first := journalRevision(1, "AAAAAAAAAAAA", 10, "b")
	older := journalRevision(1, "AAAAAAAAAAAA", 10, "a")
	other := journalRevision(2, "AAAAAAAAAAAA", 1, "a")
	valid := postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: first}, {Revision: other}},
	}
	if _, err := codec.Encode(valid); err != nil {
		t.Fatalf("valid independent source revisions = %v", err)
	}
	invalid := postingJournalRecord{
		Revisions: []postingJournalEntry{{Revision: first}, {Revision: other}, {Revision: older}},
	}
	if _, err := codec.Encode(invalid); err == nil {
		t.Fatal("accepted older revision after newer revision")
	}
	invalid.Revisions[2].Revision = first
	if _, err := codec.Encode(invalid); err == nil {
		t.Fatal("accepted duplicate revision identity")
	}
}

func TestPostingJournalCountsPreparedIntentWithinReserve(t *testing.T) {
	limits := journalLimitsForTest()
	journal, engine := newJournalTest(t, limits)
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	before, err := journal.Status()
	if err != nil {
		t.Fatal(err)
	}
	record := journalRecordTest(t, journal, revision.Identity.Owner)
	record.Revisions[0].Phase = postingJournalStalePrepared
	for range 128 {
		record.Revisions[0].Stale = append(record.Revisions[0].Stale, "CCCCCCCCCCCC")
	}
	if err := journal.vault.Update(context.Background(), func(tx *vault.Txn) error {
		return journal.records.Put(
			tx,
			vault.Key(revision.Identity.Owner),
			postingJournalDecoded{record: record},
		)
	}); err != nil {
		t.Fatal(err)
	}
	reopened := openJournalTest(t, engine, limits)
	after, err := reopened.Status()
	if err != nil || after != before {
		t.Fatalf("prepared intent changed reserved charge: %+v -> %+v, %v", before, after, err)
	}
}

type journalProgressCase struct {
	name   string
	phase  postingJournalPhase
	offset int
	stale  int
}

func journalProgressCases(postings int) []journalProgressCase {
	cases := []journalProgressCase{
		{name: "pending", phase: postingJournalPending},
		{name: "stale-1", phase: postingJournalStalePrepared, stale: 1},
		{name: "stale-127", phase: postingJournalStalePrepared, stale: 127},
		{name: "stale-128", phase: postingJournalStalePrepared, stale: 128},
		{name: "applying-0", phase: postingJournalApplying},
	}
	for _, offset := range []int{127, 128, 16383, 16384} {
		if offset <= postings {
			cases = append(cases, journalProgressCase{
				name: fmt.Sprintf(
					"applying-%d",
					offset,
				),
				phase:  postingJournalApplying,
				offset: offset,
			})
		}
	}
	return append(cases, journalProgressCase{
		name: "completed", phase: postingJournalCompleted, offset: postings,
	})
}

func journalRevisionWithPostings(count int) PostingJournalRevision {
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	posting := revision.Postings[0]
	revision.Postings = make([]yagomodel.RWIPosting, count)
	for index := range revision.Postings {
		revision.Postings[index] = posting
	}
	return revision
}

func journalProgressEntry(
	revision PostingJournalRevision,
	progress journalProgressCase,
) postingJournalEntry {
	entry := postingJournalEntry{Revision: revision, Phase: progress.phase, Offset: progress.offset}
	for range progress.stale {
		entry.Stale = append(entry.Stale, "CCCCCCCCCCCC")
	}
	return entry
}

func TestPostingJournalOffsetChargeBoundaries(t *testing.T) {
	limits := journalLimitsForTest()
	limits.bytes = 8 << 20
	limits.recordBytes = 4 << 20
	journal, _ := newJournalTest(t, limits)
	for _, count := range []int{0, 1, 127, 128, 16383, 16384} {
		t.Run(fmt.Sprintf("postings-%d", count), func(t *testing.T) {
			revision := journalRevisionWithPostings(count)
			pending := postingJournalRecord{Revisions: []postingJournalEntry{{Revision: revision}}}
			raw, err := (postingJournalCodec{limits: limits}).Encode(pending)
			if err != nil {
				t.Fatal(err)
			}
			var encoded [binary.MaxVarintLen64]byte
			maximumOffsetBytes := binary.PutUvarint(encoded[:], uint64(count))
			want := len(raw) + postingJournalStaleReserve + maximumOffsetBytes - 1
			for _, progress := range journalProgressCases(count) {
				t.Run(progress.name, func(t *testing.T) {
					record := postingJournalRecord{
						Revisions: []postingJournalEntry{journalProgressEntry(revision, progress)},
					}
					got, err := journal.recordCharge(record)
					if err != nil || got != want {
						t.Fatalf("progress charge = %d, %v; want %d", got, err, want)
					}
				})
			}
		})
	}
}

func TestPostingJournalProgressAtExactByteLimits(t *testing.T) {
	revision := journalRevisionWithPostings(128)
	baseline, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, baseline, revision, true)
	want, err := baseline.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []string{"global", "owner"} {
		t.Run(budget, func(t *testing.T) {
			limits := journalProgressLimits(budget, want.Bytes)
			for _, progress := range journalProgressCases(len(revision.Postings)) {
				t.Run(progress.name, func(t *testing.T) {
					journal, engine := newJournalTest(t, limits)
					appendJournalTest(t, journal, revision, true)
					record := postingJournalRecord{
						Revisions: []postingJournalEntry{journalProgressEntry(revision, progress)},
					}
					writeJournalProgressTest(t, journal, revision.Identity.Owner, record)
					assertJournalProgressReopen(t, engine, limits, want, revision)
				})
			}
			t.Run("one-byte-short", func(t *testing.T) {
				assertJournalProgressRefusal(t, limits, budget, revision)
			})
		})
	}
}

func journalProgressLimits(budget string, bytes int) postingJournalLimits {
	limits := journalLimitsForTest()
	if budget == "global" {
		limits.bytes = bytes
	} else {
		limits.recordBytes = bytes
	}
	return limits
}

func writeJournalProgressTest(
	t *testing.T,
	journal *PostingJournal,
	owner yagomodel.Hash,
	record postingJournalRecord,
) {
	t.Helper()
	if err := journal.vault.Update(context.Background(), func(tx *vault.Txn) error {
		return journal.records.Put(tx, vault.Key(owner), postingJournalDecoded{record: record})
	}); err != nil {
		t.Fatal(err)
	}
}

func assertJournalProgressReopen(
	t *testing.T,
	engine *journalTestEngine,
	limits postingJournalLimits,
	want PostingJournalStatus,
	revisions ...PostingJournalRevision,
) {
	t.Helper()
	reopened := openJournalTest(t, engine, limits)
	got, err := reopened.Status()
	if err != nil || got != want {
		t.Fatalf("progress accounting = %+v, %v; want %+v", got, err, want)
	}
	for _, revision := range revisions {
		appendJournalTest(t, reopened, revision, false)
	}
}

func assertJournalProgressRefusal(
	t *testing.T,
	limits postingJournalLimits,
	budget string,
	revision PostingJournalRevision,
) {
	t.Helper()
	wantError := ErrPostingJournalFull
	if budget == "global" {
		limits.bytes--
	} else {
		limits.recordBytes--
		wantError = ErrPostingJournalIneligible
	}
	journal, _ := newJournalTest(t, limits)
	inserted, err := journal.Append(context.Background(), revision)
	if inserted || !errors.Is(err, wantError) {
		t.Fatalf("admission one byte short = %t, %v; want %v", inserted, err, wantError)
	}
	got, err := journal.Status()
	if err != nil || got != (PostingJournalStatus{}) {
		t.Fatalf("refusal changed accounting = %+v, %v", got, err)
	}
}

func TestPostingJournalMultiRevisionProgressAtByteLimits(t *testing.T) {
	first := journalRevisionWithPostings(128)
	second := journalRevisionWithPostings(128)
	second.Identity.Source = [32]byte{2}
	baseline, _ := newJournalTest(t, journalLimitsForTest())
	appendJournalTest(t, baseline, first, true)
	appendJournalTest(t, baseline, second, true)
	want, err := baseline.Status()
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []string{"global", "owner"} {
		t.Run(budget, func(t *testing.T) {
			limits := journalProgressLimits(budget, want.Bytes)
			journal, engine := newJournalTest(t, limits)
			appendJournalTest(t, journal, first, true)
			appendJournalTest(t, journal, second, true)
			states := [][2]journalProgressCase{
				{{name: "applying", phase: postingJournalApplying, offset: 128}, {name: "pending"}},
				{
					{name: "completed", phase: postingJournalCompleted, offset: 128},
					{name: "stale", phase: postingJournalStalePrepared, stale: 128},
				},
				{
					{name: "completed", phase: postingJournalCompleted, offset: 128},
					{name: "applying-127", phase: postingJournalApplying, offset: 127},
				},
				{
					{name: "completed", phase: postingJournalCompleted, offset: 128},
					{name: "applying-128", phase: postingJournalApplying, offset: 128},
				},
				{
					{name: "completed", phase: postingJournalCompleted, offset: 128},
					{name: "completed", phase: postingJournalCompleted, offset: 128},
				},
			}
			for _, state := range states {
				t.Run(state[0].name+"-"+state[1].name, func(t *testing.T) {
					record := postingJournalRecord{Revisions: []postingJournalEntry{
						journalProgressEntry(
							first,
							state[0],
						),
						journalProgressEntry(second, state[1]),
					}}
					writeJournalProgressTest(t, journal, first.Identity.Owner, record)
					assertJournalProgressReopen(t, engine, limits, want, first, second)
				})
			}
			third := journalRevision(3, first.Identity.Owner, 2, "c")
			if inserted, err := journal.Append(
				context.Background(),
				third,
			); inserted ||
				!errors.Is(err, ErrPostingJournalFull) {
				t.Fatalf("append at exact %s limit = %t, %v", budget, inserted, err)
			}
			if budget == "owner" {
				otherOwner := journalRevision(4, "CCCCCCCCCCCC", 2, "d")
				appendJournalTest(t, journal, otherOwner, true)
			}
		})
	}
}

func TestPostingJournalReopenRejectsInvalidOrExcessRecords(t *testing.T) {
	t.Run("corrupt", func(t *testing.T) {
		journal, engine := newJournalTest(t, journalLimitsForTest())
		revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
		appendJournalTest(t, journal, revision, true)
		engine.buckets[postingJournalBucket][revision.Identity.Owner.String()] = []byte{255}
		v, err := vault.New(engine)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := openPostingJournal(
			context.Background(),
			v,
			journalLimitsForTest(),
		); err == nil {
			t.Fatal("opened corrupt record")
		}
	})
	t.Run("budget", func(t *testing.T) {
		limits := journalLimitsForTest()
		journal, engine := newJournalTest(t, limits)
		appendJournalTest(t, journal, journalRevision(1, "AAAAAAAAAAAA", 1, "a"), true)
		appendJournalTest(t, journal, journalRevision(2, "CCCCCCCCCCCC", 2, "a"), true)
		limits.revisions = 1
		v, err := vault.New(engine)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := openPostingJournal(context.Background(), v, limits); err == nil {
			t.Fatal("opened records over revision budget")
		}
	})
}

func TestPostingJournalDuplicatePayloadIgnoresNilSliceRepresentation(t *testing.T) {
	journal, _ := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Postings = []yagomodel.RWIPosting{}
	appendJournalTest(t, journal, revision, true)
	appendJournalTest(t, journal, revision, false)
	revision.Postings = nil
	appendJournalTest(t, journal, revision, false)
}

func TestPostingJournalFallbackBoundaryIgnoresOccupiedOwner(t *testing.T) {
	limits := journalLimitsForTest()
	journal, _ := newJournalTest(t, limits)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, first, true)
	next := journalRevision(1, "AAAAAAAAAAAA", 2, "b")
	next.Identity.ObservationID = string(make([]byte, limits.identityBytes+1))
	if _, err := journal.Append(
		context.Background(),
		next,
	); !errors.Is(
		err,
		ErrPostingJournalIneligible,
	) {
		t.Fatalf("long identity is not ineligible: %v", err)
	}
	usage, err := journal.Status()
	if err != nil || usage.Revisions != 1 {
		t.Fatalf("fallback eligibility changed journal: %+v, %v", usage, err)
	}
}

func TestPostingJournalRoundTripAtYearOneWithNonUTCZone(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Identity.ObservedAt = time.Date(1, 1, 1, 0, 0, 0, 0, time.FixedZone("east", 3600))
	if _, err := journal.Append(
		context.Background(),
		revision,
	); !errors.Is(
		err,
		ErrPostingJournalMalformed,
	) {
		t.Fatalf("out-of-range UTC observation = %v", err)
	}
	revision.Identity.ObservedAt = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	appendJournalTest(t, journal, revision, true)
	reopened := openJournalTest(t, engine, journalLimitsForTest())
	appendJournalTest(t, reopened, revision, false)
}

func TestPostingJournalZeroObservationRoundTripAndDuplicate(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	revision.Identity.ObservedAt = time.Time{}
	appendJournalTest(t, journal, revision, true)
	reopened := openJournalTest(t, engine, journalLimitsForTest())
	found, err := reopened.Lookup(context.Background(), revision.Identity, revision.Fingerprint)
	if err != nil || !found {
		t.Fatalf("zero observation lookup = %t, %v", found, err)
	}
	appendJournalTest(t, reopened, revision, false)
}

func TestPostingJournalAppendCombinedRecordLimit(t *testing.T) {
	limits := journalLimitsForTest()
	journal, _ := newJournalTest(t, limits)
	first := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	first.Postings[0].Properties["large"] = string(make([]byte, limits.recordBytes/2))
	second := journalRevision(1, first.Identity.Owner, 2, "b")
	second.Postings[0].Properties["large"] = string(make([]byte, limits.recordBytes/2))
	appendJournalTest(t, journal, first, true)
	before := journalStatusTest(t, journal)
	if err := journal.Eligible(second); err != nil {
		t.Fatalf("single revision eligibility = %v", err)
	}
	inserted, err := journal.Append(t.Context(), second)
	if inserted || !errors.Is(err, ErrPostingJournalFull) ||
		errors.Is(err, ErrPostingJournalIneligible) ||
		journalStatusTest(t, journal) != before {
		t.Fatalf("combined record limit = %t, %v", inserted, err)
	}
	other := journalRevision(2, "CCCCCCCCCCCC", 2, "b")
	other.Postings[0].Properties["large"] = second.Postings[0].Properties["large"]
	appendJournalTest(t, journal, other, true)
}

func TestPostingJournalOpenRejectsStorageFailures(t *testing.T) {
	for _, failure := range []string{"none", "provision", "page", "key"} {
		t.Run(failure, func(t *testing.T) {
			assertPostingJournalOpenFailure(t, failure)
		})
	}
}

func assertPostingJournalOpenFailure(t *testing.T, failure string) {
	t.Helper()
	engine := &journalTestEngine{scriptedEngine: newScriptedEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	switch failure {
	case "provision":
		engine.provisionErrors[postingJournalBucket] = errJournalInjected
	case "page":
		engine.scanErrors[postingJournalBucket] = errJournalInjected
	case "key":
		engine.buckets[postingJournalBucket] = map[string][]byte{"bad": {1}}
	}
	journal, err := openPostingJournal(t.Context(), storage, journalLimitsForTest())
	if failure == "none" {
		if err != nil || journal == nil {
			t.Fatalf("open empty journal = %v", err)
		}
		return
	}
	want := errJournalInjected
	if failure == "key" {
		want = vault.ErrCorruptValue
	}
	if journal != nil || !errors.Is(err, want) {
		t.Fatalf("open with %s failure = %v", failure, err)
	}
}

type journalDisappearingReadEngine struct {
	*journalTestEngine
	viewsUntilMissing int
}

func (e *journalDisappearingReadEngine) View(
	ctx context.Context,
	fn func(vault.EngineTxn) error,
) error {
	if e.viewsUntilMissing > 0 {
		e.viewsUntilMissing--
		if e.viewsUntilMissing == 0 {
			return e.journalTestEngine.View(ctx, func(tx vault.EngineTxn) error {
				return fn(journalDisappearingReadTxn{EngineTxn: tx})
			})
		}
	}
	return e.journalTestEngine.View(ctx, fn)
}

type journalDisappearingReadTxn struct{ vault.EngineTxn }

func (tx journalDisappearingReadTxn) Bucket(name vault.Name) vault.EngineBucket {
	bucket := tx.EngineTxn.Bucket(name)
	if name == postingJournalBucket {
		return journalDisappearingReadBucket{EngineBucket: bucket}
	}
	return bucket
}

type journalDisappearingReadBucket struct{ vault.EngineBucket }

func (journalDisappearingReadBucket) Get(vault.Key) []byte { return nil }

func TestPostingJournalReopenRejectsDisappearingRecord(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing-%t", missing), func(t *testing.T) {
			assertPostingJournalReopenRecord(t, missing)
		})
	}
}

func assertPostingJournalReopenRecord(t *testing.T, missing bool) {
	t.Helper()
	engine := &journalDisappearingReadEngine{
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
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	before := journalStatusTest(t, journal)
	if missing {
		engine.viewsUntilMissing = 2
	}
	storage, err = vault.New(engine)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := openPostingJournal(t.Context(), storage, journalLimitsForTest())
	if missing {
		if reopened != nil || !errors.Is(err, vault.ErrCorruptValue) {
			t.Fatalf("disappearing record reopen = %v", err)
		}
		return
	}
	if err != nil || journalStatusTest(t, reopened) != before {
		t.Fatalf("present record reopen = %v", err)
	}
}

func TestPostingJournalLookupIdentityAndStoredOwner(t *testing.T) {
	journal, engine := newJournalTest(t, journalLimitsForTest())
	revision := journalRevision(1, "AAAAAAAAAAAA", 1, "a")
	appendJournalTest(t, journal, revision, true)
	before := journalStatusTest(t, journal)
	other := revision.Identity
	other.ObservationID = "other"
	if found, err := journal.Lookup(t.Context(), other, revision.Fingerprint); found || err != nil {
		t.Fatalf("missing identity = %t, %v", found, err)
	}
	invalid := revision.Identity
	invalid.Owner = "bad"
	if found, err := journal.Lookup(t.Context(), invalid, revision.Fingerprint); found ||
		!errors.Is(err, ErrPostingJournalMalformed) {
		t.Fatalf("invalid identity = %t, %v", found, err)
	}
	if found, err := journal.Lookup(
		t.Context(),
		revision.Identity,
		revision.Fingerprint,
	); !found ||
		err != nil {
		t.Fatalf("valid identity = %t, %v", found, err)
	}
	wrong := journalRevision(2, "CCCCCCCCCCCC", 2, "b")
	raw, err := (postingJournalCodec{limits: journal.limits}).Encode(
		postingJournalRecord{Revisions: []postingJournalEntry{{Revision: wrong}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	engine.buckets[postingJournalBucket][revision.Identity.Owner.String()] = raw
	found, err := journal.Lookup(t.Context(), revision.Identity, revision.Fingerprint)
	after, statusErr := journal.Status()
	if found || !errors.Is(err, ErrPostingJournalFault) || !errors.Is(err, vault.ErrCorruptValue) ||
		after != before || !errors.Is(statusErr, ErrPostingJournalFault) ||
		!bytes.Equal(engine.buckets[postingJournalBucket][revision.Identity.Owner.String()], raw) {
		t.Fatalf("wrong stored owner = %t, %v; status %+v, %v", found, err, after, statusErr)
	}
}

func TestPostingJournalConcurrentAppendAccounting(t *testing.T) {
	limits := journalLimitsForTest()
	limits.revisions = 32
	journal, engine := newJournalTest(t, limits)
	var workers sync.WaitGroup
	failures := make(chan error, 20)
	for index := range 20 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			revision := journalRevision(
				byte(index+1),
				"AAAAAAAAAAAA",
				1,
				fmt.Sprintf("id-%02d", index),
			)
			inserted, err := journal.Append(context.Background(), revision)
			if err != nil || !inserted {
				failures <- fmt.Errorf("append %d: %t, %w", index, inserted, err)
			}
		}()
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	usage, err := journal.Status()
	if err != nil || usage.Revisions != 20 {
		t.Fatalf("concurrent usage = %+v, %v", usage, err)
	}
	reopened := openJournalTest(t, engine, limits)
	recovered, err := reopened.Status()
	if err != nil || recovered != usage {
		t.Fatalf("concurrent recovery = %+v, %v; want %+v", recovered, err, usage)
	}
}
