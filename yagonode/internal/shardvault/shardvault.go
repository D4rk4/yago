// Package shardvault is the sharded, compressed bbolt implementation of the
// vault Engine (ADR-0025). Records route to one of N independent bbolt files
// by a hash of bucket and key, each shard living at vault/aa/bb/cc/aabbcc.vlt;
// values compress with zstd at the fastest level. Each shard is its own
// failure domain: losing one file loses 1/N of the keyspace, never the store.
// Cross-shard atomicity is not provided: an Update commits each touched shard
// independently, so recovery-sensitive callers stage durable intent before
// destructive writes.
package shardvault

import (
	"bytes"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/readpriority"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	minShards = 8
	maxShards = 1024
)

// shardBytesTarget is the per-shard live-byte target that drives automatic
// growth: the pool splits while the mean shard load exceeds it (ADR-0037). It is
// a var so a test can lower it to force growth without writing gigabytes.
var shardBytesTarget = int64(7) << 30

var newVault = vault.New

// commitTx and closeDB are seams so tests can exercise commit and close
// failures.
var (
	commitTx = (*bolt.Tx).Commit
	closeDB  = (*bolt.DB).Close
	openBolt = bolt.Open
	syncDB   = (*bolt.DB).Sync
)

// Open opens (or creates) the sharded vault rooted at dir with the given
// quota. The shard count derives from the quota and is recorded in the layout
// manifest on first open; later opens reuse the recorded count.
func Open(dir string, quotaBytes int64, opts ...Option) (*vault.Vault, error) {
	shardEngine, err := openEngine(dir, quotaBytes, opts...)
	if err != nil {
		return nil, err
	}

	return vaultOverEngine(shardEngine)
}

func vaultOverEngine(shardEngine *engine) (*vault.Vault, error) {
	vaulted, err := newVault(shardEngine)
	if err != nil {
		closeShards(shardEngine.shards)

		return nil, fmt.Errorf("initialize sharded storage: %w", err)
	}
	shardEngine.startWordFilterMaintenance()

	return vaulted, nil
}

// openEngine opens the shard files behind the manifest-recorded layout.
func openEngine(dir string, quotaBytes int64, opts ...Option) (*engine, error) {
	return openEngineWithStartupProgress(
		dir,
		quotaBytes,
		startupProgress{logger: slog.New(slog.DiscardHandler), clock: time.Now},
		opts...,
	)
}

func openEngineWithStartupProgress(
	dir string,
	quotaBytes int64,
	progress startupProgress,
	opts ...Option,
) (*engine, error) {
	// New vaults start at the concurrency floor and grow with the data (ADR-0037);
	// the quota no longer sizes the layout.
	manifest, err := loadOrCreateManifest(dir, minShards)
	if err != nil {
		return nil, err
	}
	count := manifest.shardCount()
	shards := make([]*bolt.DB, count)
	for i := range shards {
		path := shardPath(dir, i)
		started := progress.shardOpening(i, count, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			closeShards(shards)

			return nil, fmt.Errorf("create shard directory: %w", err)
		}
		db, err := openOrQuarantineShard(path, i)
		if err != nil {
			closeShards(shards)

			return nil, err
		}
		shards[i] = db
		progress.shardOpened(started, i, count, path)
	}

	e := &engine{
		shards:               shards,
		dir:                  dir,
		level:                manifest.Level,
		split:                manifest.Split,
		maintenanceAdmission: make(chan struct{}, 1),
		// Sized to the cap so a split never grows it: a []sync.Mutex cannot be
		// appended without copying locks. Indices past the live count stay unused
		// until the pool grows into them (ADR-0037).
		shardLocks: make([]sync.Mutex, maxShards),
	}
	e.quotaBytes.Store(quotaBytes)
	for _, opt := range opts {
		opt(e)
	}
	if err := e.recoverRootRecordsLocked(context.Background(), progress.logger); err != nil {
		closeShards(shards)

		return nil, fmt.Errorf("recover vault root records: %w", err)
	}
	if err := e.installConservativeWordFilters(progress); err != nil {
		closeShards(shards)
		return nil, fmt.Errorf("restore vault word filters: %w", err)
	}

	return e, nil
}

