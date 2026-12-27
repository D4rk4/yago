package yagonode

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
)

type cacheReservationReceiver struct {
	fakeDocReceiver
	reservationError error
	reserved         []string
	releases         int
}

func (r *cacheReservationReceiver) ReserveDocumentLineages(
	_ context.Context,
	urls []string,
) (documentstore.DocumentLineageReservation, error) {
	r.reserved = append([]string(nil), urls...)
	return nil, r.reservationError
}

func (r *cacheReservationReceiver) ReleaseDocumentLineages(
	documentstore.DocumentLineageReservation,
) {
	r.releases++
}

func TestRemoteCacheRequiresLineageReservation(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "admitted", true: "refused"}[refused], func(t *testing.T) {
			receiver := &cacheReservationReceiver{}
			if refused {
				receiver.reservationError = errors.New("reservation refused")
			}
			index := &recordingIndex{}
			cache := remoteIndexCache{
				directory: fakeDocDirectory{}, receiver: receiver, index: index,
				now: func() time.Time { return time.Unix(1, 0) },
			}
			cache.store(t.Context(), []searchcore.Result{{URL: " https://example.test/a "}})
			if !reflect.DeepEqual(receiver.reserved, []string{"https://example.test/a"}) {
				t.Fatalf("reserved URLs = %v", receiver.reserved)
			}
			want := 1
			if refused {
				want = 0
			}
			if len(receiver.received) != want || len(index.indexed) != want ||
				receiver.releases != want {
				t.Fatalf(
					"received/indexed/releases = %d/%d/%d, want %d",
					len(receiver.received),
					len(index.indexed),
					receiver.releases,
					want,
				)
			}
		})
	}
}
