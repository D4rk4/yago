// Package publicportal serves the anonymous public search portal: a minimal,
// server-rendered search page on the node's public HTTP listener that works
// without JavaScript and in legacy browsers. It is a surface distinct from the
// admin console (ADR-0020) and is mounted only when the operator enables it.
package publicportal

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

//go:embed templates/portal.tmpl
var templateFS embed.FS

const (
	brand                 = "yago"
	htmlType              = "text/html; charset=utf-8"
	msgPortalSearchFailed = "public portal search failed"
	// portalPageSize is how many results one portal page shows; portalMaxPage
	// bounds how deep a visitor can page so a crafted ?p= cannot request an
	// unbounded window.
	portalPageSize = 10
	portalMaxPage  = 50
)

// SearchResult is one rendered hit. Where a hit came from is shown through the
// Provenance badge (ADR-0019, ADR-0020).
type SearchResult struct {
	Title      string
	URL        string
	DisplayURL string
	Snippet    string
	// SnippetHTML carries the query-term-highlighted snippet (escaped text
	// plus <mark> only); when set it renders instead of the plain snippet.
	SnippetHTML template.HTML
	Host        string
	Date        string
	SizeName    string
	// CachedURL links this node's stored copy of the page; empty hides the link.
	CachedURL string
	// Provenance labels where the hit came from: "local" (this node's index),
	// "peer" (another swarm peer), or "web" (the external fallback).
	Provenance string
	// FaviconURL points at this node's favicon proxy for the result host, so
	// origin sites never see the searcher's browser before a click.
	FaviconURL string
	// Images carries the page's extracted images (proxied) for the image grid.
	Images          []ResultImage
	URLIdentity     string
	ClusterIdentity string
	Position        int
	LexicalPosition int
	Reasons         []string
}

// ResultImage is one image-grid cell: the proxied thumbnail and its source page.
type ResultImage struct {
	ProxyURL string
	Alt      string
	PageURL  string
}

// SearchResults is the rendered outcome of a portal query. The per-source
// counts feed the transparency line so a searcher sees how much of the page
// came from this node, from peers, and from the web fallback.
type SearchResults struct {
	Query                 string
	TotalResults          int
	Availability          SearchAvailability
	LocalCount            int
	PeerCount             int
	WebCount              int
	PeersFailed           int
	FederationUnavailable bool
	Incomplete            bool
	CoverageIncomplete    bool
	UnconfirmedPage       bool
	Results               []SearchResult
	// Recovered marks results found by the zero-result fuzzy retry, so the page
	// says these are close matches rather than exact ones.
	Recovered bool
	// DidYouMean and DidYouMeanURL offer the assembled spelling suggestion.
	DidYouMean    string
	DidYouMeanURL string
	// Facets renders the sidebar filter groups; empty hides the sidebar.
	Facets []FacetGroup
	// Hint carries browse guidance shown when a filter-only query (a filetype:,
	// site:, tld: or inurl: operator with no keyword) matched nothing; empty
	// hides it.
	Hint string
}

type FacetGroup struct {
	Title string
	Scope string
	Items []FacetItem
}

// FacetItem is one clickable facet value; an empty URL renders a plain count.
type FacetItem struct {
	Label string
	Count int
	URL   string
}

// SearchSource runs a portal query against the node search core, returning the
// window of results starting at offset and holding at most limit hits. The dom
// parameter selects the content vertical ("", "image", "audio", "video", "app").
type SearchSource interface {
	Search(ctx context.Context, query, dom string, offset, limit int) (SearchResults, error)
}

type ImpressionCandidate struct {
	URLIdentity     string
	ClusterIdentity string
	Position        int
	LexicalPosition int
}

type PreparedImpression struct {
	Token string
	Order []int
}

type ImpressionRecorder interface {
	PrepareImpression(
		ctx context.Context,
		query string,
		candidates []ImpressionCandidate,
	) (PreparedImpression, error)
}