func openTimeoutOptions() *bolt.Options {
	return &bolt.Options{
		Timeout:        5 * time.Second,
		NoFreelistSync: true,
		FreelistType:   bolt.FreelistMapType,
	}
}

// shardPath is the three-level fanout location of one shard file.
func shardPath(dir string, shard int) string {
	id := fmt.Sprintf("%06x", shard)

	return filepath.Join(dir, id[0:2], id[2:4], id[4:6], id+".vlt")
}

func closeShards(shards []*bolt.DB) {
	for _, db := range shards {
		if db != nil {
			_ = db.Close()
		}
	}
}

type engine struct {
	shards []*bolt.DB
	dir    string
	// quotaBytes is the live disk-budget ceiling. It is atomic so the admin
	// console can raise or lower it without a restart (ADR-0037 D): AtCapacity
	// and the eviction sweep read it each cycle.
	quotaBytes atomic.Int64
	// level and split are the linear-hashing state (ADR-0037): the pool holds
	// 2^level + split shards and route reads them to place a record. They change
	// only under the exclusive globalGate (a split), so a gate-holding reader
	// always sees a consistent pair.
	level                int
	split                int
	shardLocks           []sync.Mutex
	globalGate           sync.RWMutex
	shardLeases          shardLeaseSet
	shardFailures        [maxShards]error
	mappingExtensions    shardMappingExtensions
	splitAdmission       sync.Mutex
	maintenanceAdmission chan struct{}
	lifecycle            sync.RWMutex
	writeAdmission       writeAdmission
	contendedWrites      contendedWriteQueue
	// viewsInFlight counts active read transactions so bulk writes can yield
	// the disk to interactive reads (IO-PRIO-01): an Update briefly defers
	// while reads are running, bounded so readers can never starve writers.
	viewsInFlight atomic.Int64
	// readDeferBudget caps how long an Update yields to in-flight reads
	// (IO-PRIO-01 / PERF-PRIO-02); zero selects readpriority.DefaultBudget so an
	// untuned node behaves as before, and a negative budget disables the yield.
	// readDeferNanos accumulates the time yielded — the saturation signal for
	// read-vs-ingest contention, exported through ReadDeferred.
	readDeferBudget atomic.Int64
	readDeferNanos  atomic.Int64
	updateObserver  atomic.Pointer[vaultUpdateObserverHolder]
	// deferFsync records whether the shards run in deferred-fsync mode (bbolt
	// NoSync): commits skip the per-commit disk flush and runDeferredSyncLoop
	// flushes them on a cadence instead (ADR-0038). It is set once at boot,
	// before traffic; the setting is restart-required so NoSync is never flipped
	// under a live writer.
	deferFsync atomic.Bool
	// wordFilters holds one approximate-membership filter per shard over the
	// configured bucket's term-key prefixes (PERF-READ-01, ADR-0039), so a
	// fan-out read skips the shards that provably lack a term.
	wordFilters []*wordFilter
	// wordFilterBucket and wordFilterWidth name the filtered collection and its
	// term-key prefix length, injected by the assembly layer so the engine stays
	// independent of the RWI key layout. An empty bucket disables the filters.
	wordFilterBucket      vault.Name
	wordFilterWidth       int
	wordFilterMaintenance *wordFilterMaintenance
	rootRecordRecovery    *rootRecordRecovery
}

var errShardContended = fmt.Errorf("shard contended: %w", vault.ErrContended)

// route picks the shard for one record under the current linear-hashing state.
func (e *engine) route(bucket vault.Name, key vault.Key) int {
	hash := xxhash.New()
	_, _ = hash.WriteString(string(bucket))
	_, _ = hash.Write(key)

	return e.locate(hash.Sum64())
}

