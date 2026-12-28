package searchindex

import (
	"errors"
	"time"
)

const (
	completeDiskSearchMaximumDuration = 5 * time.Second
	completeDiskSearchMaximumHits     = 100_000
	completeDiskSearchBroadWindowHits = 16_384
	completeDiskSearchPageHits        = 256
)

var ErrCompleteSearchBudgetExceeded = errors.New("complete search scan budget exceeded")
