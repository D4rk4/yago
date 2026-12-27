package portaltheme

import "strings"

const legacyResultTotalFragment = `{{formatNumber results.totalResults}} {{pluralize results.totalResults "result" "results"}} for`

const currentResultTotalFragment = `{{#if results.totalResults}}{{#if results.totalLowerBound}}At least{{else}}Up to{{/if}} {{formatNumber results.totalResults}} {{pluralize results.totalResults "result" "results"}} available in this search window{{else}}{{#if results.totalLowerBound}}No confirmed results are available{{else}}0 results{{/if}}{{/if}} for`

func repairLegacyResultTotal(body string) string {
	return strings.ReplaceAll(body, legacyResultTotalFragment, currentResultTotalFragment)
}
