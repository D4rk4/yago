package adminauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const authorizationBound = 500 * time.Millisecond

type gatedWriteEngine struct {
	*scriptedEngine
	records sync.RWMutex
	writes  atomic.Int64
	gate    chan struct{}
}

func (engine *gatedWriteEngine) Update(
	ctx context.Context,
	update func(vault.EngineTxn) error,
) error {
	engine.writes.Add(1)
	if engine.gate != nil {
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for write admission: %w", ctx.Err())
		case <-engine.gate:
		}
	}
	engine.records.Lock()
	defer engine.records.Unlock()

	return engine.scriptedEngine.Update(ctx, update)
}

func (engine *gatedWriteEngine) View(
	ctx context.Context,
	view func(vault.EngineTxn) error,
) error {
	engine.records.RLock()
	defer engine.records.RUnlock()

	return engine.scriptedEngine.View(ctx, view)
}

func (engine *gatedWriteEngine) holdWrites() func() {
	gate := make(chan struct{})
	engine.gate = gate

	return sync.OnceFunc(func() { close(gate) })
}

type lastUsedWriteFixture struct {
	service *Service
	engine  *gatedWriteEngine
	storage *vault.Vault
	clock   *mutableClock
	created createdAPIKey
}

func newLastUsedWriteFixture(t *testing.T) lastUsedWriteFixture {
	t.Helper()
	engine := &gatedWriteEngine{scriptedEngine: newScriptedEngine()}
	storage, err := vault.New(engine)
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	clock := &mutableClock{now: time.Unix(1000, 0)}
	service, err := New(storage, Config{Now: clock.Now})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	created := createKey(t, service, ScopeSearchRead)
	clock.now = time.Unix(2000, 0)
	engine.writes.Store(0)

	return lastUsedWriteFixture{
		service: service,
		engine:  engine,
		storage: storage,
		clock:   clock,
		created: created,
	}
}

func (fixture lastUsedWriteFixture) authorize(
	ctx context.Context,
	t *testing.T,
	key string,
) APIKeyOutcome {
	t.Helper()
	outcome := make(chan APIKeyOutcome, 1)
	go func() {
		outcome <- fixture.service.APIKeyAuthorizer().Authorize(ctx, key, ScopeSearchRead)
	}()
	select {
	case got := <-outcome:
		return got
	case <-time.After(authorizationBound):
		t.Fatal("Authorize waited for the vault write")

		return APIKeyUnavailable
	}
}

func (fixture lastUsedWriteFixture) requireAuthorized(t *testing.T) {
	t.Helper()
	if got := fixture.authorize(t.Context(), t, fixture.created.Key); got != APIKeyAuthorized {
		t.Fatalf("outcome = %v, want authorized", got)
	}
}

func (fixture lastUsedWriteFixture) requireWrites(t *testing.T, want int64) {
	t.Helper()
	synctest.Wait()
	if got := fixture.engine.writes.Load(); got != want {
		t.Fatalf("last-used writes = %d, want %d", got, want)
	}
}

func (fixture lastUsedWriteFixture) requireLastUsedAt(t *testing.T, want time.Time) {
	t.Helper()
	synctest.Wait()
	got := storedAPIKeyLastUsed(t, fixture.service.apiKeys, fixture.created.ID)
	if !got.Equal(want) {
		t.Fatalf("stored last use = %v, want %v", got, want)
	}
}

type concurrentLogRecords struct {
	mu      sync.Mutex
	records bytes.Buffer
}

func (log *concurrentLogRecords) Write(record []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	written, err := log.records.Write(record)
	if err != nil {
		return written, fmt.Errorf("capture log record: %w", err)
	}

	return written, nil
}

func (log *concurrentLogRecords) String() string {
	log.mu.Lock()
	defer log.mu.Unlock()

	return log.records.String()
}

func (log *concurrentLogRecords) Reset() {
	log.mu.Lock()
	defer log.mu.Unlock()
	log.records.Reset()
}

