package rwi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/httpguard"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
	"github.com/D4rk4/yago/yagonode/internal/vault"
	"github.com/D4rk4/yago/yagoproto"
)

type scriptedEngine struct {
	transactions    sync.RWMutex
	buckets         map[vault.Name]map[string][]byte
	provisionErrors map[vault.Name]error
	putErrors       map[vault.Name]error
	putFailures     map[vault.Name]*scriptedMutationFailure
	deleteErrors    map[vault.Name]error
	deleteFailures  map[vault.Name]*scriptedMutationFailure
	readErrors      map[vault.Name]error
	scanErrors      map[vault.Name]error
}

func newScriptedEngine() *scriptedEngine {
	return &scriptedEngine{
		buckets:         map[vault.Name]map[string][]byte{},
		provisionErrors: map[vault.Name]error{},
		putErrors:       map[vault.Name]error{},
		putFailures:     map[vault.Name]*scriptedMutationFailure{},
		deleteErrors:    map[vault.Name]error{},
		deleteFailures:  map[vault.Name]*scriptedMutationFailure{},
		readErrors:      map[vault.Name]error{},
		scanErrors:      map[vault.Name]error{},
	}
}

func (e *scriptedEngine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context: %w", err)
	}
	e.transactions.Lock()
	defer e.transactions.Unlock()
	return fn(scriptedTxn{engine: e, writable: true})
}

func (e *scriptedEngine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context: %w", err)
	}
	e.transactions.RLock()
	defer e.transactions.RUnlock()
	return fn(scriptedTxn{engine: e})
}

func (e *scriptedEngine) Provision(name vault.Name) error {
	e.transactions.Lock()
	defer e.transactions.Unlock()
	if err := e.provisionErrors[name]; err != nil {
		return err
	}
	if e.buckets[name] == nil {
		e.buckets[name] = map[string][]byte{}
	}
	return nil
}

func (e *scriptedEngine) UsedBytes(context.Context) (int64, error) { return 0, nil }
func (e *scriptedEngine) QuotaBytes() int64                        { return 0 }
func (e *scriptedEngine) Close() error                             { return nil }

type scriptedTxn struct {
	engine   *scriptedEngine
	writable bool
}

func (t scriptedTxn) Bucket(name vault.Name) vault.EngineBucket {
	return scriptedBucket{engine: t.engine, name: name}
}

func (t scriptedTxn) Writable() bool { return t.writable }

type scriptedBucket struct {
	engine *scriptedEngine
	name   vault.Name
}

func (b scriptedBucket) Get(key vault.Key) []byte {
	raw, _, _ := b.readValue(key)
	return raw
}

func (b scriptedBucket) ReadValue(key vault.Key) ([]byte, bool, error) {
	return b.readValue(key)
}

func (b scriptedBucket) readValue(key vault.Key) ([]byte, bool, error) {
	if err := b.engine.readErrors[b.name]; err != nil {
		return nil, false, err
	}
	raw := b.engine.buckets[b.name][string(key)]
	if raw == nil {
		return nil, false, nil
	}
	return append([]byte(nil), raw...), true, nil
}

func (b scriptedBucket) Put(key vault.Key, raw []byte) error {
	if err := b.engine.putErrors[b.name]; err != nil {
		return err
	}
	if failure := b.engine.putFailures[b.name]; failure != nil {
		if failure.remainingSuccessfulMutations == 0 {
			return failure.err
		}
		failure.remainingSuccessfulMutations--
	}
	b.engine.buckets[b.name][string(key)] = append([]byte(nil), raw...)
	return nil
}

func (b scriptedBucket) Delete(key vault.Key) error {
	if err := b.engine.deleteErrors[b.name]; err != nil {
		return err
	}
	if failure := b.engine.deleteFailures[b.name]; failure != nil {
		if failure.remainingSuccessfulMutations == 0 {
			return failure.err
		}
		failure.remainingSuccessfulMutations--
	}
	delete(b.engine.buckets[b.name], string(key))
	return nil
}

