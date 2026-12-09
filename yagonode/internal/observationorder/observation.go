package observationorder

import (
	"strings"
	"time"
)

type Observation struct {
	ObservedAt    time.Time
	ObservationID string
}

func (o Observation) Compare(other Observation) int {
	if order := o.ObservedAt.Compare(other.ObservedAt); order != 0 {
		return order
	}

	return strings.Compare(o.ObservationID, other.ObservationID)
}
