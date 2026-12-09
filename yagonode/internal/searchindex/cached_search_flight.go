package searchindex

import (
	"context"
	"fmt"
)

type searchFlightKey struct {
	request    string
	generation uint64
}

type searchFlight struct {
	done      chan struct{}
	followers int
	results   SearchResultSet
	answered  bool
}

func (c *CachedSearchIndex) joinSearchFlightLocked(key searchFlightKey) (*searchFlight, bool) {
	if flight := c.flights[key]; flight != nil {
		flight.followers++

		return flight, false
	}
	flight := &searchFlight{done: make(chan struct{})}
	c.flights[key] = flight

	return flight, true
}

func (c *CachedSearchIndex) leadSearchFlight(
	ctx context.Context,
	req SearchRequest,
	key searchFlightKey,
	flight *searchFlight,
) (SearchResultSet, error) {
	var answer SearchResultSet
	answered := false
	defer func() { c.finishSearchFlight(key, flight, answer, answered) }()
	answer, err := c.searchAndStore(ctx, req, key)
	if err != nil {
		return SearchResultSet{}, err
	}
	answered = true

	return answer, nil
}

func (c *CachedSearchIndex) finishSearchFlight(
	key searchFlightKey,
	flight *searchFlight,
	results SearchResultSet,
	answered bool,
) {
	c.mu.Lock()
	delete(c.flights, key)
	followers := flight.followers
	c.mu.Unlock()
	if answered && followers > 0 {
		flight.results = cloneResultSet(results)
		flight.answered = true
	}
	close(flight.done)
}

func followSearchFlight(ctx context.Context, flight *searchFlight) (SearchResultSet, bool, error) {
	select {
	case <-flight.done:
		if !flight.answered {
			return SearchResultSet{}, false, nil
		}

		return cloneResultSet(flight.results), true, nil
	case <-ctx.Done():
		return SearchResultSet{}, false, fmt.Errorf("cached search: %w", ctx.Err())
	}
}