func (b scriptedBucket) Scan(prefix vault.Key, fn func(vault.Key, []byte) (bool, error)) error {
	if err := b.engine.scanErrors[b.name]; err != nil {
		return err
	}
	keys := make([]string, 0, len(b.engine.buckets[b.name]))
	for key := range b.engine.buckets[b.name] {
		if bytes.HasPrefix([]byte(key), prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		again, err := fn(vault.Key(key), append([]byte(nil), b.engine.buckets[b.name][key]...))
		if err != nil {
			return err
		}
		if !again {
			return nil
		}
	}
	return nil
}

func (b scriptedBucket) ReadPageAfter(
	after vault.Key,
	limit int,
) (vault.BucketPage, error) {
	if err := b.engine.scanErrors[b.name]; err != nil {
		return vault.BucketPage{}, err
	}
	keys := make([]string, 0, len(b.engine.buckets[b.name]))
	for key := range b.engine.buckets[b.name] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	page := vault.BucketPage{Entries: make([]vault.BucketPageEntry, 0, limit)}
	for _, key := range keys {
		if bytes.Compare([]byte(key), after) <= 0 {
			continue
		}
		if len(page.Entries) == limit {
			page.More = true

			break
		}
		page.Entries = append(page.Entries, vault.BucketPageEntry{
			Key: vault.Key(key), Value: append([]byte(nil), b.engine.buckets[b.name][key]...),
		})
	}

	return page, nil
}

type fakeURLDirectory struct {
	err error
}

func (d fakeURLDirectory) RowsByHash(
	context.Context,
	[]yagomodel.Hash,
) ([]yagomodel.URIMetadataRow, error) {
	return nil, nil
}

func (d fakeURLDirectory) MissingURLs(
	_ context.Context,
	hashes []yagomodel.Hash,
) ([]yagomodel.Hash, error) {
	if d.err != nil {
		return nil, d.err
	}
	return hashes, nil
}

func (d fakeURLDirectory) Count(context.Context) (int, error) { return 0, nil }

type failingObserver struct {
	storeErr error
	purgeErr error
}

func (o failingObserver) PostingStored(*vault.Txn, yagomodel.Hash, yagomodel.Hash) error {
	return o.storeErr
}

func (o failingObserver) PostingPurged(*vault.Txn, yagomodel.Hash, yagomodel.Hash) error {
	return o.purgeErr
}

type errAfterContext struct {
	context.Context
	mutex     sync.Mutex
	remaining int
	err       error
}

func (c *errAfterContext) Err() error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.remaining > 0 {
		c.remaining--
		return nil
	}
	return c.err
}

