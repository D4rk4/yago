package recrawlfrontier

import "time"

const (
	unchangedRecrawlDenominator = 2
	maximumRecrawlMultiple      = 8
	maximumRecrawlInterval      = 365 * 24 * time.Hour
)

func learnedRecrawlInterval(
	storedInterval, profileInterval time.Duration,
	found, unchanged bool,
) time.Duration {
	if !unchanged || !found || storedInterval <= 0 {
		return profileInterval
	}
	ceiling := maximumRecrawlInterval
	if profileInterval < ceiling/maximumRecrawlMultiple {
		ceiling = profileInterval * maximumRecrawlMultiple
	}
	ceiling = max(ceiling, profileInterval)
	bounded := min(storedInterval, ceiling)
	increase := min(bounded/unchangedRecrawlDenominator, ceiling-bounded)
	stretched := bounded + increase

	return min(max(stretched, profileInterval), ceiling)
}
