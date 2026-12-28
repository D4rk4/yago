package searchindex

import (
	"context"
	"fmt"
	"runtime"
)

func newBleveDiskSearchReadAdmission() chan struct{} {
	return make(
		chan struct{},
		bleveDiskSearchReadParallelism(runtime.GOMAXPROCS(0)),
	)
}

func bleveDiskSearchReadParallelism(processors int) int {
	return max(1, processors)
}

func (b *BleveDiskIndex) admitSearchRead(
	ctx context.Context,
) (func(), error) {
	return admitBleveDiskSearch(ctx, b.searchReadAdmission)
}

func admitBleveDiskSearch(ctx context.Context, admission chan struct{}) (func(), error) {
	if admission == nil {
		return func() {}, nil
	}
	select {
	case admission <- struct{}{}:
		if cause := context.Cause(ctx); cause != nil {
			<-admission

			return nil, fmt.Errorf("search read admission: %w", cause)
		}

		return func() { <-admission }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("search read admission: %w", context.Cause(ctx))
	}
}
