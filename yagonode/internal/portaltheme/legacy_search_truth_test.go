package portaltheme

import (
	"strings"
	"testing"
)

func TestLegacyDefaultResultsGainIncompleteAndFacetScopeState(t *testing.T) {
	body := legacyIncompleteSuggestionFragment + "\n" + legacySearchWindowFragment +
		"\n<fieldset><legend>{{title}}</legend>"
	repaired := repairLegacyPortalDocument(PageResults, body)
	for _, want := range []string{
		"results.incomplete",
		"results.federationUnavailable",
		"identified peer response(s) failed",
		"No results are currently available",
		"counts from {{scope}}",
	} {
		if !strings.Contains(repaired, want) {
			t.Fatalf("repaired result theme missing %q: %s", want, repaired)
		}
	}
	if strings.Contains(repaired, "peer(s) unreachable or timed out") {
		t.Fatalf("repaired result theme kept aggregate-as-peer wording: %s", repaired)
	}
}

func TestSavedThemeGetsLowerBoundAndPhraseWording(t *testing.T) {
	body := `<li><code>"quoted phrase"</code> — prefer results where the words appear adjacently</li>` +
		`{{#if results.totalResults}}Up to {{formatNumber results.totalResults}} ` +
		`{{pluralize results.totalResults "result" "results"}} available in this search window`
	repaired := repairLegacyPortalDocument(PageResults, body)
	if !strings.Contains(repaired, "results.totalLowerBound") ||
		!strings.Contains(repaired, "require the words in this order") {
		t.Fatalf("repaired = %s", repaired)
	}
	if again := repairLegacyPortalDocument(PageResults, repaired); again != repaired {
		t.Fatalf("repair is not idempotent: %s", again)
	}
}

func TestSavedDefaultThemeRepairsLowerBoundZero(t *testing.T) {
	body := `{{#if results.totalResults}}Up to {{formatNumber results.totalResults}} ` +
		`{{pluralize results.totalResults "result" "results"}} available in this search window` +
		`{{else}}{{#if results.incomplete}}No results are currently available{{else}}0 results{{/if}}{{/if}}` +
		`{{#if results.unconfirmedPage}}{{else}}{{#if results.incomplete}}{{else}}` +
		`<p class="meta" role="status">Nothing found.</p>{{/if}}{{/if}}`
	repaired := repairLegacyPortalDocument(PageResults, body)
	if !strings.Contains(repaired, "No confirmed results are available") ||
		strings.Count(repaired, "results.totalLowerBound") != 3 {
		t.Fatalf("repaired = %s", repaired)
	}
	if again := repairLegacyPortalDocument(PageResults, repaired); again != repaired {
		t.Fatalf("repair is not idempotent: %s", again)
	}
}

func TestSearchTruthRepairLeavesCustomThemeUntouched(t *testing.T) {
	body := `<p>{{results.totalResults}}</p>`
	if repaired := repairLegacySearchTruth(body); repaired != body {
		t.Fatalf("custom theme changed from %q to %q", body, repaired)
	}
}

// A theme saved before the fix keeps printing "Nothing found." underneath a
// banner that already said no source answered. Repair rewrites the saved body
// so an operator's customised portal stops contradicting itself.
func TestRepairLegacySearchTruthStopsTheContradictoryEmptyState(t *testing.T) {
	repaired := repairLegacySearchTruth(legacyNothingFoundFragment)
	if repaired != currentNothingFoundFragment {
		t.Fatalf("repaired = %q, want %q", repaired, currentNothingFoundFragment)
	}
}

// Repair runs on every load of a saved theme, so it has to be idempotent. A
// fragment that already carries the fix must come back untouched; rewriting it
// a second time would nest the guard and hide the empty state for good.
func TestRepairLegacySearchTruthLeavesAnAlreadyRepairedThemeAlone(t *testing.T) {
	repaired := repairLegacySearchTruth(currentNothingFoundFragment)
	if repaired != currentNothingFoundFragment {
		t.Fatalf("repair changed an already-current theme: %q", repaired)
	}
}

// A theme that never carried the empty-state line at all must not grow one.
func TestRepairLegacySearchTruthAddsNothingToAnUnrelatedTheme(t *testing.T) {
	const unrelated = `<p class="meta">{{query}}</p>`
	if repaired := repairLegacySearchTruth(unrelated); repaired != unrelated {
		t.Fatalf("repair rewrote an unrelated theme: %q", repaired)
	}
}
