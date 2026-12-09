package operationerror

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestOnlyMatchesEveryCause(t *testing.T) {
	failure := errors.New("independent failure")
	for _, test := range []struct {
		name   string
		err    error
		target error
		want   bool
	}{
		{name: "nil", target: context.Canceled},
		{name: "live target", err: context.Canceled},
		{name: "exact", err: context.Canceled, target: context.Canceled, want: true},
		{
			name: "wrapped and joined", target: context.Canceled, want: true,
			err: fmt.Errorf("open: %w", errors.Join(context.Canceled, context.Canceled)),
		},
		{
			name: "mixed causes", target: context.Canceled,
			err: errors.Join(context.Canceled, failure),
		},
		{name: "different cause", err: failure, target: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := Only(test.err, test.target); got != test.want {
				t.Fatalf("Only(%v, %v) = %t, want %t", test.err, test.target, got, test.want)
			}
		})
	}
}