// pagination carries the prev/next navigation for a results page. The URLs are
// built server-side (properly query-encoded) so the template never has to
// assemble a URL from parts.
type pagination struct {
	Page    int
	HasPrev bool
	HasNext bool
	PrevURL string
	NextURL string
	// Pages lists up to ten numbered page links around the current page.
	Pages []pageLink
}

type pageLink struct {
	Number  int
	URL     string
	Current bool
}

// pagerWindow is how many numbered page links the pager shows at most.
const pagerWindow = 10

type portalData struct {
	Brand            string
	OpenSearchTitle  string
	Query            string
	Dom              string
	WebSearchConsent bool
	Verticals        []verticalTab
	Submitted        bool
	Error            string
	Results          SearchResults
	Pagination       pagination
	NewTab           bool
	// RSSURL and JSONURL expose the current query in the machine-readable
	// output formats this node already serves; empty before a query is run.
	RSSURL  string
	JSONURL string
	// Elapsed is the human-readable search duration ("0.42 s") shown next to
	// the result count, so a searcher sees how fast the query ran.
	Elapsed         string
	ClickCapture    bool
	ImpressionToken string
	// ShownFrom and ShownTo are the 1-based rank range of the results rendered on
	// this page, so the meta line can distinguish the page window ("showing
	// 1–10") from the grand total match count, which spans this node and every
	// reachable peer. Set only when the page holds results.
	ShownFrom int
	ShownTo   int
}

// verticalTab is one content-vertical link above the results.
type verticalTab struct {
	Label   string
	URL     string
	Current bool
}

// portalVerticals builds the vertical tabs for the query.
func portalVerticals(query, dom string, webSearchConsent bool) []verticalTab {
	tabs := make([]verticalTab, 0, 5)
	for _, entry := range []struct{ label, value string }{
		{"All", ""},
		{"Images", "image"},
		{"Audio", "audio"},
		{"Video", "video"},
		{"Apps", "app"},
	} {
		values := url.Values{}
		values.Set("q", query)
		if webSearchConsent {
			values.Set("web", "1")
		}
		if entry.value != "" {
			values.Set("dom", entry.value)
		}
		tabs = append(tabs, verticalTab{
			Label:   entry.label,
			URL:     "/?" + values.Encode(),
			Current: dom == entry.value,
		})
	}

	return tabs
}

// portalClock feeds the query-duration display; tests substitute a scripted
// clock for a deterministic elapsed value.
var portalClock = time.Now

// Portal is the public search portal handler, mounted at the public root.
type Portal struct {
	page   *template.Template
	source SearchSource
	newTab bool
	// theme optionally renders operator-authored page templates (ADR-0033);
	// nil or a declining theme falls through to the built-in template.
	theme    ThemeRenderer
	recorder ImpressionRecorder
}

func (p *Portal) SetImpressionRecorder(recorder ImpressionRecorder) {
	p.recorder = recorder
}

// New builds the portal with its embedded template and search source.
// New builds the portal; newTab controls whether result links open in a new
// tab (with an accessible indicator) instead of the same-tab default.
func New(source SearchSource, newTab bool) *Portal {
	return &Portal{
		page:   template.Must(template.ParseFS(templateFS, "templates/portal.tmpl")),
		source: source,
		newTab: newTab,
	}
}