// locate maps a record hash to its shard for the linear-hashing state
// (level, split): buckets below the split pointer have been rehashed under the
// wider mask, the rest still use the level mask. With split == 0 this is exactly
// hash mod 2^level — the pre-ADR-0037 routing — so an unsplit pool is unchanged.
func (e *engine) locate(sum uint64) int {
	return (layoutManifest{Level: e.level, Split: e.split}).locate(sum)
}

func (m layoutManifest) route(bucket vault.Name, key vault.Key) int {
	hash := xxhash.New()
	_, _ = hash.WriteString(string(bucket))
	_, _ = hash.Write(key)
	return m.locate(hash.Sum64())
}

func (m layoutManifest) locate(sum uint64) int {
	wide := sum & (uint64(1)<<(m.Level+1) - 1)
	full := int(wide) //nolint:gosec // wide < 2^(level+1) ≤ 2·maxShards.
	half := full & (1<<m.Level - 1)
	if half >= m.Split {
		return half
	}

	return full
}

func (e *engine) Provision(name vault.Name) error {
	if reservedBucket(name) {
		return &ReservedBucketNameError{Name: name}
	}
	e.lifecycle.RLock()
	defer e.lifecycle.RUnlock()
	e.splitAdmission.Lock()
	defer e.splitAdmission.Unlock()

	for i := range e.shardCount() {
		txn := e.newShardTxn(context.Background(), false, false)
		read, err := txn.shard(i)
		if err != nil {
			txn.release()
			return fmt.Errorf("provision bucket %s on shard %d: %w", name, i, err)
		}
		db := read.DB()
		_ = read.Rollback()
		txn.open[i] = nil
		err = e.updatePublishedShard(i, db, func(tx *bolt.Tx) error {
			if _, createErr := tx.CreateBucketIfNotExists([]byte(name)); createErr != nil {
				return fmt.Errorf("create bucket: %w", createErr)
			}

			return nil
		})
		txn.releaseLocks()
		if err != nil {
			return fmt.Errorf("provision bucket %s on shard %d: %w", name, i, err)
		}
	}

	return nil
}

func (e *engine) Update(ctx context.Context, fn func(vault.EngineTxn) error) error {
	whole := updateObservation{
		observer: e.updateObserver.Load(),
		attempt:  vault.UpdateAttemptComplete,
	}
	finishTotal := whole.measure(vault.UpdatePhaseTotal)
	defer finishTotal()
	initial := whole.withAttempt(vault.UpdateAttemptInitial)
	finishReadYield := initial.measure(vault.UpdatePhaseReadYield)
	e.yieldToReads(ctx)
	finishReadYield()
	concurrent := whole.withAttempt(vault.UpdateAttemptConcurrent)
	finishAdmission := concurrent.measure(vault.UpdatePhaseWriterAdmission)
	if err := e.writeAdmission.enterConcurrent(ctx); err != nil {
		finishAdmission()

		return err
	}
	finishAdmission()
	finishGlobalGate := concurrent.measure(vault.UpdatePhaseGlobalGate)
	if err := acquireGlobalRead(ctx, &e.globalGate); err != nil {
		e.writeAdmission.leaveConcurrent()
		finishGlobalGate()

		return err
	}
	finishGlobalGate()
	err := e.runUpdate(fn, true, concurrent)
	e.globalGate.RUnlock()
	e.writeAdmission.leaveConcurrent()
	if !errors.Is(err, errShardContended) {
		return err
	}

	contended := whole.withAttempt(vault.UpdateAttemptContended)
	finishAdmission = contended.measure(vault.UpdatePhaseWriterAdmission)
	if err := e.writeAdmission.enterContended(ctx); err != nil {
		finishAdmission()

		return err
	}
	finishAdmission()
	defer e.writeAdmission.leaveContended()
	finishGlobalGate = contended.measure(vault.UpdatePhaseGlobalGate)
	if err := acquireGlobalRead(ctx, &e.globalGate); err != nil {
		finishGlobalGate()

		return err
	}
	finishGlobalGate()
	defer e.globalGate.RUnlock()

	return e.runUpdate(fn, false, contended)
}

