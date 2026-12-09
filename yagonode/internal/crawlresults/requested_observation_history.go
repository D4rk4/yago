package crawlresults

import (
	"context"
	"fmt"
)

func requestedObservation(record urlObservationRecord, found bool) (urlObservationRecord, bool) {
	if !found {
		return urlObservationRecord{}, false
	}
	if record.Requested != nil {
		return *record.Requested, true
	}
	return record, !record.TargetOnly
}

func (h *URLObservationHistory) candidateDisposition(
	ctx context.Context,
	candidate observationCandidate,
) (observationDisposition, error) {
	sourceURL := candidate.sourceURL
	if candidate.redirectSourceURL != "" {
		sourceURL = candidate.redirectSourceURL
	}
	sourceRecord, sourceFound, err := h.readObservation(ctx, sourceURL)
	if err != nil {
		return observationApply, err
	}
	requested, requestedFound := requestedObservation(sourceRecord, sourceFound)
	sourceDisposition, err := observationRecordDisposition(
		candidate.record,
		requested,
		requestedFound,
	)
	if err != nil {
		return observationApply, err
	}
	targetRecord, targetFound := sourceRecord, sourceFound
	if sourceURL != candidate.sourceURL {
		targetRecord, targetFound, err = h.readObservation(ctx, candidate.sourceURL)
		if err != nil {
			return observationApply, err
		}
	}
	targetDisposition, err := observationRecordDisposition(
		candidate.record,
		targetRecord,
		targetFound && !targetRecord.RequestedOnly,
	)
	if err != nil {
		return observationApply, err
	}
	if sourceDisposition == observationSuperseded {
		return observationSuperseded, nil
	}
	if sourceDisposition == observationDuplicate && targetDisposition != observationApply {
		return observationDuplicate, nil
	}
	if targetDisposition != observationApply {
		return observationScheduleOnly, nil
	}
	return observationApply, nil
}

func mergeObservationCandidate(
	candidate observationCandidate,
	current urlObservationRecord,
	found bool,
) (urlObservationRecord, bool, error) {
	requested, requestedFound := requestedObservation(current, found)
	targetDisposition := observationDuplicate
	requestedDisposition := observationDuplicate
	var err error
	if !candidate.requestedOnly {
		targetDisposition, err = observationRecordDisposition(
			candidate.record,
			current,
			found && !current.RequestedOnly,
		)
		if err != nil {
			return current, false, err
		}
		if targetDisposition == observationSuperseded {
			return current, false, fmt.Errorf(
				"URL observation %q is no longer current",
				candidate.sourceURL,
			)
		}
	}
	if !candidate.targetOnly {
		requestedDisposition, err = observationRecordDisposition(
			candidate.record,
			requested,
			requestedFound,
		)
		if err != nil {
			return current, false, err
		}
		if requestedDisposition == observationSuperseded {
			return current, false, fmt.Errorf(
				"URL observation %q is no longer current",
				candidate.sourceURL,
			)
		}
	}
	if targetDisposition == observationDuplicate && requestedDisposition == observationDuplicate {
		return current, false, nil
	}
	if targetDisposition == observationApply {
		current = candidate.record
		current.Requested = nil
		current.TargetOnly = candidate.targetOnly
		current.RequestedOnly = false
	}
	if requestedDisposition == observationApply {
		requested = candidate.record
		requested.AbsorbedRevision = nil
		requested.Requested = nil
		requested.TargetOnly = false
		requested.RequestedOnly = false
		requestedFound = true
		if !found && targetDisposition != observationApply {
			current.RequestedOnly = true
		}
	}
	if requestedFound {
		current.Requested = &requested
	}
	return current, true, nil
}
