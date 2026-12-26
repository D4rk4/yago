package linkdiscovery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/boltvault"
	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/memvault"
	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const elsewhere = "https://elsewhere.example/"

var errUnavailable = errors.New("unavailable")

type knownTargets struct {
	targets       []documentstore.LinkTarget
	readsUntilErr int
}

func (k *knownTargets) know(target string, links ...documentstore.AnchorText) {
	k.targets = append(k.targets, documentstore.LinkTarget{URL: target, Links: links})
	slices.SortFunc(k.targets, func(a, b documentstore.LinkTarget) int {
		return cmp.Compare(a.URL, b.URL)
	})
}

func (k *knownTargets) LinkTargetsAfter(
	_ context.Context,
	after string,
	limit int,
) ([]documentstore.LinkTarget, error) {
	k.readsUntilErr--
	if k.readsUntilErr == 0 {
		return nil, errUnavailable
	}
	first := slices.IndexFunc(k.targets, func(target documentstore.LinkTarget) bool {
		return target.URL > after
	})
	if first < 0 {
		return nil, nil
	}

	return k.targets[first:min(first+limit, len(k.targets))], nil
}

type storedPages struct {
	fetched map[string]time.Time
	err     error
}

func (p *storedPages) crawl(pages ...string) {
	for _, page := range pages {
		p.fetched[page] = time.Now()
	}
}

func (p *storedPages) Document(
	_ context.Context,
	page string,
) (documentstore.Document, bool, error) {
	fetchedAt, found := p.fetched[page]

	return documentstore.Document{FetchedAt: fetchedAt}, found, p.err
}

type sweepFixture struct {
	vault   *vault.Vault
	targets *knownTargets
	pages   *storedPages
	sweep   *Sweep
}

func openSweep(t *testing.T) *sweepFixture {
	t.Helper()
	v, err := memvault.Open(0)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	fixture := &sweepFixture{
		targets: &knownTargets{}, pages: &storedPages{fetched: map[string]time.Time{}},
	}
	fixture.openOn(t, v)

	return fixture
}

func (f *sweepFixture) openOn(t *testing.T, v *vault.Vault) {
	t.Helper()
	t.Cleanup(func() { _ = v.Close() })
	sweep, err := Open(v, f.targets, f.pages)
	if err != nil {
		t.Fatalf("open sweep: %v", err)
	}
	f.vault, f.sweep = v, sweep
}

func (f *sweepFixture) requested(t *testing.T, limit int) []string {
	t.Helper()
	var pages []string
	count, err := f.sweep.RequestPages(t.Context(), limit,
		func(_ context.Context, page string) (bool, error) {
			pages = append(pages, page)

			return true, nil
		})
	if err != nil || count != len(pages) {
		t.Fatalf("request pages = %d, %v, want %d", count, err, len(pages))
	}

	return pages
}

func (f *sweepFixture) requireSweeps(t *testing.T, limit int, want ...[]string) {
	t.Helper()
	for sweep, pages := range want {
		if got := f.requested(t, limit); !slices.Equal(got, pages) {
			t.Fatalf("sweep %d requested %v, want %v", sweep, got, pages)
		}
	}
}

func link(source string) documentstore.AnchorText {
	return documentstore.AnchorText{URL: source}
}

func TestSweepAsksForTheRootPageOfEachOriginFirst(t *testing.T) {
	fixture := openSweep(t)
	fixture.targets.know("https://a.example/page", link(elsewhere))
	fixture.targets.know("https://a.example.org/page", link(elsewhere))
	fixture.targets.know("https://b.example:8443/page", link(elsewhere))
	fixture.targets.know("https://c.example/page", link(elsewhere))
	fixture.pages.crawl("https://c.example/")
	fixture.requireSweeps(t, 10, []string{
		"https://a.example.org/", "https://a.example/", "https://b.example:8443/",
		"https://c.example/page",
	})
}

