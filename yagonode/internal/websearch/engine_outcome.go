package websearch

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/D4rk4/yago/yagonode/internal/tracectx"
)

const msgWebSearchEngineAttempt = "web-search engine attempt"

type engineOutcome string

type engineAttempt struct {
	preference int
	backend    engine
	results    []Result
	status     int
	outcome    engineOutcome
	retryAfter time.Duration
	err        error
}

func engineRefusal(response *http.Response) engineOutcome {
	switch response.StatusCode {
	case http.StatusAccepted:
		return emptyPageOutcome(io.LimitReader(response.Body, maxResultBytes), "http_accepted")
	case http.StatusForbidden:
		return "access_denied"
	case http.StatusTooManyRequests:
		return "rate_limited"
	}
	if response.StatusCode/100 == 5 {
		return "server_error"
	}

	return "http_status"
}

func emptyPageOutcome(body io.Reader, fallback engineOutcome) engineOutcome {
	tokens := html.NewTokenizer(body)
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return fallback
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, more := tokens.TagName()
			for more {
				key, value, next := tokens.TagAttr()
				if challengeAttribute(string(tag), string(key), string(value)) {
					return "challenge"
				}
				more = next
			}
		}
	}
}

func challengeAttribute(tag, key, value string) bool {
	return tag == "form" && key == "id" && value == "challenge-form" ||
		tag == "input" && key == "name" && strings.EqualFold(value, "captcha") ||
		altchaLoader(tag, key, value)
}

func (attempt engineAttempt) log(ctx context.Context, fetched int) {
	level := slog.LevelDebug
	if attempt.err != nil {
		level = slog.LevelWarn
	}
	slog.LogAttrs(ctx, level, msgWebSearchEngineAttempt,
		slog.String("engine", attempt.backend.name),
		slog.Int("status", attempt.status),
		slog.String("outcome", string(attempt.outcome)),
		slog.Int("fetched", fetched),
		slog.Int("accepted", len(attempt.results)),
		slog.Bool("rateLimited", attempt.status == http.StatusTooManyRequests),
		slog.String("failure", webSearchFailureReason(attempt.err)),
		tracectx.ServerSpanAttribute(ctx),
	)
}
