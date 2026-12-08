package shardvault

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func TestShardMappingRefusalReturnsTypedErrorWithoutReplay(t *testing.T) {
	const mapping = 64 << 20
	e := openTestEngine(t)
	path := shardPath(e.dir, 0)
	if err := e.shards[0].Close(); err != nil {
		t.Fatal(err)
	}
	database, err := openShardMapping(path, 0, mapping)
	if err != nil {
		t.Fatal(err)
	}
	e.shards[0] = database
	key := keyForShard(t, e, 0)
	reader, err := e.shards[0].Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 80<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	var callbacks atomic.Int32
	result := make(chan error, 1)
	go func() {
		result <- e.Update(t.Context(), func(tx vault.EngineTxn) error {
			callbacks.Add(1)
			return tx.Bucket(testBucket).Put(key, payload)
		})
	}()
	select {
	case err := <-result:
		var refused *ShardMappingLimitError
		if !errors.As(err, &refused) || refused.ShardID() != 0 ||
			!errors.Is(err, boltErrors.ErrMaxSizeReached) {
			t.Errorf("refusal = %v", err)
		}
		if callbacks.Load() != 1 {
			t.Errorf("callback count = %d", callbacks.Load())
		}
	case <-time.After(5 * time.Second):
		t.Error("reserved writer waited for the reader")
		_ = reader.Rollback()
		<-result
		return
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	e.mappingExtensions.active.Wait()
}

func waitForRemapStack(writer <-chan error) error {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var profile bytes.Buffer
		if err := pprof.Lookup("goroutine").WriteTo(&profile, 2); err != nil {
			return fmt.Errorf("read goroutine profile: %w", err)
		}
		for _, stack := range strings.Split(profile.String(), "\n\n") {
			if strings.Contains(stack, "(*DB).mmap") &&
				strings.Contains(stack, "sync.(*RWMutex).Lock") {
				return nil
			}
		}
		select {
		case err := <-writer:
			return fmt.Errorf("unlimited writer did not wait for remap: %w", err)
		case <-deadline.C:
			return errors.New("unlimited writer did not reach the remap lock")
		case <-ticker.C:
		}
	}
}

func TestShardMappingRefusesGrowthWithoutRemap(t *testing.T) {
	const mapping = int64(64) << 20
	for _, limited := range []bool{true, false} {
		name := "unlimited control"
		if limited {
			name = "reserved"
		}
		t.Run(name, func(t *testing.T) { testShardMappingGrowth(t, limited, mapping) })
	}
}

func assertReservedWriterRefuses(t *testing.T, reader *bolt.Tx, writer <-chan error) {
	t.Helper()
	select {
	case err := <-writer:
		if !errors.Is(err, boltErrors.ErrMaxSizeReached) {
			t.Errorf("writer error = %v, want mapping limit", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("reserved writer blocked behind the reader")
		_ = reader.Rollback()
		<-writer
		return
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func testShardMappingGrowth(t *testing.T, limited bool, mapping int64) {
	path := filepath.Join(t.TempDir(), "shard.vlt")
	database, err := openShardMapping(path, 0, mapping)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if !limited {
		database.MaxSize = 0
	}
	if err := database.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket([]byte("fixture"))
		if err != nil {
			return fmt.Errorf("create fixture bucket: %w", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reader, err := database.Begin(false)
	if err != nil {
		t.Fatal(err)
	}
	writer := make(chan error, 1)
	released := make(chan struct{})
	go func() {
		payload := make([]byte, 1<<20)
		for index := 0; index < 128; index++ {
			select {
			case <-released:
				writer <- nil
				return
			default:
			}
			err := database.Update(func(tx *bolt.Tx) error {
				return tx.Bucket([]byte("fixture")).
					Put([]byte(fmt.Sprintf("record-%03d", index)), payload)
			})
			if err != nil {
				writer <- err
				return
			}
		}
		writer <- nil
	}()
	if limited {
		assertReservedWriterRefuses(t, reader, writer)
		return
	}
	if err := waitForRemapStack(writer); err != nil {
		_ = reader.Rollback()
		t.Fatal(err)
	}
	close(released)
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-writer:
		if err != nil {
			t.Fatalf("unlimited writer after reader release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unlimited writer did not finish after reader release")
	}
}