func TestTitleOnlyRootPageIsNotACrawledPage(t *testing.T) {
	fixture := openSweep(t)
	fixture.targets.know("https://a.example/page", link(elsewhere))
	fixture.pages.fetched["https://a.example/"] = time.Time{}
	fixture.requireSweeps(t, 10, []string{"https://a.example/"})
}

func TestSweepPrefersTheFirstTargetWithALinkFromAnotherHost(t *testing.T) {
	fixture := openSweep(t)
	fixture.pages.crawl("https://a.example/")
	fixture.targets.know("https://a.example/1", link("http://a.example/index"))
	fixture.targets.know("https://a.example/2", link("https://a.example/"), link(elsewhere))
	fixture.targets.know("https://a.example/3", link(elsewhere))
	fixture.targets.know("https://a.example/4", link("https://a.example/"))
	fixture.targets.know("https://a.example/5", link("https://a.example/"))
	fixture.requireSweeps(t, 10,
		[]string{"https://a.example/2"},
		[]string{"https://a.example/3"},
		[]string{"https://a.example/4"},
		[]string{"https://a.example/5"},
	)
}

func TestSweepSkipsCrawledAndNofollowTargets(t *testing.T) {
	fixture := openSweep(t)
	nofollow := documentstore.AnchorText{URL: elsewhere, NoFollow: true}
	fixture.pages.crawl("https://a.example/", "https://a.example/crawled")
	fixture.targets.know("https://a.example/crawled", link(elsewhere))
	fixture.targets.know("https://a.example/nofollow", nofollow)
	fixture.targets.know("https://a.example/own", nofollow, link("https://a.example/"))
	fixture.targets.know("https://a.example/unreadable")
	fixture.requireSweeps(t, 10, []string{"https://a.example/own"}, nil)
}

func TestFailedPageIsAskedAgainOnlyWhenTheOriginStartsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := openSweep(t)
		fixture.targets.know("https://a.example/page", link(elsewhere))
		fixture.requireSweeps(t, 10,
			[]string{"https://a.example/"}, []string{"https://a.example/page"}, nil, nil,
		)
		time.Sleep(originRest - time.Nanosecond)
		fixture.requireSweeps(t, 10, nil)
		time.Sleep(time.Nanosecond)
		fixture.requireSweeps(t, 10,
			[]string{"https://a.example/"}, []string{"https://a.example/page"},
		)
	})
}

func TestFailedPreferredTargetDoesNotHoldBackEarlierTargets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fixture := openSweep(t)
		fixture.pages.crawl("https://a.example/")
		fixture.targets.know("https://a.example/1", link("https://a.example/"))
		fixture.targets.know("https://a.example/2", link(elsewhere))
		preferred := [][]string{{"https://a.example/2"}, nil}
		fixture.requireSweeps(t, 10, preferred...)
		time.Sleep(originRest)
		fixture.requireSweeps(t, 10,
			[]string{"https://a.example/1"}, []string{"https://a.example/2"}, nil,
		)
		time.Sleep(originRest)
		fixture.requireSweeps(t, 10, preferred...)
	})
}

func TestSweepReadsPastAPageOfTargetsWithoutACandidate(t *testing.T) {
	fixture := openSweep(t)
	fixture.pages.crawl("https://a.example/")
	for number := range targetsPerVisit {
		fixture.targets.know(fmt.Sprintf("https://a.example/%03d", number))
	}
	fixture.targets.know("https://a.example/last", link(elsewhere))
	fixture.requireSweeps(t, 10, nil, []string{"https://a.example/last"})
}