func openScriptedRWI(
	t *testing.T,
	urls urlmeta.URLDirectory,
	observers ...PostingObserver,
) (*vault.Vault, PostingIndex, PostingReceiver, PostingPurger, *scriptedEngine) {
	t.Helper()
	engine := newScriptedEngine()
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	index, receiver, purger, err := Open(
		storage,
		urls,
		Config{BatchCap: 10, PauseMilliseconds: 5000, AcceptRemoteIndex: true},
		observers...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return storage, index, receiver, purger, engine
}

func corruptLength(t *testing.T, engine *scriptedEngine) {
	t.Helper()
	bucket, ok := engine.buckets[vault.Name("__lengths__")]
	if ok {
		bucket[string(PostingsBucket)] = []byte("bad")
		return
	}
	t.Fatal("length bucket not found")
}

func TestOpenReturnsRegisterError(t *testing.T) {
	if _, _, _, err := Open(nil, fakeURLDirectory{}, Config{}); err == nil {
		t.Fatal("expected register error")
	}

	engine := newScriptedEngine()
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	engine.provisionErrors[OutboundSelectionBucket] = errors.New("provision failed")
	if _, _, _, err := Open(storage, fakeURLDirectory{}, Config{}); err == nil {
		t.Fatal("expected outbound selected register error")
	}
}

func TestPostingCodecDecodeReturnsError(t *testing.T) {
	if _, err := (postingCodec{}).Decode(nil); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestIntakeReturnsCapacityCheckError(t *testing.T) {
	h := openHarness(t, 0, 100)
	if err := h.vault.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := h.rwi.Receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err == nil {
		t.Fatal("expected capacity check error")
	}
}

func TestEmptyIntakeDoesNotAccessClosedVault(t *testing.T) {
	h := openHarness(t, 0, 100)
	if err := h.vault.Close(); err != nil {
		t.Fatal(err)
	}
	receipt, err := h.rwi.Receiver.Receive(t.Context(), nil)
	if err != nil || len(receipt.UnknownURL) != 0 || receipt.Busy || receipt.Pause != 0 {
		t.Fatalf("empty receipt = %+v/%v", receipt, err)
	}
}

func TestIntakeMapsContextErrorBeforeCommitToBusy(t *testing.T) {
	h := openHarness(t, 0, 100)
	ctx := &errAfterContext{
		Context:   context.Background(),
		remaining: 5,
		err:       context.Canceled,
	}

	receipt, err := h.rwi.Receiver.Receive(
		ctx,
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Busy || receipt.Pause != 5000 {
		t.Fatalf("receipt = %+v, want busy pause 5000", receipt)
	}
}

func TestIntakeMapsCanceledCapacityCheckToBusy(t *testing.T) {
	h := openHarness(t, 1, 100)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	receipt, err := h.rwi.Receiver.Receive(
		ctx,
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Busy || receipt.Pause != 5000 {
		t.Fatalf("receipt = %+v, want busy pause 5000", receipt)
	}
}

func TestIntakeReturnsBadPostingError(t *testing.T) {
	h := openHarness(t, 0, 100)
	_, err := h.rwi.Receiver.Receive(t.Context(), []yagomodel.RWIPosting{
		{WordHash: yagomodel.WordHash("w1"), Properties: map[string]string{}},
	})
	if err == nil {
		t.Fatal("expected bad posting error")
	}
}

func TestIntakeMapsVaultCapacityDuringStore(t *testing.T) {
	_, _, receiver, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	engine.putErrors[PostingsBucket] = vault.ErrAtCapacity

	receipt, err := receiver.Receive(t.Context(), []yagomodel.RWIPosting{posting("w1", "u1")})
	if err != nil {
		t.Fatal(err)
	}
	if !receipt.Busy || receipt.Pause != 5000 {
		t.Fatalf("receipt = %+v, want busy pause 5000", receipt)
	}
}

func TestIntakeReturnsStoreAndObserverErrors(t *testing.T) {
	_, _, receiver, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	engine.putErrors[PostingsBucket] = errors.New("put failed")
	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err == nil {
		t.Fatal("expected store error")
	}

	_, _, receiver, _, _ = openScriptedRWI(
		t,
		fakeURLDirectory{},
		failingObserver{storeErr: errors.New("observer failed")},
	)
	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err == nil {
		t.Fatal("expected observer error")
	}
}

func TestIntakeReturnsMissingURLError(t *testing.T) {
	_, _, receiver, _, _ := openScriptedRWI(t, fakeURLDirectory{err: errors.New("missing failed")})

	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err == nil {
		t.Fatal("expected missing URL error")
	}
}

func TestIntakeKeepsPostCommitContextError(t *testing.T) {
	_, _, receiver, _, _ := openScriptedRWI(
		t,
		fakeURLDirectory{err: context.DeadlineExceeded},
	)

	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline after commit", err)
	}
}

func TestPurgePostingReturnsDeleteAndObserverErrors(t *testing.T) {
	storage, _, receiver, purger, engine := openScriptedRWI(t, fakeURLDirectory{})
	entry := posting("w1", "u1")
	if _, err := receiver.Receive(t.Context(), []yagomodel.RWIPosting{entry}); err != nil {
		t.Fatal(err)
	}
	engine.deleteErrors[PostingsBucket] = errors.New("delete failed")
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		_, err := purger.PurgePosting(tx, yagomodel.WordHash("w1"), referencedHash(t, entry))
		if err != nil {
			return fmt.Errorf("purge posting: %w", err)
		}

		return nil
	}); err == nil {
		t.Fatal("expected delete error")
	}

	storage, _, receiver, purger, _ = openScriptedRWI(
		t,
		fakeURLDirectory{},
		failingObserver{purgeErr: errors.New("observer failed")},
	)
	if _, err := receiver.Receive(t.Context(), []yagomodel.RWIPosting{entry}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		_, err := purger.PurgePosting(tx, yagomodel.WordHash("w1"), referencedHash(t, entry))
		if err != nil {
			return fmt.Errorf("purge posting: %w", err)
		}

		return nil
	}); err == nil {
		t.Fatal("expected observer error")
	}
}