func captureDefaultLog(t *testing.T) *concurrentLogRecords {
	t.Helper()
	output := &concurrentLogRecords{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	return output
}

func requireLastUsedWarning(
	t *testing.T,
	output *concurrentLogRecords,
	key createdAPIKey,
	cause string,
) {
	t.Helper()
	synctest.Wait()
	logs := output.String()
	_, secret, ok := parseAPIKey(key.Key)
	if !ok {
		t.Fatal("created key did not parse")
	}
	if strings.Count(logs, lastUsedUpdateFailedEvent) != 1 {
		t.Fatalf("warning count in %q", logs)
	}
	for _, field := range []string{`"level":"WARN"`, `"keyId":"` + key.ID + `"`, cause} {
		if !strings.Contains(logs, field) {
			t.Fatalf("warning %q misses %q", logs, field)
		}
	}
	if strings.Contains(logs, key.Key) || strings.Contains(logs, secret) {
		t.Fatalf("warning exposed key material: %q", logs)
	}
}

func TestAPIKeyAuthorizationDoesNotWaitForTheLastUsedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()

		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		fixture.requireLastUsedAt(t, time.Time{})

		release()
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func TestAPIKeyInsideItsRefreshWindowStartsNoLastUsedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		firstUse := fixture.clock.now

		fixture.clock.now = firstUse.Add(apiKeyLastUsedRefreshInterval - time.Second)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		fixture.service.apiKeys.lastUsedRecorder.forget(fixture.created.ID)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		fixture.requireLastUsedAt(t, firstUse)

		fixture.clock.now = firstUse.Add(apiKeyLastUsedRefreshInterval)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 2)
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func TestConcurrentAPIKeyRequestsStartOneLastUsedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()
		authorizer := fixture.service.APIKeyAuthorizer()
		outcomes := make(chan APIKeyOutcome, 2)
		for range 2 {
			go func() {
				outcomes <- authorizer.Authorize(t.Context(), fixture.created.Key, ScopeSearchRead)
			}()
		}
		synctest.Wait()
		if len(outcomes) != 2 {
			t.Fatalf("returned requests = %d, want 2", len(outcomes))
		}
		for range 2 {
			if got := <-outcomes; got != APIKeyAuthorized {
				t.Fatalf("outcome = %v, want authorized", got)
			}
		}
		fixture.requireWrites(t, 1)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)

		release()
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func TestFailedAPIKeyLastUsedWriteWarnsAndReleasesTheClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := captureDefaultLog(t)
		fixture := newLastUsedWriteFixture(t)
		fixture.engine.putErr = errors.New("disk full")

		fixture.requireAuthorized(t)
		requireLastUsedWarning(t, output, fixture.created, "disk full")
		fixture.requireLastUsedAt(t, time.Time{})

		fixture.engine.putErr = nil
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 2)
		fixture.requireLastUsedAt(t, fixture.clock.now)

		output.Reset()
		fixture.clock.now = fixture.clock.now.Add(apiKeyLastUsedRefreshInterval)
		fixture.engine.putErr = errors.New("disk full again")
		fixture.requireAuthorized(t)
		requireLastUsedWarning(t, output, fixture.created, "disk full again")
	})
}

func TestStalledAPIKeyLastUsedWriteEndsAtItsOwnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := captureDefaultLog(t)
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()

		fixture.requireAuthorized(t)
		time.Sleep(apiKeyLastUsedWriteTimeout - time.Millisecond)
		synctest.Wait()
		if early := output.String(); early != "" {
			t.Fatalf("write ended before its timeout: %q", early)
		}
		time.Sleep(time.Millisecond)
		requireLastUsedWarning(t, output, fixture.created, "deadline exceeded")
		fixture.requireLastUsedAt(t, time.Time{})

		release()
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 2)
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func TestRefusedAPIKeyStartsNoLastUsedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		other := createKey(t, fixture.service, ScopeSearchRead)
		_, otherSecret, ok := parseAPIKey(other.Key)
		if !ok {
			t.Fatal("created key did not parse")
		}
		if _, err := fixture.service.apiKeys.delete(t.Context(), other.ID); err != nil {
			t.Fatalf("delete: %v", err)
		}
		fixture.engine.writes.Store(0)

		for name, key := range map[string]string{
			"wrong secret": formatAPIKey(fixture.created.ID, otherSecret),
			"revoked":      other.Key,
			"malformed":    "not-a-key",
		} {
			if got := fixture.authorize(t.Context(), t, key); got != APIKeyUnauthenticated {
				t.Fatalf("%s outcome = %v, want unauthenticated", name, got)
			}
		}
		fixture.requireWrites(t, 0)
		fixture.requireLastUsedAt(t, time.Time{})
	})
}

