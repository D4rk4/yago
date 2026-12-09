package redirectpurge

import (
	"context"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	PurgeRuleVersion                 = 1
	sweepCheckpointBucket vault.Name = "redirect_purge_checkpoints"
)

var sweepCheckpointKey = vault.Key("current")

type SweepCheckpoint struct {
	RuleVersion  int    `json:"rule_version"`
	Continuation string `json:"continuation,omitempty"`
	Complete     bool   `json:"complete,omitempty"`
}

type SweepCheckpoints interface {
	Load(context.Context) (SweepCheckpoint, bool, error)
	Replace(context.Context, SweepCheckpoint) error
}

type SweepCheckpointRepository struct {
	storage *vault.Vault
	records *vault.Collection[SweepCheckpoint]
}

func OpenSweepCheckpoints(storage *vault.Vault) (*SweepCheckpointRepository, error) {
	records, err := vault.Register(
		storage,
		sweepCheckpointBucket,
		vault.JSONCodec[SweepCheckpoint]{},
	)
	if err != nil {
		return nil, fmt.Errorf("register redirect purge checkpoints: %w", err)
	}

	return &SweepCheckpointRepository{storage: storage, records: records}, nil
}

func (r *SweepCheckpointRepository) Load(ctx context.Context) (SweepCheckpoint, bool, error) {
	var checkpoint SweepCheckpoint
	found := false
	if err := r.storage.View(ctx, func(tx *vault.Txn) error {
		var err error
		checkpoint, found, err = r.records.Get(tx, sweepCheckpointKey)
		if err != nil {
			return fmt.Errorf("read redirect purge checkpoint: %w", err)
		}

		return nil
	}); err != nil {
		return SweepCheckpoint{}, false, fmt.Errorf("load redirect purge checkpoint: %w", err)
	}

	return checkpoint, found, nil
}

func (r *SweepCheckpointRepository) Replace(ctx context.Context, checkpoint SweepCheckpoint) error {
	if err := r.storage.Update(ctx, func(tx *vault.Txn) error {
		if err := r.records.Put(tx, sweepCheckpointKey, checkpoint); err != nil {
			return fmt.Errorf("write redirect purge checkpoint: %w", err)
		}

		return nil
	}); err != nil {
		return fmt.Errorf("persist redirect purge checkpoint: %w", err)
	}

	return nil
}
