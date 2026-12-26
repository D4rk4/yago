package linkdiscovery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	positionBucket vault.Name = "linkdiscoverypositions"
	lastVisitKey   string     = "last visited origin"
)

type position struct {
	After      string
	RestsUntil time.Time
	InKeyOrder bool
}

func (s *Sweep) position(ctx context.Context, origin string) (position, error) {
	var stored position
	err := s.vault.View(vault.BackgroundRead(ctx), func(tx *vault.Txn) error {
		var err error
		if stored, _, err = s.positions.Get(tx, vault.Key(origin)); err != nil {
			return fmt.Errorf("position of origin: %w", err)
		}

		return nil
	})
	if errors.Is(err, vault.ErrCorruptValue) {
		return position{}, nil
	}
	if err != nil {
		return position{}, fmt.Errorf("read link discovery position: %w", err)
	}

	return stored, nil
}

func (s *Sweep) keepPositions(ctx context.Context, moved map[string]position) error {
	if len(moved) == 0 {
		return nil
	}
	err := s.vault.Update(ctx, func(tx *vault.Txn) error {
		for origin, reached := range moved {
			if err := s.positions.Put(tx, vault.Key(origin), reached); err != nil {
				return fmt.Errorf("position of origin: %w", err)
			}
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("keep link discovery positions: %w", err)
	}

	return nil
}