// runUpdate executes one update attempt; tryLocks selects the fast path that
// takes per-shard locks and aborts on contention.
func (e *engine) runUpdate(
	fn func(vault.EngineTxn) error,
	tryLocks bool,
	observation updateObservation,
) error {
	txn := &shardTxn{
		engine:   e,
		writable: true,
		tryLocks: tryLocks,
		open:     make([]*bolt.Tx, len(e.shards)),
		observe:  observation,
	}
	defer txn.releaseLocks()
	finishTransaction := observation.measure(vault.UpdatePhaseTransaction)
	err := fn(txn)
	finishTransaction()
	if txn.accessErr != nil {
		err = txn.accessErr
	}
	if err != nil {
		txn.rollback()
		var waiting *shardMaintenanceWaitError
		if errors.As(err, &waiting) {
			return waiting
		}
		if errors.Is(err, errShardContended) {
			return errShardContended
		}
		if storageAtCapacityError(err) {
			return vault.ErrAtCapacity
		}

		return err
	}
	finishCommit := observation.measure(vault.UpdatePhaseCommit)
	err = txn.commit()
	finishCommit()
	if err != nil {
		if storageAtCapacityError(err) {
			return vault.ErrAtCapacity
		}

		return fmt.Errorf("update storage: %w", err)
	}

	return nil
}

func (e *engine) View(ctx context.Context, fn func(vault.EngineTxn) error) error {
	if !vault.IsBackgroundRead(ctx) {
		e.viewsInFlight.Add(1)
		defer e.viewsInFlight.Add(-1)
	}
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return err
	}
	defer e.lifecycle.RUnlock()
	if err := acquireGlobalRead(ctx, &e.globalGate); err != nil {
		return err
	}
	e.globalGate.RUnlock()

	txn := e.newShardTxn(ctx, false, false)
	defer txn.releaseLocks()
	defer txn.rollback()
	err := fn(txn)
	if txn.accessErr != nil {
		err = txn.accessErr
	}
	if err != nil {
		return err
	}

	return nil
}

// yieldToReads briefly defers a write while read transactions are in flight, so
// interactive reads (searches, admin pages, session lookups) reach the disk
// ahead of bulk ingest writes and their fsyncs (IO-PRIO-01). The yield is
// bounded by the read-defer budget, so a read-heavy node delays each writer by
// at most that budget and writers cannot starve; a node with no concurrent
// reads pays nothing. The time yielded accumulates for the saturation metric
// (PERF-PRIO-02).
func (e *engine) yieldToReads(ctx context.Context) {
	budget := time.Duration(e.readDeferBudget.Load())
	if budget == 0 {
		budget = readpriority.DefaultBudget
	}
	waited := readpriority.Await(ctx, budget, func() bool {
		return e.viewsInFlight.Load() > 0
	})
	if waited > 0 {
		e.readDeferNanos.Add(int64(waited))
	}
}

// UsedBytes reports the live data held across the shards, excluding bbolt free
// pages, mirroring boltvault. A shard file grows to its high-water mark and
// bbolt never returns freed pages to the OS, so the raw file size overstates
// usage after churn (deletes, recrawl re-ingest, eviction). The quota and the
// eviction sweep that loops on this figure must see the bytes actually in use,
// not the peak file size — otherwise the sweep can never drop below the mark
// and thrashes. Compaction (the periodic maintenance pass) is what returns the
// freed pages to the OS and shrinks the files.
func (e *engine) UsedBytes(ctx context.Context) (int64, error) {
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return 0, err
	}
	defer e.lifecycle.RUnlock()
	e.globalGate.RLock()
	count := len(e.shards)
	e.globalGate.RUnlock()
	var total int64
	for i := range count {
		var live int64
		err := e.withShard(ctx, i, func(db *bolt.DB) error {
			var err error
			live, err = liveBytes(db)
			return err
		})
		if err != nil {
			return 0, fmt.Errorf("measure shard %d: %w", i, err)
		}
		total += live
	}

	return total, nil
}

