package yagonode

import (
	"context"
	"sync"

	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
)

type denylistSessionWindow struct {
	deny       denylistSnapshotter
	open       func() searchsession.StableWindow
	mu         sync.Mutex
	generation uint64
	window     searchsession.StableWindow
}

func newDenylistSessionWindow(
	deny denylistSnapshotter,
	open func() searchsession.StableWindow,
) searchsession.StableWindow {
	if deny == nil {
		return open()
	}

	return &denylistSessionWindow{
		deny:       deny,
		open:       open,
		generation: deny.Snapshot().Generation(),
		window:     open(),
	}
}

func (w *denylistSessionWindow) Search(
	ctx context.Context,
	request searchcore.Request,
) (searchcore.Response, error) {
	window := w.current()

	return window.Search(ctx, request) //nolint:wrapcheck // keep the error of the window
}

func (w *denylistSessionWindow) Recent(
	request searchcore.Request,
) (searchcore.Response, bool) {
	return w.current().Recent(request)
}

func (w *denylistSessionWindow) current() searchsession.StableWindow {
	generation := w.deny.Snapshot().Generation()
	w.mu.Lock()
	defer w.mu.Unlock()
	if generation > w.generation {
		w.generation = generation
		w.window = w.open()
	}

	return w.window
}
