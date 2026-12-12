package websearch

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func engineRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		if seconds > math.MaxInt64/uint64(time.Second) {
			return time.Duration(math.MaxInt64)
		}

		return time.Duration(seconds) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(0, date.Sub(now))
	}

	return 0
}