func TestCanceledRequestDoesNotCancelTheLastUsedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()
		request, cancel := context.WithCancel(t.Context())

		if got := fixture.authorize(request, t, fixture.created.Key); got != APIKeyAuthorized {
			t.Fatalf("outcome = %v, want authorized", got)
		}
		fixture.requireWrites(t, 1)
		cancel()
		synctest.Wait()
		release()
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func TestAPIKeyLastUsedWriteAfterVaultCloseEndsWithAnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := captureDefaultLog(t)
		fixture := newLastUsedWriteFixture(t)
		if err := fixture.storage.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		fixture.service.apiKeys.recordLastUsedBestEffort(
			t.Context(),
			apiKeyInfo{ID: fixture.created.ID},
		)

		requireLastUsedWarning(t, output, fixture.created, "vault closed")
		fixture.requireWrites(t, 0)
	})
}

func TestAPIKeyLastUsedWriteInFlightRefusesASecondWriteForItsKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		firstUse := fixture.clock.now

		fixture.clock.now = firstUse.Add(apiKeyLastUsedRefreshInterval)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)

		release()
		fixture.requireLastUsedAt(t, firstUse)
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 2)
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}

func occupyAuthenticationSlots(limit int) []func() {
	releases := make([]func(), 0, limit)
	for range limit {
		release, admitted := acquireAPIKeyAuthentication()
		if !admitted {
			break
		}
		releases = append(releases, release)
	}

	return releases
}

func releaseAuthenticationSlots(releases []func()) {
	for _, release := range releases {
		release()
	}
}

var lastUsedWriteBarrier sync.Mutex

func awaitLastUsedWrites() {
	lastUsedWriteBarrier.Lock()
	defer lastUsedWriteBarrier.Unlock()
	for range maximumConcurrentAPIKeyAuthentications {
		apiKeyAuthenticationSlots <- struct{}{}
	}
	for range maximumConcurrentAPIKeyAuthentications {
		<-apiKeyAuthenticationSlots
	}
}

func requireFreeAuthenticationSlots(t *testing.T, want int) {
	t.Helper()
	synctest.Wait()
	free := occupyAuthenticationSlots(maximumConcurrentAPIKeyAuthentications)
	releaseAuthenticationSlots(free)
	if len(free) != want {
		t.Fatalf("free authentication slots = %d, want %d", len(free), want)
	}
}

func TestAPIKeyLastUsedWriteOccupiesOneAuthenticationSlotUntilItEnds(t *testing.T) {
	awaitLastUsedWrites()
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		release := fixture.engine.holdWrites()
		defer release()

		fixture.requireAuthorized(t)
		requireFreeAuthenticationSlots(t, maximumConcurrentAPIKeyAuthentications-1)

		release()
		requireFreeAuthenticationSlots(t, maximumConcurrentAPIKeyAuthentications)
	})
}

func TestSaturatedAuthenticationSkipsTheLastUsedWriteAndReleasesTheClaim(t *testing.T) {
	awaitLastUsedWrites()
	synctest.Test(t, func(t *testing.T) {
		fixture := newLastUsedWriteFixture(t)
		others := occupyAuthenticationSlots(maximumConcurrentAPIKeyAuthentications - 1)
		release := sync.OnceFunc(func() { releaseAuthenticationSlots(others) })
		defer release()

		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 0)

		release()
		fixture.requireAuthorized(t)
		fixture.requireWrites(t, 1)
		fixture.requireLastUsedAt(t, fixture.clock.now)
	})
}