// ServeHTTP renders the search homepage and, when a query is present, its results.
func (p *Portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)

		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	dom := portalDom(r.URL.Query().Get("dom"))
	webSearchConsent := r.URL.Query().Get("web") == "1"
	page := parsePortalPage(r.URL.Query().Get("p"))
	displayBrand := portalBrand()
	data := portalData{
		Brand:            displayBrand,
		OpenSearchTitle:  openSearchTitle(displayBrand),
		Query:            query,
		Dom:              dom,
		WebSearchConsent: webSearchConsent,
		NewTab:           p.newTab,
	}

	if query != "" {
		data.RSSURL = formatURL("/yacysearch.rss", query)
		data.JSONURL = formatURL("/yacysearch.json", query)
		offset := (page - 1) * portalPageSize
		data.Verticals = portalVerticals(query, dom, webSearchConsent)
		started := portalClock()
		results, err := searchWithWebConsent(
			r.Context(), p.source, query, dom, offset, portalPageSize, webSearchConsent,
		)
		if err != nil {
			slog.WarnContext(
				r.Context(),
				msgPortalSearchFailed,
				tracectx.ServerSpanAttribute(r.Context()),
			)
			data.Error = "Search is temporarily unavailable."
		} else {
			window := portalSearchWindow{
				Query: query, Dom: dom, Page: page, Offset: offset,
				WebSearchConsent: webSearchConsent,
				Shown:            len(results.Results),
				Available:        results.Availability.Materialized,
				Exhausted:        results.Availability.Exhausted,
			}
			if redirectPortalSearchWindow(w, r, window) {
				return
			}
			results.UnconfirmedPage = page > 1 && len(results.Results) == 0 &&
				!results.Availability.Exhausted
			data.Submitted = true
			data.Results = results
			if shown := len(results.Results); shown > 0 {
				data.ShownFrom = offset + 1
				data.ShownTo = offset + shown
			}
			data.Elapsed = elapsedSeconds(portalClock().Sub(started))
			data.Pagination = newPagination(window)
		}
	}

	w.Header().Set("Content-Type", htmlType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if p.theme != nil {
		if themed, ok := p.theme.Render(r.Context(), data.themePage(), data.themeView()); ok {
			// The themed page is rendered by the theme's Handlebars engine, which
			// auto-escapes every {{...}} interpolation of the view model; raw
			// {{{...}}} output is authored only by the authenticated operator
			// (ADR-0033), so writing the rendered document verbatim is the design.
			// nosemgrep: go.lang.security.audit.xss.no-io-writestring-to-responsewriter.no-io-writestring-to-responsewriter
			if _, err := io.WriteString(w, themed); err != nil {
				slog.WarnContext(r.Context(), "public portal render failed", slog.Any("error", err))
			}

			return
		}
	}
	data = p.prepareImpression(r.Context(), data)

	if err := p.page.ExecuteTemplate(w, "portal", data); err != nil {
		slog.WarnContext(r.Context(), "public portal render failed", slog.Any("error", err))
	}
}

func (p *Portal) prepareImpression(ctx context.Context, data portalData) portalData {
	if p.recorder == nil || data.Dom == "image" || len(data.Results.Results) == 0 {
		return data
	}
	candidates := make([]ImpressionCandidate, len(data.Results.Results))
	for index, result := range data.Results.Results {
		candidates[index] = ImpressionCandidate{
			URLIdentity: result.URLIdentity, ClusterIdentity: result.ClusterIdentity,
			Position: result.Position, LexicalPosition: result.LexicalPosition,
		}
	}
	prepared, err := p.recorder.PrepareImpression(ctx, data.Query, candidates)
	if err != nil || prepared.Token == "" ||
		!validPortalImpressionOrder(prepared.Order, len(candidates)) {
		return data
	}
	reordered := make([]SearchResult, len(data.Results.Results))
	firstPosition := data.Results.Results[0].Position
	for index, original := range prepared.Order {
		reordered[index] = data.Results.Results[original]
		reordered[index].Position = firstPosition + index
	}
	data.Results.Results = reordered
	data.ClickCapture = true
	data.ImpressionToken = prepared.Token

	return data
}

func validPortalImpressionOrder(order []int, length int) bool {
	if len(order) != length {
		return false
	}
	seen := make([]bool, length)
	for _, index := range order {
		if index < 0 || index >= length || seen[index] {
			return false
		}
		seen[index] = true
	}

	return true
}

