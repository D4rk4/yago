package crawlresults

import "github.com/D4rk4/yago/yagonode/internal/contentprior"

type qualityOutcomeObserver interface {
	ObserveQualityRefusal(reason string)
	ObserveQualityDemotion(reason string)
}

func (c *IngestConsumer) observeQualityRefusal(reason string) {
	if observer, ok := c.observer.(qualityOutcomeObserver); ok {
		observer.ObserveQualityRefusal(reason)
	}
}

func (c *IngestConsumer) observeQualityDemotion(delivery IngestDelivery) {
	observer, ok := c.observer.(qualityOutcomeObserver)
	if !ok || delivery.qualityEvidence == nil {
		return
	}
	for _, reason := range contentprior.ReductionCauses(*delivery.qualityEvidence) {
		observer.ObserveQualityDemotion(reason)
	}
}
