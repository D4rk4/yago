package recrawlfrontier

import (
	"fmt"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

func (f *Frontier) unchangedPageProfileInterval(
	tx *vault.Txn,
	page UnchangedPage,
) (*time.Duration, error) {
	if page.ProfileInterval != nil {
		return page.ProfileInterval, nil
	}
	profile, found, err := f.profiles.Get(tx, vault.Key(page.ProfileHandle))
	if err != nil {
		return nil, fmt.Errorf("read recrawl profile: %w", err)
	}
	if !found {
		return nil, nil
	}

	return &profile.RecrawlIfOlder, nil
}
