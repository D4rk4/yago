package yagonode

import (
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/corpussignals"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
)

func (r *corpusSignalRefresh) graphRepository() (*corpussignals.CheckpointRepository, func(), error) {
	if repository, ok := r.checkpoints.(*corpussignals.CheckpointRepository); ok {
		return repository, func() {}, nil
	}
	storage, err := memvault.Open(0)
	if err != nil {
		return nil, nil, fmt.Errorf("open temporary graph vault: %w", err)
	}
	repository, err := corpussignals.Open(storage)
	if err != nil {
		_ = storage.Close()
		return nil, nil, fmt.Errorf("open temporary graph repository: %w", err)
	}
	return repository, func() { _ = storage.Close() }, nil
}
