package observationorder

import (
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	middle := Observation{ObservedAt: at, ObservationID: "middle"}
	for _, test := range []struct {
		name  string
		other Observation
		want  int
	}{
		{"earlier time", Observation{ObservedAt: at.Add(-time.Second), ObservationID: "z"}, 1},
		{"later time", Observation{ObservedAt: at.Add(time.Second), ObservationID: "a"}, -1},
		{"lower ID", Observation{ObservedAt: at, ObservationID: "a"}, 1},
		{"higher ID", Observation{ObservedAt: at, ObservationID: "z"}, -1},
		{"equal", middle, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := middle.Compare(test.other); got != test.want {
				t.Fatalf("comparison = %d, want %d", got, test.want)
			}
		})
	}
}
