package websearch

import "errors"

func (r *engineRace) exhaustedOutcome() error {
	lastErr := errWebSearchEnginesUnavailable
	for _, err := range r.errors {
		if err == nil {
			return nil
		}
		if !errors.Is(err, errWebSearchEnginesUnavailable) {
			lastErr = err
		}
	}

	return lastErr
}