// liveBytes returns one shard's in-use bytes: the file size minus the free and
// pending free pages the freelist can reuse.
func liveBytes(db *bolt.DB) (int64, error) {
	size, free, err := shardSizeAndFree(db)
	if err != nil {
		return 0, err
	}

	return max(size-free, 0), nil
}

// shardSizeAndFree reads one shard's file size and reclaimable (free + pending
// free) bytes through a read transaction.
func shardSizeAndFree(db *bolt.DB) (size, free int64, err error) {
	if viewErr := db.View(func(tx *bolt.Tx) error {
		stats := db.Stats()
		pageSize := int64(db.Info().PageSize)
		free = int64(stats.FreePageN+stats.PendingPageN) * pageSize
		size = tx.Size()

		return nil
	}); viewErr != nil {
		return 0, 0, fmt.Errorf("read shard stats: %w", viewErr)
	}

	return size, free, nil
}

func (e *engine) QuotaBytes() int64 { return e.quotaBytes.Load() }

// SetQuotaBytes changes the live disk-budget ceiling without reopening the
// vault; the eviction sweep and AtCapacity pick it up on their next cycle
// (ADR-0037 D).
func (e *engine) SetQuotaBytes(quotaBytes int64) { e.quotaBytes.Store(quotaBytes) }

// DeferredFsyncEnabled reports whether the shards defer their fsync (ADR-0038),
// so the maintenance loop knows whether its flush pass has work to do.
func (e *engine) DeferredFsyncEnabled() bool { return e.deferFsync.Load() }

// SetDeferredFsync switches the shards between per-commit fsync (crash-safe on
// any filesystem) and deferred fsync (bbolt NoSync — commits skip the flush and
// SyncShards flushes them on a cadence). It walks every shard once at boot,
// before traffic; the setting is restart-required so NoSync is never flipped
// under a live writer (ADR-0038).
func (e *engine) SetDeferredFsync(enabled bool) {
	e.maintenanceAdmission <- struct{}{}
	defer func() { <-e.maintenanceAdmission }()
	e.lifecycle.RLock()
	defer e.lifecycle.RUnlock()
	for index := range e.shardCount() {
		intent := e.shardLeases.intent(index)
		_ = e.shardLeases.acquireExclusive(context.Background(), index, intent)
		e.globalGate.RLock()
		db := e.shards[index]
		failure := e.shardFailures[index]
		e.globalGate.RUnlock()
		if failure == nil {
			db.NoSync = enabled
		}
		e.shardLeases.releaseExclusive(index, intent)
	}
	e.deferFsync.Store(enabled)
}

// deferredSyncStagger spaces the per-shard flushes in a SyncShards pass so the
// deferred fsyncs spread across the interval instead of landing as one
// synchronized storm.
const deferredSyncStagger = 50 * time.Millisecond

// pauseBetweenShardSyncs is the inter-shard delay seam so tests drive SyncShards
// without real time.
var pauseBetweenShardSyncs = sleepWithContext

// SyncShards flushes each shard's deferred writes to disk, pausing briefly
// between shards so the fsyncs spread across the interval instead of landing as
// one synchronized storm (ADR-0038). With per-commit fsync on, the writes are already
// durable and each flush is cheap.
func (e *engine) SyncShards(ctx context.Context) error {
	if err := acquireGlobalRead(ctx, &e.lifecycle); err != nil {
		return err
	}
	defer e.lifecycle.RUnlock()
	for index := 0; ; index++ {
		last, err := e.syncShard(ctx, index)
		if err != nil {
			return err
		}
		if last {
			return nil
		}
		if err := pauseBetweenShardSyncs(ctx, deferredSyncStagger); err != nil {
			return err
		}
	}
}

func (e *engine) syncShard(ctx context.Context, index int) (last bool, err error) {
	count := e.shardCount()
	if index >= count {
		return true, nil
	}
	if err := e.withShard(ctx, index, syncDB); err != nil {
		return false, fmt.Errorf("sync shard %d: %w", index, err)
	}

	return index == count-1, nil
}

