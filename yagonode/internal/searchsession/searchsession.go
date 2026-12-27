// Package searchsession keeps paging stable by caching assembled result prefixes
// and extending them in bounded windows when a deeper page needs more results.
package searchsession

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

const (
	sessionDepth    = 50
	maxSessionDepth = searchcore.MaximumPublicResultHorizon
	// DefaultSessionTTL is how long a materialized result window stays
	// navigable. It is operator-tunable because it is pure node-local retention
	// policy: a longer window lets a reader page further back at the cost of
	// held memory, bounded independently by sessionCacheMaximumBytes.
	DefaultSessionTTL        = 5 * time.Minute
	maxSessions              = 128
	sessionCacheMaximumBytes = 32 << 20
)

// clock feeds session expiry; tests substitute a scripted time.
var clock = time.Now

type session struct {
	extension       chan struct{}
	visible         atomic.Pointer[sessionWindow]
	key             string
	results         []searchcore.Result
	failures        []searchcore.PartialFailure
	total           int
	totalLowerBound bool
	exhausted       bool
	searchDepth     int
	recovered       string
	didYouMean      string
	facets          []searchcore.FacetGroup
	expires         time.Time
	element         *list.Element
	retained        int
}

type stableSearcher struct {
	inner searchcore.Searcher

	mu       sync.Mutex
	sessions map[string]*session
	order    *list.List
	retained int
	limit    int
	// retention is read per stored session so a console change to the window
	// lifetime applies to the next search rather than after a restart.
	retention func() time.Duration
}

type RecentWindow interface {
	Recent(searchcore.Request) (searchcore.Response, bool)
}

type StableWindow interface {
	searchcore.Searcher
	RecentWindow
}

// WithStableWindow decorates the searcher with the per-query session cache.
func WithStableWindow(inner searchcore.Searcher) searchcore.Searcher {
	return NewStableWindow(inner)
}

func NewStableWindow(inner searchcore.Searcher, retention ...func() time.Duration) StableWindow {
	return &stableSearcher{
		inner:     inner,
		sessions:  map[string]*session{},
		order:     list.New(),
		limit:     sessionCacheMaximumBytes,
		retention: selectSessionRetention(retention),
	}
}

// selectSessionRetention resolves the live retention source; callers that pass
// none keep the default so existing constructions are unchanged.
func selectSessionRetention(sources []func() time.Duration) func() time.Duration {
	if len(sources) == 0 || sources[0] == nil {
		return func() time.Duration { return DefaultSessionTTL }
	}

	return func() time.Duration {
		if value := sources[0](); value > 0 {
			return value
		}

		return DefaultSessionTTL
	}
}

func (s *stableSearcher) Search(
	ctx context.Context,
	req searchcore.Request,
) (searchcore.Response, error) {
	key := sessionKey(req)
	if req.Offset > 0 {
		if cached, ok := s.lookup(key); ok {
			if err := s.extend(ctx, cached, req); err != nil {
				return cached.respond(req), fmt.Errorf("extend session search: %w", err)
			}

			return cached.respond(req), nil
		}
	}

	targetDepth := requestedSearchDepth(req)
	deep := req
	deep.Offset = 0
	deep.Limit = retrievalDepth(targetDepth)
	resp, err := s.inner.Search(ctx, deep)
	if err != nil {
		return searchcore.Response{}, fmt.Errorf("session search: %w", err)
	}
	if cause := context.Cause(ctx); cause != nil {
		return uncachedSessionPage(resp, req), fmt.Errorf("session search: %w", cause)
	}
	if req.Offset == 0 && incompleteRefresh(resp) {
		if recent, ok := s.Recent(req); ok {
			return responseWithRefreshFailures(recent, resp.PartialFailures), nil
		}

		return resp, nil
	}
	stored := s.store(key, resp, targetDepth)
	if req.Offset > 0 {
		if err := s.extend(ctx, stored, req); err != nil {
			return stored.respond(req), fmt.Errorf("extend new session search: %w", err)
		}
	}

	return stored.respond(req), nil
}

func (s *stableSearcher) Recent(req searchcore.Request) (searchcore.Response, bool) {
	entry, ok := s.lookup(sessionKey(req))
	if !ok {
		return searchcore.Response{}, false
	}
	response := entry.respond(req)
	if len(response.Results) == 0 {
		return searchcore.Response{}, false
	}

	return response, true
}

func (s *stableSearcher) lookup(key string) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(clock())
	entry, ok := s.sessions[key]
	if !ok {
		return nil, false
	}
	s.order.MoveToFront(entry.element)

	return entry, true
}

func (s *stableSearcher) store(key string, resp searchcore.Response, searchDepth int) *session {
	now := clock()
	key = strings.Clone(key)
	resp.Results = boundedResults(resp.Results, retrievalDepth(searchDepth))
	// A failure that only describes the caller's query does not leave coverage
	// unsettled, so it must not keep a complete answer from being marked
	// exhausted -- an unexhausted session is itself enough to make every empty
	// page read as an answer the node cannot vouch for.
	exhausted := resp.LostSourceFailures() == 0 && !resp.Availability.TotalLowerBound &&
		resp.TotalResults <= len(resp.Results)
	total := advertisedTotal(resp)
	if exhausted {
		total = len(resp.Results)
	}
	entry := &session{
		extension:       make(chan struct{}, 1),
		key:             key,
		results:         resp.Results,
		failures:        cloneSessionFailures(resp.PartialFailures),
		total:           total,
		totalLowerBound: resp.Availability.TotalLowerBound,
		exhausted:       exhausted,
		searchDepth:     searchDepth,
		recovered:       strings.Clone(resp.Recovered),
		didYouMean:      strings.Clone(resp.DidYouMean),
		facets:          cloneSessionFacets(resp.Facets),
		expires:         now.Add(s.retention()),
	}
	entry.retained = retainedSessionBytes(entry)
	entry.replaceVisibleWindowLocked()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
	if existing, ok := s.sessions[key]; ok {
		s.removeLocked(existing)
	}
	if entry.retained > s.limit {
		return entry
	}
	entry.element = s.order.PushFront(entry)
	s.sessions[key] = entry
	s.retained += entry.retained
	s.enforceRetentionLocked()

	return entry
}

func (s *stableSearcher) removeLocked(entry *session) {
	s.order.Remove(entry.element)
	delete(s.sessions, entry.key)
	s.retained -= entry.retained
}

func (e *session) respond(req searchcore.Request) searchcore.Response {
	return e.visible.Load().respond(req)
}

// sessionKey canonicalizes every request field that changes the result set;
// paging fields stay out so all pages of one query share a session.
func sessionKey(req searchcore.Request) string {
	req.Offset = 0
	req.Limit = 0
	encoded, _ := json.Marshal(req)

	return string(encoded)
}