func TestSweepContinuesAfterTheLastVisitedOrigin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "positions.db")
	reopen := func(fixture *sweepFixture) {
		v, err := boltvault.Open(path, 0)
		if err != nil {
			t.Fatalf("open vault: %v", err)
		}
		fixture.openOn(t, v)
	}
	fixture := openSweep(t)
	reopen(fixture)
	for _, host := range []string{"a", "b", "c"} {
		fixture.targets.know("https://"+host+".example/page", link(elsewhere))
	}
	fixture.requireSweeps(t, 2, []string{"https://a.example/", "https://b.example/"})
	if err := fixture.vault.Close(); err != nil {
		t.Fatalf("close vault: %v", err)
	}
	reopen(fixture)
	fixture.requireSweeps(t, 2,
		[]string{"https://c.example/"},
		[]string{"https://a.example/page", "https://b.example/page"},
	)
}

func TestSweepVisitsABoundedNumberOfOrigins(t *testing.T) {
	fixture := openSweep(t)
	for number := range visitsPerSweep + 1 {
		fixture.targets.know(fmt.Sprintf("https://%03d.example/page", number), link(elsewhere))
	}
	asked := 0
	count, err := fixture.sweep.RequestPages(t.Context(), 1,
		func(context.Context, string) (bool, error) {
			asked++

			return false, nil
		})
	if err != nil || count != 0 || asked != visitsPerSweep {
		t.Fatalf("request pages = %d, %v, asked %d", count, err, asked)
	}
	fixture.requireSweeps(t, 1, []string{fmt.Sprintf("https://%03d.example/", visitsPerSweep)})
}

func TestSweepPassesTargetsWithoutAWebOrigin(t *testing.T) {
	fixture := openSweep(t)
	fixture.targets.know("a target without a scheme", link(elsewhere))
	fixture.targets.know("https://a.example", link(elsewhere))
	fixture.targets.know("https://b.example/page", link(elsewhere))
	fixture.requireSweeps(t, 10, []string{
		"a target without a scheme/", "https://a.example/", "https://b.example/",
	})
}

func TestSweepWithoutTargetsAsksForNothing(t *testing.T) {
	openSweep(t).requireSweeps(t, 10, nil)
}

func TestFailedRequestKeepsThePagesAskedBefore(t *testing.T) {
	fixture := openSweep(t)
	for _, host := range []string{"a", "b"} {
		fixture.targets.know("https://"+host+".example/page", link(elsewhere))
	}
	count, err := fixture.sweep.RequestPages(t.Context(), 10,
		func(_ context.Context, page string) (bool, error) {
			if page == "https://b.example/" {
				return false, errUnavailable
			}

			return true, nil
		})
	if count != 1 || !errors.Is(err, errUnavailable) {
		t.Fatalf("request pages = %d, %v", count, err)
	}
	fixture.requireSweeps(t, 10, []string{"https://b.example/"}, []string{
		"https://a.example/page", "https://b.example/page",
	})
}

func TestStorageFailureStopsTheSweep(t *testing.T) {
	for name, fail := range map[string]func(*sweepFixture){
		"origins": func(f *sweepFixture) { f.targets.readsUntilErr = 1 },
		"link targets": func(f *sweepFixture) {
			f.pages.crawl("https://a.example/")
			f.targets.readsUntilErr = 2
		},
		"root page": func(f *sweepFixture) { f.pages.err = errUnavailable },
	} {
		t.Run(name, func(t *testing.T) {
			fixture := openSweep(t)
			fixture.targets.know("https://a.example/page", link(elsewhere))
			fail(fixture)
			count, err := fixture.sweep.RequestPages(t.Context(), 10,
				func(context.Context, string) (bool, error) {
					t.Error("page requested")

					return true, nil
				})
			if count != 0 || !errors.Is(err, errUnavailable) {
				t.Fatalf("request pages = %d, %v", count, err)
			}
		})
	}
}

func TestUnreadableStoredPageIsAskedAgain(t *testing.T) {
	fixture := openSweep(t)
	fixture.targets.know("https://a.example/page", link(elsewhere))
	fixture.pages.err = fmt.Errorf("document: %w", vault.ErrCorruptValue)
	fixture.requireSweeps(t, 10, []string{"https://a.example/"})
}
