package yagonode

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/D4rk4/yago/yagonode/internal/crawlresults"
	"github.com/D4rk4/yago/yagonode/internal/recrawlfrontier"
)

const msgAcceptedDocumentReadFailed = "accepted document read failed"

type validatedRecrawlFetchRecorder struct {
	observedRecrawlFetchRecorder
	conditional conditionalRecrawl
}

func newValidatedRecrawlFetchRecorder(
	conditional conditionalRecrawl,
) validatedRecrawlFetchRecorder {
	return validatedRecrawlFetchRecorder{
		observedRecrawlFetchRecorder: observedRecrawlFetchRecorder{conditional.frontier},
		conditional:                  conditional,
	}
}

func (r validatedRecrawlFetchRecorder) RecordValidatedFetches(
	ctx context.Context,
	fetches []crawlresults.ObservedFetch,
	unchanged bool,
) error {
	request := observedRecrawlFetches(fetches, unchanged)
	request.ValidatorBindings = make([]*recrawlfrontier.ValidatorBinding, len(fetches))
	for index, fetch := range fetches {
		binding, err := r.conditional.acceptedValidatorBinding(ctx, fetch.Validators)
		if err != nil {
			slog.WarnContext(ctx, msgAcceptedDocumentReadFailed,
				slog.String("sourceUrl", fetch.URL), slog.Any("error", err))
		}
		request.ValidatorBindings[index] = binding
	}
	if err := r.Frontier.RecordObservedFetches(ctx, request); err != nil {
		return fmt.Errorf("record validated recrawl fetches: %w", err)
	}

	return nil
}

func (c conditionalRecrawl) acceptedValidatorBinding(
	ctx context.Context,
	observation crawlresults.ResponseValidatorObservation,
) (*recrawlfrontier.ValidatorBinding, error) {
	if observation.Redirected {
		return &recrawlfrontier.ValidatorBinding{}, nil
	}
	if observation.ResponseValidators == nil {
		return nil, nil
	}
	documentURL := acceptedDocumentURL(observation)
	stored, found, err := c.documents.Document(ctx, documentURL)
	if err != nil {
		return nil, fmt.Errorf("read accepted document: %w", err)
	}
	if !found || stored.ContentHash != observation.ContentHash ||
		stored.ExtractionGeneration != observation.ExtractionGeneration {
		return nil, nil
	}

	return &recrawlfrontier.ValidatorBinding{
		DocumentURL: documentURL,
		Validators:  *observation.ResponseValidators,
		Revision:    storedDocumentRevision(stored),
		ObservedAt:  observation.ObservedAt,
	}, nil
}
