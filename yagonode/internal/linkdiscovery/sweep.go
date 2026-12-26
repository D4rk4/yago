package linkdiscovery

import (
	"context"
	"errors"
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const visitsPerSweep = 256

type StoredPages interface {
	Document(ctx context.Context, page string) (documentstore.Document, bool, error)
}

type PageRequest func(ctx context.Context, page string) (bool, error)

type Sweep struct {
	vault     *vault.Vault
	positions *vault.Keyspace[position]
	targets   documentstore.LinkTargetReader
	pages     StoredPages
}

func Open(
	v *vault.Vault,
	targets documentstore.LinkTargetReader,
	pages StoredPages,
) (*Sweep, error) {
	positions, err := vault.RegisterKeyspace(v, positionBucket, vault.JSONCodec[position]{})
	if err != nil {
		return nil, fmt.Errorf("register link discovery positions: %w", err)
	}

	return &Sweep{vault: v, positions: positions, targets: targets, pages: pages}, nil
}

func (s *Sweep) RequestPages(ctx context.Context, limit int, request PageRequest) (int, error) {
	last, err := s.position(ctx, lastVisitKey)
	if err != nil {
		return 0, err
	}
	moved := map[string]position{}
	requested, err := s.visitOrigins(ctx, last.After, limit, request, moved)

	return requested, errors.Join(err, s.keepPositions(ctx, moved))
}

func (s *Sweep) visitOrigins(
	ctx context.Context,
	origin string,
	limit int,
	request PageRequest,
	moved map[string]position,
) (int, error) {
	requested := 0
	for visits := 0; visits < visitsPerSweep && requested < limit; visits++ {
		next, err := s.originAfter(ctx, origin)
		if err != nil {
			return requested, err
		}
		if next == "" {
			moved[lastVisitKey] = position{}

			return requested, nil
		}
		accepted, err := s.visit(ctx, next, request, moved)
		if err != nil {
			return requested, err
		}
		if accepted {
			requested++
		}
		origin = next
		moved[lastVisitKey] = position{After: origin}
	}

	return requested, nil
}
