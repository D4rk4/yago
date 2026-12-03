package urlreferences

import (
	"context"
	"errors"
	"fmt"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type StaleWordQuery interface {
	StaleWords(
		ctx context.Context,
		tx *vault.Txn,
		owner yagomodel.Hash,
		live map[yagomodel.Hash]struct{},
		limit int,
	) ([]yagomodel.Hash, error)
}

func (r *urlReferences) StaleWords(
	ctx context.Context,
	tx *vault.Txn,
	owner yagomodel.Hash,
	live map[yagomodel.Hash]struct{},
	limit int,
) ([]yagomodel.Hash, error) {
	if limit <= 0 {
		return nil, errors.New("stale word limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("stale words: %w", err)
	}

	var words []yagomodel.Hash
	err := r.words.Scan(tx, vault.Key(owner), func(key vault.Key, _ struct{}) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, fmt.Errorf("stale words: %w", err)
		}
		word, err := wordFromKey(key)
		if err != nil {
			return false, err
		}
		if _, ok := live[word]; ok {
			return true, nil
		}
		words = append(words, word)
		return len(words) < limit, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan words by url: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("stale words: %w", err)
	}
	return words, nil
}

func (r *urlReferences) hasWordsReferencing(tx *vault.Txn, url yagomodel.Hash) (bool, error) {
	found := false
	err := r.words.Scan(tx, vault.Key(url), func(key vault.Key, _ struct{}) (bool, error) {
		if _, err := wordFromKey(key); err != nil {
			return false, err
		}
		found = true
		return false, nil
	})
	if err != nil {
		return false, fmt.Errorf("scan words by url: %w", err)
	}
	return found, nil
}
