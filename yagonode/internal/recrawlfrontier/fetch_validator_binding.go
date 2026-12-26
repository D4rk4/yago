package recrawlfrontier

import (
	"fmt"

	"github.com/D4rk4/yago/yagonode/internal/observationorder"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

type validatorChange struct {
	url         string
	binding     ValidatorBinding
	observation observationorder.Observation
}

func validatorChanges(fetches ObservedFetches) ([]validatorChange, error) {
	if fetches.ValidatorBindings == nil {
		return nil, nil
	}
	if len(fetches.ValidatorBindings) != len(fetches.URLs) ||
		len(fetches.ValidatorBindings) != len(fetches.Observations) {
		return nil, fmt.Errorf("record fetches: mismatched validator binding length")
	}
	changes := make([]validatorChange, 0, len(fetches.URLs))
	for index, binding := range fetches.ValidatorBindings {
		if binding != nil {
			changes = append(changes, validatorChange{
				url:         fetches.URLs[index],
				binding:     *binding,
				observation: fetches.Observations[index],
			})
		}
	}

	return changes, nil
}

func (f *Frontier) bindValidatorsInTx(tx *vault.Txn, change validatorChange) error {
	key := scheduleKey(change.url)
	record, found, err := f.records.Get(tx, key)
	if err != nil {
		return fmt.Errorf("read recrawl record: %w", err)
	}
	if !found || change.observation.Compare(record.observation()) < 0 {
		return nil
	}
	record.ObservedAt = change.observation.ObservedAt
	record.ObservationID = change.observation.ObservationID
	record.ValidatorBinding = nil
	if change.binding.usable() {
		record.ValidatorBinding = &change.binding
	}
	if err := f.records.Put(tx, key, record); err != nil {
		return fmt.Errorf("write recrawl record: %w", err)
	}

	return nil
}
