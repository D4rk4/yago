package crawlresults

import (
	"context"
	"slices"
)

func coalesceIngestDeliveries(deliveries []IngestDelivery) []IngestDelivery {
	positions := make(map[string]int, len(deliveries))
	coalesced := make([]IngestDelivery, 0, len(deliveries))
	settlements := make([][]*IngestDelivery, 0, len(deliveries))
	selected := make([]*IngestDelivery, 0, len(deliveries))
	for index := range deliveries {
		member := &deliveries[index]
		delivery := *member
		position, found := positions[delivery.Batch.SourceURL]
		if !found {
			positions[delivery.Batch.SourceURL] = len(coalesced)
			coalesced = append(coalesced, delivery)
			settlements = append(settlements, []*IngestDelivery{member})
			selected = append(selected, member)
			continue
		}
		coalesced[position], selected[position] = selectIngestDelivery(
			coalesced[position], selected[position], member,
		)
		settlements[position] = append(settlements[position], member)
	}
	for position := range coalesced {
		if len(settlements[position]) == 1 {
			continue
		}
		group := settlements[position]
		refused := coalesced[position].emptyRefusals
		for _, delivery := range group {
			if delivery.observationEvidence != nil {
				coalesced[position].coalescedEvidence = append(
					coalesced[position].coalescedEvidence, *delivery.observationEvidence,
				)
			}
		}
		coalesced[position].Ack = func(ctx context.Context) error {
			return settleIngestDeliveries(ctx, group, refused, true)
		}
		coalesced[position].Nak = func(ctx context.Context) error {
			return settleIngestDeliveries(ctx, group, nil, false)
		}
	}

	return coalesced
}

func selectIngestDelivery(
	current IngestDelivery,
	selected, member *IngestDelivery,
) (IngestDelivery, *IngestDelivery) {
	delivery := *member
	switch {
	case preservesText(current, delivery):
		current.emptyRefusals = append(current.emptyRefusals, member)
		return current, selected
	case preservesText(delivery, current):
		delivery.emptyRefusals = current.emptyRefusals
		delivery.emptyRefusals = append(delivery.emptyRefusals, selected)
		return delivery, member
	case ingestDeliverySupersedes(delivery, current):
		delivery.emptyRefusals = current.emptyRefusals
		return delivery, member
	default:
		return current, selected
	}
}

func ingestDeliverySupersedes(candidate, current IngestDelivery) bool {
	candidateRecord, candidateErr := deliveryObservationRecord(candidate)
	currentRecord, currentErr := deliveryObservationRecord(current)
	if candidateErr == nil && currentErr != nil {
		return true
	}
	if candidateErr != nil && currentErr == nil {
		return false
	}
	if candidateErr != nil {
		return candidate.Batch.ProfileHandle > current.Batch.ProfileHandle
	}

	return compareObservations(candidateRecord, currentRecord) > 0
}

func settleIngestDeliveries(
	ctx context.Context,
	deliveries, refused []*IngestDelivery,
	ack bool,
) error {
	var first error
	for _, delivery := range deliveries {
		err := settleIngestDelivery(ctx, delivery, refused, ack)
		if err != nil && first == nil {
			first = err
		}
	}

	return first
}

func settleIngestDelivery(
	ctx context.Context,
	delivery *IngestDelivery,
	refused []*IngestDelivery,
	ack bool,
) error {
	switch {
	case !ack:
		return delivery.Nak(ctx)
	case slices.Contains(refused, delivery):
		return rejectIngestDelivery(ctx, *delivery, "empty")
	default:
		return delivery.Ack(ctx)
	}
}