// parsePortalPage reads the 1-based page number from the ?p= parameter, clamping
// junk and out-of-range values into [1, portalMaxPage].
func parsePortalPage(raw string) int {
	page, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || page < 1 {
		return 1
	}
	if page > portalMaxPage {
		return portalMaxPage
	}

	return page
}

// newPagination decides which navigation links to show for the current page. A
// next link appears only while there are more results than the current window
// covers and the page cap has not been reached; a previous link appears past the
// first page.
func newPagination(window portalSearchWindow) pagination {
	available := window.Available
	if window.Shown > 0 {
		available = max(available, window.Offset+window.Shown)
	}
	lastMaterialized := materializedLastPage(available)
	previousPage := window.Page - 1
	if window.Page > lastMaterialized {
		previousPage = max(1, lastMaterialized)
	}
	if previousPage < 1 {
		previousPage = 1
	}
	nav := pagination{
		Page:    window.Page,
		HasPrev: window.Page > 1,
		HasNext: window.Offset+window.Shown < available && window.Page < portalMaxPage,
	}
	if nav.HasPrev {
		nav.PrevURL = portalPageURL(
			window.Query, window.Dom, previousPage, window.WebSearchConsent,
		)
	}
	if nav.HasNext {
		nav.NextURL = portalPageURL(
			window.Query, window.Dom, window.Page+1, window.WebSearchConsent,
		)
	}
	nav.Pages = numberedPages(
		window.Query,
		window.Dom,
		window.Page,
		available,
		window.Exhausted,
		window.WebSearchConsent,
	)

	return nav
}

// numberedPages builds up to pagerWindow page links centered on the current
// page, bounded by the honest total and the portal's page cap.
func numberedPages(
	query, dom string,
	page, available int,
	exhausted, webSearchConsent bool,
) []pageLink {
	last := materializedLastPage(available)
	if last > portalMaxPage {
		last = portalMaxPage
	}
	if !exhausted && page > last {
		start := max(1, last-pagerWindow+2)
		pages := make([]pageLink, 0, pagerWindow)
		for number := start; number <= last; number++ {
			pages = append(pages, pageLink{
				Number: number,
				URL:    portalPageURL(query, dom, number, webSearchConsent),
			})
		}
		pages = append(pages, pageLink{Number: page, Current: true})

		return pages
	}
	if last <= 1 {
		return nil
	}
	start := page - pagerWindow/2
	if start+pagerWindow-1 > last {
		start = last - pagerWindow + 1
	}
	if start < 1 {
		start = 1
	}
	pages := make([]pageLink, 0, pagerWindow)
	for number := start; number <= last && len(pages) < pagerWindow; number++ {
		pages = append(pages, pageLink{
			Number:  number,
			URL:     portalPageURL(query, dom, number, webSearchConsent),
			Current: number == page,
		})
	}

	return pages
}

func materializedLastPage(available int) int {
	return (available + portalPageSize - 1) / portalPageSize
}

func portalPageURL(query, dom string, page int, webSearchConsent bool) string {
	values := url.Values{}
	values.Set("q", query)
	values.Set("p", strconv.Itoa(page))
	if dom != "" {
		values.Set("dom", dom)
	}
	if webSearchConsent {
		values.Set("web", "1")
	}

	return "/?" + values.Encode()
}

// portalDom validates the requested content vertical.
func portalDom(raw string) string {
	switch raw {
	case "image", "audio", "video", "app":
		return raw
	default:
		return ""
	}
}

// formatURL links a machine-readable output format for the current query; the
// format endpoints live on the same public listener as the portal.
func formatURL(path string, query string) string {
	values := url.Values{}
	values.Set("query", query)

	return path + "?" + values.Encode()
}

// elapsedSeconds renders a search duration for the results meta line.
func elapsedSeconds(elapsed time.Duration) string {
	return fmt.Sprintf("%.2f s", elapsed.Seconds())
}
