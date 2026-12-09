package yagonode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/metrics"
	"github.com/D4rk4/yago/yagonode/internal/peernews"
	"github.com/D4rk4/yago/yagonode/internal/rwi"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/urlmeta"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type cancellationAwareOutboundPostings struct {
	*outboundPostingStoreScript
}

type startupSearchIndex struct {
	stubSearchIndex
	closed   int
	closeErr error
}

func (i *startupSearchIndex) Close() error {
	i.closed++

	return i.closeErr
}

func (s cancellationAwareOutboundPostings) RecoverOutbound(ctx context.Context) (int, error) {
	s.recoverCalls++
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("recovery context: %w", err)
	}

	return 0, nil
}

func TestOpenNodeStorageCancelsDiskIndexOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search.bleve")
	storageVault := openTestVault(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := openNodeStorage(ctx, storageVault, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open = %v, want context cancellation", err)
	}

	storage, err := openNodeStorage(t.Context(), openTestVault(t), path)
	if err != nil {
		t.Fatalf("live open: %v", err)
	}
	t.Cleanup(func() { _ = storage.searchIndex.(interface{ Close() error }).Close() })
	stats, err := storage.searchIndex.Stats(t.Context())
	if err != nil || stats.Backend != "bleve-disk" {
		t.Fatalf("index stats = %+v, error = %v", stats, err)
	}
}

func TestOpenNodeCorePassesCancellationToStorage(t *testing.T) {
	restoreAssemblySeams(t)
	restoreStorageSeams(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	called := false
	openSearchIndex = func(
		ctx context.Context,
		_ string,
		_ documentstore.DocumentDirectory,
		_ ...searchindex.BleveRebuildGrowthAdmission,
	) (searchindex.SearchIndex, error) {
		called = true
		cancel()
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("index context: %w", err)
		}

		return stubSearchIndex{}, nil
	}

	_, _, err := openNodeCore(ctx, testConfig(t), openTestVault(t))
	if !called || !errors.Is(err, context.Canceled) ||
		!strings.Contains(err.Error(), "search index: index context") {
		t.Fatalf("index open called = %t, error = %v", called, err)
	}
}

func TestAssembleNodeClosesIndexOnLaterFailure(t *testing.T) {
	restoreAssemblySeams(t)
	restoreStorageSeams(t)
	closeFailure := errors.New("index close failed")
	assemblyFailure := errors.New("peer news failed")
	index := &startupSearchIndex{closeErr: closeFailure}
	openSearchIndex = func(
		context.Context,
		string,
		documentstore.DocumentDirectory,
		...searchindex.BleveRebuildGrowthAdmission,
	) (searchindex.SearchIndex, error) {
		return index, nil
	}
	openRuntimePeerNews = func(*vault.Vault, func() time.Time) (*peernews.Pool, error) {
		return nil, assemblyFailure
	}

	_, err := assembleNode(
		t.Context(), testConfig(t), openTestVault(t), http.DefaultClient, nodeTelemetry{},
	)
	if !errors.Is(err, assemblyFailure) || !errors.Is(err, closeFailure) || index.closed != 1 {
		t.Fatalf("assembly error = %v, index closes = %d", err, index.closed)
	}
}

func TestAssembleNodeTransfersIndexOwnershipOnSuccess(t *testing.T) {
	restoreAssemblySeams(t)
	restoreStorageSeams(t)
	index := &startupSearchIndex{}
	openSearchIndex = func(
		context.Context,
		string,
		documentstore.DocumentDirectory,
		...searchindex.BleveRebuildGrowthAdmission,
	) (searchindex.SearchIndex, error) {
		return index, nil
	}
	assembled, err := assembleNode(
		t.Context(), testConfig(t), openTestVault(t), http.DefaultClient,
		nodeTelemetry{
			dhtOutbound: metrics.NewDHTOutboundMetrics(prometheus.NewRegistry()),
			dhtInbound:  metrics.NewDHTInboundMetrics(prometheus.NewRegistry()),
		},
	)
	if err != nil || index.closed != 0 {
		t.Fatalf("assembly error = %v, index closes = %d", err, index.closed)
	}
	t.Cleanup(func() {
		assembled.peerEvents.Close()
		assembled.peerLifecycle.Close()
	})
	err = assembled.index.(interface{ Close() error }).Close()
	if err != nil || index.closed != 1 {
		t.Fatalf("owner close error = %v, index closes = %d", err, index.closed)
	}
}

func TestOpenNodeStoragePassesCancellationToOutboundRecovery(t *testing.T) {
	for _, test := range []struct {
		name     string
		canceled bool
	}{
		{name: "live"},
		{name: "canceled", canceled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkOutboundRecoveryCancellation(t, test.canceled)
		})
	}
}

func checkOutboundRecoveryCancellation(t *testing.T, canceled bool) {
	t.Helper()
	restoreStorageSeams(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	closeFailure := errors.New("index close failed")
	index := &startupSearchIndex{}
	if canceled {
		index.closeErr = closeFailure
	}
	openSearchIndex = func(
		context.Context,
		string,
		documentstore.DocumentDirectory,
		...searchindex.BleveRebuildGrowthAdmission,
	) (searchindex.SearchIndex, error) {
		if canceled {
			cancel()
		}

		return index, nil
	}
	postings := cancellationAwareOutboundPostings{&outboundPostingStoreScript{}}
	openRWIStorage = func(
		*vault.Vault,
		urlmeta.URLDirectory,
		rwi.Config,
		...rwi.PostingObserver,
	) (rwi.PostingIndex, rwi.PostingReceiver, rwi.PostingPurger, error) {
		return postings, nil, nil, nil
	}

	storage, err := openNodeStorage(ctx, openTestVault(t), "")
	if canceled {
		if !errors.Is(err, context.Canceled) || !errors.Is(err, closeFailure) ||
			!strings.Contains(err.Error(), "recover outbound rwi") || index.closed != 1 {
			t.Fatalf("recovery error = %v, index closes = %d", err, index.closed)
		}
	} else {
		if err != nil || storage.outboundPostings == nil || index.closed != 0 {
			t.Fatalf("live recovery error = %v, index closes = %d", err, index.closed)
		}
		if err := storage.searchIndex.(interface{ Close() error }).Close(); err != nil ||
			index.closed != 1 {
			t.Fatalf("owner close error = %v, index closes = %d", err, index.closed)
		}
	}
	if postings.recoverCalls != 1 {
		t.Fatalf("recovery calls = %d, want 1", postings.recoverCalls)
	}
}
