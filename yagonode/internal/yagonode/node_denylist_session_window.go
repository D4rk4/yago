package yagonode

import (
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchsession"
)

type denylistFilteredWindow struct {
	searchcore.Searcher
	recent searchsession.RecentWindow
	deny   denylistSnapshotter
}

func withDenylistFilteredWindow(
	window searchsession.StableWindow,
	deny denylistSnapshotter,
) searchsession.StableWindow {
	if deny == nil {
		return window
	}

	return denylistFilteredWindow{
		Searcher: withDenylistFilter(window, deny),
		recent:   window,
		deny:     deny,
	}
}

func (w denylistFilteredWindow) Recent(
	request searchcore.Request,
) (searchcore.Response, bool) {
	recent, ok := w.recent.Recent(request)
	if !ok {
		return searchcore.Response{}, false
	}
	filtered := filterDenylistedResponse(recent, w.deny)

	return filtered, len(filtered.Results) > 0
}