func TestPurgePostingReportsAbsentPosting(t *testing.T) {
	storage, _, _, purger, _ := openScriptedRWI(t, fakeURLDirectory{})
	var deleted bool
	if err := storage.Update(t.Context(), func(tx *vault.Txn) error {
		var err error
		deleted, err = purger.PurgePosting(tx, yagomodel.WordHash("w1"), yagomodel.WordHash("u1"))
		if err != nil {
			return fmt.Errorf("purge posting: %w", err)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if deleted {
		t.Fatal("deleted = true, want false for absent posting")
	}
}

func TestScanWordReturnsContextVisitorAndStorageErrors(t *testing.T) {
	h := openHarness(t, 0, 100)
	if _, err := h.rwi.Receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err != nil {
		t.Fatal(err)
	}
	ctx := &errAfterContext{Context: context.Background(), remaining: 2, err: context.Canceled}
	if err := h.rwi.Index.ScanWord(
		ctx,
		yagomodel.WordHash("w1"),
		func(yagomodel.RWIPosting) (bool, error) {
			return true, nil
		},
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatalf("ScanWord error = %v, want context.Canceled", err)
	}
	if err := h.rwi.Index.ScanWord(
		t.Context(),
		yagomodel.WordHash("w1"),
		func(yagomodel.RWIPosting) (bool, error) {
			return false, errors.New("visitor failed")
		},
	); err == nil {
		t.Fatal("expected visitor error")
	}

	_, index, receiver, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err != nil {
		t.Fatal(err)
	}
	engine.scanErrors[PostingsBucket] = errors.New("scan failed")
	if err := index.ScanWord(
		t.Context(),
		yagomodel.WordHash("w1"),
		func(yagomodel.RWIPosting) (bool, error) {
			return true, nil
		},
	); err == nil {
		t.Fatal("expected scan error")
	}
}

func TestRWICountReturnsLengthError(t *testing.T) {
	_, index, receiver, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	if _, err := receiver.Receive(
		t.Context(),
		[]yagomodel.RWIPosting{posting("w1", "u1")},
	); err != nil {
		t.Fatal(err)
	}
	corruptLength(t, engine)

	if _, err := index.RWICount(t.Context()); err == nil {
		t.Fatal("expected length error")
	}
}

type failingPostingReceiver struct{}

func (failingPostingReceiver) Receive(context.Context, []yagomodel.RWIPosting) (Receipt, error) {
	return Receipt{}, errors.New("receive failed")
}

func TestTransferRWIReportsReceiveError(t *testing.T) {
	_, err := (transferRWIEndpoint{
		identity: localIdentity(),
		intake:   failingPostingReceiver{},
		senders:  acceptingSenderDirectory{},
		accept:   true,
	}).Serve(t.Context(), yagoproto.TransferRWIRequest{
		NetworkName: "freeworld",
		YouAre:      localIdentity().Hash,
		WordCount:   1,
		EntryCount:  1,
		Indexes:     []yagomodel.RWIPosting{posting("w1", "u1")},
	})
	if err == nil {
		t.Fatal("expected receive error")
	}
}

type rwiWireStatus struct{}

func (rwiWireStatus) Version(context.Context) string { return "1.940" }
func (rwiWireStatus) Uptime(context.Context) int     { return 42 }

func TestMountTransferRWIServesRoute(t *testing.T) {
	mux := http.NewServeMux()
	MountTransferRWI(TransferRWIRoute{
		Router: httpguard.NewWireRouter(mux, httpguard.WireGate{
			Guard:   httpguard.NewRequestGuard(4096, time.Second),
			Respond: httpguard.NewWireResponder(rwiWireStatus{}),
			Address: httpguard.NewClientAddressResolver(nil),
		}),
		Identity: localIdentity(),
		Receiver: fakePostingReceiver{},
		Senders:  acceptingSenderDirectory{},
		Config:   Config{BatchCap: 10, PauseMilliseconds: 5000, AcceptRemoteIndex: true},
	})
	req := yagoproto.TransferRWIRequest{
		NetworkName: "freeworld",
		YouAre:      localIdentity().Hash,
		Iam:         yagomodel.WordHash("sender"),
		Indexes:     []yagomodel.RWIPosting{posting("w1", "u1")},
	}
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		yagoproto.PathTransferRWI+"?"+req.Form().Encode(),
		nil,
	)
	mux.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestMountTransferRWIMapsUncommittedDeadlineToBusy(t *testing.T) {
	_, index, receiver, _, engine := openScriptedRWI(t, fakeURLDirectory{})
	engine.putErrors[PostingsBucket] = context.DeadlineExceeded
	mux := http.NewServeMux()
	MountTransferRWI(TransferRWIRoute{
		Router: httpguard.NewWireRouter(mux, httpguard.WireGate{
			Guard:   httpguard.NewRequestGuard(4096, time.Second),
			Respond: httpguard.NewWireResponder(rwiWireStatus{}),
			Address: httpguard.NewClientAddressResolver(nil),
		}),
		Identity: localIdentity(),
		Receiver: receiver,
		Senders:  acceptingSenderDirectory{},
		Config:   Config{BatchCap: 10, PauseMilliseconds: 5000, AcceptRemoteIndex: true},
	})
	req := yagoproto.TransferRWIRequest{
		NetworkName: "freeworld",
		YouAre:      localIdentity().Hash,
		Iam:         yagomodel.WordHash("sender"),
		WordCount:   1,
		EntryCount:  1,
		Indexes:     []yagomodel.RWIPosting{posting("w1", "u1")},
	}
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		yagoproto.PathTransferRWI+"?"+req.Form().Encode(),
		nil,
	)
	mux.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	message, err := yagomodel.ParseMessage(rec.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	response, err := yagoproto.ParseTransferRWIResponse(message)
	if err != nil {
		t.Fatal(err)
	}
	if response.Result != yagoproto.ResultBusy || response.Pause != 5000 {
		t.Fatalf("response = %+v, want busy pause 5000", response)
	}
	count, err := index.RWICount(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("RWI count = %d, want no committed posting", count)
	}
}

type fakePostingReceiver struct{}

func (fakePostingReceiver) Receive(context.Context, []yagomodel.RWIPosting) (Receipt, error) {
	return Receipt{}, nil
}

func TestDecodeStoredPostingRejectsPropertyFormError(t *testing.T) {
	if _, err := decodeStoredPosting("ABCDEFGHIJKL", []byte("not a posting")); err == nil {
		t.Fatal("expected property form parse error")
	}
}

func TestDecodeStoredPostingColumnEdgeErrors(t *testing.T) {
	if _, err := decodeStoredPostingColumn(
		bytes.NewReader(nil),
		yagomodel.ColLanguage,
	); err == nil {
		t.Fatal("expected language length error")
	}
	if _, err := decodeStoredPostingColumn(
		bytes.NewReader([]byte{1}),
		yagomodel.ColFlags,
	); err == nil {
		t.Fatal("expected flags length error")
	}
	if _, err := decodeStoredPostingColumn(
		bytes.NewReader(nil),
		yagomodel.ColHitCount,
	); err == nil {
		t.Fatal("expected cardinal error")
	}
}

func TestDecodeStoredPostingExtrasEdgeErrors(t *testing.T) {
	if err := decodeStoredPostingExtras(bytes.NewReader(nil), map[string]string{}); err == nil {
		t.Fatal("expected extras count error")
	}
	if err := decodeStoredPostingExtras(
		bytes.NewReader([]byte{2}),
		map[string]string{},
	); err == nil {
		t.Fatal("expected extras count overflow")
	}
	if err := decodeStoredPostingExtras(
		bytes.NewReader([]byte{1, 2}),
		map[string]string{},
	); err == nil {
		t.Fatal("expected extras key error")
	}
	var data bytes.Buffer
	data.WriteByte(1)
	writeLengthPrefixed(&data, []byte("key"))
	if err := decodeStoredPostingExtras(
		bytes.NewReader(data.Bytes()),
		map[string]string{},
	); err == nil {
		t.Fatal("expected extras value error")
	}
}

func TestDecodeStoredPostingRejectsColumnError(t *testing.T) {
	var data bytes.Buffer
	data.WriteByte(storedPostingFormatV1)
	var mask [4]byte
	binary.LittleEndian.PutUint32(mask[:], 1<<uint(storedPostingColumnIndex[yagomodel.ColLanguage]))
	data.Write(mask[:])
	data.WriteByte(2)

	if _, err := decodeStoredPosting("ABCDEFGHIJKL", data.Bytes()); err == nil {
		t.Fatal("expected column decode error")
	}
}
