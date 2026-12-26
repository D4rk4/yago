package crawlresults

import (
	"context"
	"log/slog"
)

const msgResponseValidatorsRecordFailed = "conditional recrawl validators record failed"

type ConditionalRecrawlRecorder interface {
	RecordResponseValidators(context.Context, ResponseValidatorObservation) error
	RecordNotModifiedObservation(context.Context, NotModifiedObservation) (bool, error)
}

type unconditionalRecrawl struct{}

func (unconditionalRecrawl) RecordResponseValidators(
	context.Context,
	ResponseValidatorObservation,
) error {
	return nil
}

func (unconditionalRecrawl) RecordNotModifiedObservation(
	context.Context,
	NotModifiedObservation,
) (bool, error) {
	return false, nil
}

func (c *IngestConsumer) RecordConditionalRecrawl(recorder ConditionalRecrawlRecorder) {
	c.conditional = recorder
}

func (c *IngestConsumer) recordResponseValidators(
	ctx context.Context,
	deliveries []IngestDelivery,
) {
	for _, delivery := range deliveries {
		if c.validatorsRecordedWithSchedule(delivery) {
			continue
		}
		observation, err := responseValidatorObservation(delivery)
		if err == nil {
			err = c.conditional.RecordResponseValidators(ctx, observation)
		}
		if err != nil {
			slog.WarnContext(ctx, msgResponseValidatorsRecordFailed,
				slog.String("sourceUrl", delivery.Batch.SourceURL), slog.Any("error", err))
		}
	}
}
