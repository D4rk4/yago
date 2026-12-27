package portaltheme

import "strings"

const legacyIncompleteSuggestionFragment = `{{else}}{{#if results.didYouMean}}
  <p class="meta" role="status">No results matched. Did you mean <a href="{{results.didYouMeanUrl}}">{{results.didYouMean}}</a>?</p>
  {{/if}}
  {{/if}}`

const currentIncompleteSuggestionFragment = `{{else}}{{#if results.incomplete}}{{else}}{{#if results.didYouMean}}
  <p class="meta" role="status">No results matched. Did you mean <a href="{{results.didYouMeanUrl}}">{{results.didYouMean}}</a>?</p>
  {{/if}}
  {{/if}}
  {{/if}}`

const legacySearchWindowFragment = `<p class="meta" role="status">` +
	`{{#if results.totalResults}}Up to {{formatNumber results.totalResults}} ` +
	`{{pluralize results.totalResults "result" "results"}} available in this search window` +
	`{{else}}0 results{{/if}} for “{{results.query}}”` +
	`{{#if elapsed}} ({{elapsed}}){{/if}}.` +
	`{{#if results.results}} On this page: {{results.localCount}} from this node · ` +
	`{{results.peerCount}} from peers · {{results.webCount}} from the web.{{/if}}` +
	`{{#if results.peersFailed}} {{results.peersFailed}} peer(s) unreachable or timed out.{{/if}}</p>`

const currentSearchWindowFragment = `{{#if results.incomplete}}` +
	`<p class="meta" role="status">Some enabled search sources were unavailable; ` +
	`{{#if results.results}}this result window may be incomplete.` +
	`{{else}}no complete result set is available. Please try again.{{/if}}` +
	`{{#if results.federationUnavailable}} Peer federation was unavailable for part of this search.{{/if}}` +
	`{{#if results.peersFailed}} {{results.peersFailed}} identified peer response(s) failed.{{/if}}` +
	`</p>{{/if}}
  <p class="meta" role="status">` +
	`{{#if results.totalResults}}{{#if results.totalLowerBound}}At least{{else}}Up to{{/if}} {{formatNumber results.totalResults}} ` +
	`{{pluralize results.totalResults "result" "results"}} available in this search window` +
	`{{else}}{{#if results.incomplete}}No results are currently available{{else}}` +
	`{{#if results.totalLowerBound}}No confirmed results are available{{else}}0 results{{/if}}{{/if}}{{/if}} ` +
	`for “{{results.query}}”{{#if elapsed}} ({{elapsed}}){{/if}}.` +
	`{{#if results.results}} On this page: {{results.localCount}} from this node · ` +
	`{{results.peerCount}} from peers · {{results.webCount}} from the web.{{/if}}</p>`

// A saved theme printed "Nothing found." on a page whose banner already said
// the result set is incomplete, so an operator's customised portal contradicted
// itself: no source answered, yet the page asserted the index holds nothing.
const (
	legacyNothingFoundFragment = `{{#if results.unconfirmedPage}}{{else}}` +
		`<p class="meta" role="status">Nothing found.</p>{{/if}}`
	incompleteNothingFoundFragment = `{{#if results.unconfirmedPage}}{{else}}` +
		`{{#if results.incomplete}}{{else}}` +
		`<p class="meta" role="status">Nothing found.</p>{{/if}}{{/if}}`
	currentNothingFoundFragment = `{{#if results.unconfirmedPage}}{{else}}` +
		`{{#if results.incomplete}}{{else}}{{#if results.totalLowerBound}}{{else}}` +
		`<p class="meta" role="status">Nothing found.</p>{{/if}}{{/if}}{{/if}}`
)

func repairLegacySearchTruth(body string) string {
	body = strings.ReplaceAll(body, legacyNothingFoundFragment, currentNothingFoundFragment)
	body = strings.ReplaceAll(body, incompleteNothingFoundFragment, currentNothingFoundFragment)
	body = strings.ReplaceAll(
		body,
		`{{else}}{{#if results.incomplete}}No results are currently available{{else}}0 results{{/if}}{{/if}}`,
		`{{else}}{{#if results.incomplete}}No results are currently available{{else}}`+
			`{{#if results.totalLowerBound}}No confirmed results are available{{else}}0 results{{/if}}{{/if}}{{/if}}`,
	)
	body = strings.ReplaceAll(
		body,
		legacyIncompleteSuggestionFragment,
		currentIncompleteSuggestionFragment,
	)
	body = strings.ReplaceAll(body, legacySearchWindowFragment, currentSearchWindowFragment)
	body = strings.ReplaceAll(
		body,
		`{{#if results.totalResults}}Up to {{formatNumber results.totalResults}}`,
		`{{#if results.totalResults}}{{#if results.totalLowerBound}}At least{{else}}Up to{{/if}} {{formatNumber results.totalResults}}`,
	)
	body = strings.ReplaceAll(body,
		`<li><code>"quoted phrase"</code> — prefer results where the words appear adjacently</li>`,
		`<li><code>"quoted phrase"</code> — require the words in this order</li>`,
	)

	return strings.ReplaceAll(
		body,
		`<fieldset><legend>{{title}}</legend>`,
		`<fieldset><legend>{{title}} — counts from {{scope}}</legend>`,
	)
}