// sleepWithContext waits for d or until ctx is cancelled, whichever comes first.
func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("deferred sync interrupted: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// storageAtCapacityError mirrors the boltvault capacity mapping: quota checks
// happen above the engine, so only explicit signals map here.
func storageAtCapacityError(err error) bool {
	return err != nil && err.Error() == vault.ErrAtCapacity.Error()
}

// shardTxn is the lazy multi-shard transaction handed to Engine callers.
type shardTxn struct {
	engine    *engine
	ctx       context.Context
	sequence  uint64
	writable  bool
	tryLocks  bool
	held      []int
	leased    []int
	open      []*bolt.Tx
	accessErr error
	observe   updateObservation
}

func (t *shardTxn) Writable() bool { return t.writable }

func (t *shardTxn) latchAccessError(err error) {
	if t.accessErr == nil && err != nil {
		t.accessErr = err
	}
}

// shard returns the open transaction for one shard, opening it on demand. A
// fast-path writer must take the shard's lock first; a locked shard aborts
// the attempt with errShardContended instead of risking a lazy-open deadlock
// against the writer holding it.
func (t *shardTxn) shard(index int) (*bolt.Tx, error) {
	if index < len(t.open) && t.open[index] != nil {
		return t.open[index], nil
	}
	if err := t.leaseShard(index); err != nil {
		return nil, err
	}
	if t.writable && t.tryLocks {
		if !t.engine.shardLocks[index].TryLock() {
			return nil, errShardContended
		}
		t.held = append(t.held, index)
	}
	finishShardTransaction := t.observe.measure(vault.UpdatePhaseShardTransaction)
	tx, err := t.engine.shards[index].Begin(t.writable)
	finishShardTransaction()
	if err != nil {
		return nil, fmt.Errorf("begin shard %d: %w", index, err)
	}
	if index >= len(t.open) {
		t.open = append(t.open, make([]*bolt.Tx, index-len(t.open)+1)...)
	}
	t.open[index] = tx

	return tx, nil
}

// releaseLocks returns the fast path's shard locks after commit or rollback.
func (t *shardTxn) releaseLocks() {
	for _, index := range t.held {
		t.engine.shardLocks[index].Unlock()
	}
	t.held = nil
	for _, index := range t.leased {
		t.engine.shardLeases.releaseShared(index)
	}
	t.leased = nil
}

func (t *shardTxn) commit() error {
	finishValidation := t.observe.measure(vault.UpdatePhaseCommitValidation)
	for shard, tx := range t.open {
		if tx == nil {
			continue
		}
		if err := validateStructuralRootTransaction(tx); err != nil {
			finishValidation()
			t.rollback()

			return fmt.Errorf("validate shard %d before commit: %w", shard+1, err)
		}
	}
	finishValidation()
	var failed error
	for _, tx := range t.open {
		if tx == nil {
			continue
		}
		if failed != nil || !holdsPendingWrites(tx) {
			_ = tx.Rollback()

			continue
		}
		finishShardCommit := t.observe.measure(vault.UpdatePhaseShardCommit)
		err := commitTx(tx)
		finishShardCommit()
		if err != nil {
			failed = err
			_ = tx.Rollback()
		}
	}

	return failed
}

func (t *shardTxn) rollback() {
	for _, tx := range t.open {
		if tx != nil {
			_ = tx.Rollback()
		}
	}
}

func (t *shardTxn) Bucket(name vault.Name) vault.EngineBucket {
	if reservedBucket(name) {
		t.latchAccessError(&ReservedBucketNameError{Name: name})
	}
	return &shardBucket{txn: t, name: name}
}

// shardBucket routes each operation to the record's shard.
type shardBucket struct {
	txn  *shardTxn
	name vault.Name
}

// boltBucketFor resolves the bbolt bucket on the record's shard.
func (b *shardBucket) boltBucketFor(key vault.Key) (*bolt.Bucket, error) {
	tx, err := b.txn.shardForKey(b.name, key)
	if err != nil {
		return nil, err
	}
	bucket := tx.Bucket([]byte(b.name))
	if bucket == nil {
		return nil, fmt.Errorf("bucket %s not provisioned", b.name)
	}

	return bucket, nil
}

func (b *shardBucket) Get(key vault.Key) []byte {
	value, _, err := b.ReadValue(key)
	if err != nil {
		b.txn.latchAccessError(err)
		return nil
	}

	return value
}

func (b *shardBucket) Contains(key vault.Key) bool {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		b.txn.latchAccessError(err)
		return false
	}

	return bucket.Get(key) != nil
}

