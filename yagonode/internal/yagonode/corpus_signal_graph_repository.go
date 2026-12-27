package yagonode

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/corpussignals"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (r *corpusSignalRefresh) graphRepository() (*corpussignals.CheckpointRepository, func(), error) {
	if repository, ok := r.checkpoints.(*corpussignals.CheckpointRepository); ok {
		return repository, func() {}, nil
	}
	storage, err := memvault.Open(0)
	return openTemporaryGraphRepository(storage, err)
}

func beginCorpusDomainGraph(
	ctx context.Context,
	repository *corpussignals.CheckpointRepository,
	openErr error,
) (*corpussignals.DomainGraphBuilder, error) {
	if openErr != nil {
		return nil, openErr
	}
	builder, err := repository.BeginDomainGraph(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin corpus domain graph: %w", err)
	}
	return builder, nil
}

func openTemporaryGraphRepository(
	storage *vault.Vault,
	openErr error,
) (*corpussignals.CheckpointRepository, func(), error) {
	if openErr == nil {
		repository, err := corpussignals.Open(storage)
		if err == nil {
			return repository, func() { _ = storage.Close() }, nil
		}
		_ = storage.Close()
		openErr = err
	}
	return nil, nil, fmt.Errorf("open temporary graph repository: %w", openErr)
}
