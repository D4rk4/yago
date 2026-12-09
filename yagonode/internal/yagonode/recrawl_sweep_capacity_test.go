package yagonode

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRecrawlSweepClaimsOnlyAvailableCapacity(t *testing.T) {
	for _, test := range []struct {
		name       string
		pending    int
		depthError error
		want       int
	}{
		{name: "full", pending: defaultRecrawlSweepBatch},
		{name: "overfull", pending: defaultRecrawlSweepBatch + 5},
		{name: "partial", pending: defaultRecrawlSweepBatch - 3, want: 3},
		{name: "empty", want: defaultRecrawlSweepBatch},
		{name: "depth failure", depthError: errors.New("depth failed")},
	} {
		t.Run(test.name, func(t *testing.T) {
			frontier := openTestFrontier(t)
			for index := range defaultRecrawlSweepBatch + 4 {
				seedDueURL(t, frontier, fmt.Sprintf("https://example.test/page-%03d", index))
			}
			publisher := &capturingPublisher{pending: test.pending, depthErr: test.depthError}
			dueAt := sweepBase.Add(time.Hour)
			sweeper := recrawlSweeper{
				frontier:  frontier,
				publisher: publisher,
				backlog:   publisher,
				mint:      func() []byte { return []byte("recrawl") },
				now:       func() time.Time { return dueAt },
				batch:     defaultRecrawlSweepBatch,
				conditional: conditionalRecrawl{
					frontier:  frontier,
					documents: scriptedDocumentDirectory{},
				},
			}
			sweeper.sweepOnce(context.Background())
			if got := len(publisher.snapshot()); got != test.want {
				t.Fatalf("published = %d, want %d", got, test.want)
			}
			remaining, err := frontier.ClaimDue(t.Context(), dueAt, defaultRecrawlSweepBatch+4)
			if err != nil || len(remaining) != defaultRecrawlSweepBatch+4-test.want {
				t.Fatalf("remaining due = %d, %v", len(remaining), err)
			}
		})
	}
}
