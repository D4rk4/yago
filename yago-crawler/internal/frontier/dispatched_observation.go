package frontier

import (
	"crypto/rand"
	"time"

	"github.com/D4rk4/yago/yago-crawler/internal/crawljob"
)

func dispatchedObservation(job crawljob.CrawlJob, now time.Time) crawljob.CrawlJob {
	const conditionalObservationSpacing = 2 * time.Nanosecond
	observedAt := now.UTC()
	minimum := job.ObservedAt.Add(conditionalObservationSpacing)
	if observedAt.Before(minimum) {
		observedAt = minimum.UTC()
	}
	job.ObservationID = rand.Text()
	job.ObservedAt = observedAt

	return job
}
