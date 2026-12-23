package websearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	ddgsUserAgent   = "Mozilla/5.0 (compatible; yago-websearch/1.0; +https://github.com/D4rk4/yago)"
	maxResultBytes  = 2 << 20
	minBackoff      = 30 * time.Second
	maxBackoff      = 15 * time.Minute
	defaultCacheMax = 256
)

type DDGSConfig struct {
	Client     *http.Client
	Backend    string
	MaxResults int
	SafeSearch string
	Timeout    time.Duration
	CacheTTL   time.Duration
	CacheMax   int
	Now        func() time.Time
	Accept     func(query string, results []Result) []Result
}

// DDGSProvider is a best-effort metasearch client over keyless public search
// engines. It caches responses briefly and backs off on rate limiting,
// returning an operational error that the search decorator exposes as a
// partial web failure without discarding primary results.
type DDGSProvider struct {
	client     *http.Client
	engines    []engine
	safeSearch string
	maxResults int
	timeout    time.Duration
	now        func() time.Time
	cache      *queryCache
	accept     func(query string, results []Result) []Result
	admission  *engineFetchAdmission

	mu                  sync.Mutex
	circuits            map[string]engineCircuit
	unavailableReported bool
}

func NewDDGSProvider(config DDGSConfig) *DDGSProvider {
	now := config.Now
	if now == nil {
		now = time.Now
	}
	client := config.Client
	if client == nil {
		client = http.DefaultClient
	}
	cacheMax := config.CacheMax
	if cacheMax <= 0 {
		cacheMax = defaultCacheMax
	}

	return &DDGSProvider{
		client:     client,
		engines:    backendsFor(config.Backend),
		safeSearch: config.SafeSearch,
		maxResults: config.MaxResults,
		timeout:    config.Timeout,
		now:        now,
		cache:      newQueryCache(config.CacheTTL, cacheMax, defaultCacheBytes, now),
		accept:     config.Accept,
		admission:  processEngineFetchAdmission,
		circuits:   make(map[string]engineCircuit),
	}
}

func (p *DDGSProvider) Search(ctx context.Context, query string, limit int) ([]Result, error) {
	return p.searchProviderQuery(ctx, newProviderQuery(query), limit)
}

func (p *DDGSProvider) searchProviderQuery(
	ctx context.Context,
	query providerQuery,
	limit int,
) ([]Result, error) {
	query.outboundText = strings.TrimSpace(query.outboundText)
	if query.outboundText == "" {
		return nil, nil
	}
	query.safeSearch = effectiveSafeSearchMode(query.safeSearch, p.safeSearch)
	if query.safeSearch == safeSearchStrict && !hasStrictSafeSearchEngine(p.engines) {
		return nil, errStrictSafeSearchUnavailable
	}
	if cached, ok := p.cache.get(
		query.cacheIdentity,
	); ok &&
		len(novelContribution(cached, query.known(ctx))) > 0 {
		return capResults(novelContribution(cached, query.known(ctx)), p.limit(limit)), nil
	}
	results, err := newEngineRace(p, ctx, query).run()
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			p.reportUnavailable(ctx, err)
		}

		return nil, err
	}
	p.markAvailable()
	results = normalizeResults(results, p.cachedResultLimit())
	// An empty answer is a miss, not an answer: engines rate-limit and bot-wall
	// intermittently, and caching the miss would pin the failure for the whole
	// TTL while the next attempt might succeed.
	if len(results) > 0 {
		p.cache.put(query.cacheIdentity, results)
	}

	return capResults(results, p.limit(limit)), nil
}

func (p *DDGSProvider) fetch(
	ctx context.Context,
	backend engine,
	query providerQuery,
) engineAttempt {
	attempt := engineAttempt{backend: backend}
	if p.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.timeout)
		defer cancel()
	}
	params := backend.params(query.outboundText, query.safeSearch)
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		backend.endpoint+"?"+params.Encode(),
		nil,
	)
	if err != nil {
		attempt.outcome = "request_error"
		attempt.err = fmt.Errorf("build %s request: %w", backend.name, err)
		return attempt
	}
	req.Header.Set("User-Agent", ddgsUserAgent)
	req.Header.Set("Accept", "text/html")
	resp, err := p.client.Do(req)
	if err != nil {
		attempt.outcome = "transport_error"
		attempt.err = fmt.Errorf("%s request: %w", backend.name, err)
		return attempt
	}
	defer func() { _ = resp.Body.Close() }()
	attempt.status = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		attempt.outcome = engineRefusal(resp)
		attempt.retryAfter = engineRetryAfter(resp.Header.Get("Retry-After"), p.now())
		attempt.err = errWebSearchEnginesUnavailable
		return attempt
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResultBytes))
	if err != nil {
		attempt.outcome = "read_error"
		attempt.err = fmt.Errorf("read %s body: %w", backend.name, err)
		return attempt
	}
	results, err := backend.parse(body)
	switch {
	case err != nil:
		attempt.outcome = "parse_error"
		attempt.err = err
	case len(results) == 0:
		attempt.outcome = emptyPageOutcome(bytes.NewReader(body), "no_results")
		attempt.err = errWebSearchEnginesUnavailable
	default:
		attempt.outcome = "answered"
		attempt.results = attributedToEngine(
			markAdultContentFiltered(results, backend, query.safeSearch),
			backend,
		)
	}

	return attempt
}

func (p *DDGSProvider) limit(callerLimit int) int {
	if p.maxResults > 0 && (callerLimit <= 0 || p.maxResults < callerLimit) {
		return p.maxResults
	}

	return callerLimit
}

func capResults(results []Result, limit int) []Result {
	if limit > 0 && len(results) > limit {
		return results[:limit]
	}

	return results
}
