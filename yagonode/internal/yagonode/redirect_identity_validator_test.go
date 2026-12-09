package yagonode

import (
	"path/filepath"
	"testing"
	"time"
)

func TestRedirectIdentityControlsConditionalRecrawl(t *testing.T) {
	const source = "https://example.test/requested"
	const target = "https://example.test/fetched"
	for _, test := range []struct {
		name        string
		redirect    string
		page        string
		conditional bool
	}{
		{"omitted", "", source, true},
		{"equal", source, source, true},
		{"different", source, target, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			node := openConditionalRecrawlNode(t, filepath.Join(t.TempDir(), "node.db"), time.Hour)
			original := runtimeRedirectBatch(source, "original", conditionalBase.Add(-time.Hour))
			original.ResponseValidators = firstValidators()
			if outcome := node.submit(t, original); outcome != "ack" {
				t.Fatalf("original settlement = %q", outcome)
			}
			batch := runtimeRedirectBatch(test.page, "next", conditionalBase)
			batch.RedirectSourceURL = test.redirect
			batch.ResponseValidators = firstValidators()
			if outcome := node.submit(t, batch); outcome != "ack" {
				t.Fatalf("next settlement = %q", outcome)
			}
			binding, found, err := node.ingest.frontier.ValidatorBinding(t.Context(), source)
			if err != nil || found != test.conditional {
				t.Fatalf("binding = %+v, present = %v, error = %v", binding, found, err)
			}
			requests := node.dueRequests(t, conditionalBase.Add(time.Hour))
			if len(requests) != 1 || requests[0].URL != source ||
				(requests[0].ConditionalFetch != nil) != test.conditional {
				t.Fatalf("requests = %+v, want conditional = %v", requests, test.conditional)
			}
		})
	}
}