func (b *shardBucket) Put(key vault.Key, value []byte) error {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		return err
	}
	encoded := encodeValue(value)
	if holdsIdenticalValue(bucket, key, encoded) {
		return nil
	}
	if err := bucket.Put(key, encoded); err != nil {
		return fmt.Errorf("store: %w", err)
	}
	b.txn.engine.noteWordKey(b.name, key)

	return nil
}

func (b *shardBucket) Delete(key vault.Key) error {
	bucket, err := b.boltBucketFor(key)
	if err != nil {
		return err
	}
	if err := bucket.Delete(key); err != nil {
		return fmt.Errorf("delete: %w", err)
	}

	return nil
}

// Scan merges the shards' ordered cursors so callers observe one ascending
// key sequence, exactly like a single bbolt file.
func (b *shardBucket) Scan(prefix vault.Key, fn func(vault.Key, []byte) (bool, error)) error {
	cursors, err := b.openCursors(prefix)
	if err != nil {
		return err
	}
	heap.Init(&cursors)
	for cursors.Len() > 0 {
		head, _ := heap.Pop(&cursors).(*shardCursor)
		value, err := decodeValue(head.raw)
		if err != nil {
			return fmt.Errorf("decode stored value: %w", err)
		}
		keep, err := fn(head.key, value)
		if err != nil {
			return err
		}
		if !keep {
			return nil
		}
		key, raw := head.cursor.Next()
		key, raw = b.advancePastForeignEntries(head.shardIndex, head.cursor, key, raw)
		if key != nil && (len(prefix) == 0 || bytes.HasPrefix(key, prefix)) {
			head.key, head.raw = key, raw
			heap.Push(&cursors, head)
		}
	}

	return nil
}

// openCursors positions one cursor per shard at the scan prefix.
func (b *shardBucket) openCursors(prefix vault.Key) (scanHeap, error) {
	count, err := b.txn.pinShardSet()
	if err != nil {
		return nil, err
	}
	cursors := make(scanHeap, 0, count)
	for shardIndex := range count {
		if b.txn.engine.canSkipShard(shardIndex, b.name, prefix) {
			continue
		}
		tx, err := b.txn.shard(shardIndex)
		if err != nil {
			return nil, err
		}
		bucket := tx.Bucket([]byte(b.name))
		if bucket == nil {
			continue
		}
		cursor := bucket.Cursor()
		var key, raw []byte
		if len(prefix) == 0 {
			key, raw = cursor.First()
		} else {
			key, raw = cursor.Seek(prefix)
		}
		key, raw = b.advancePastForeignEntries(shardIndex, cursor, key, raw)
		if key == nil || len(prefix) > 0 && !bytes.HasPrefix(key, prefix) {
			continue
		}
		cursors = append(cursors, &shardCursor{
			shardIndex: shardIndex,
			cursor:     cursor,
			key:        key,
			raw:        raw,
		})
	}

	return cursors, nil
}

// shardCursor is one shard's position in the merged scan.
type shardCursor struct {
	shardIndex int
	cursor     *bolt.Cursor
	key        []byte
	raw        []byte
}

type scanHeap []*shardCursor

func (h scanHeap) Len() int           { return len(h) }
func (h scanHeap) Less(i, j int) bool { return bytes.Compare(h[i].key, h[j].key) < 0 }
func (h scanHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *scanHeap) Push(
	x any,
) {
	*h = append(*h, x.(*shardCursor))
} //nolint:forcetypeassert // heap of one type.
func (h *scanHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]

	return last
}
