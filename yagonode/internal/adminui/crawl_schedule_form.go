package adminui

import (
	"net/http"
	"strconv"
	"strings"
)

func crawlScheduleRequestFromForm(r *http.Request) CrawlScheduleRequest {
	depth, _ := strconv.Atoi(r.PostFormValue("maxDepth"))

	return CrawlScheduleRequest{
		Name:     strings.TrimSpace(r.PostFormValue("name")),
		Seeds:    strings.Split(r.PostFormValue("seeds"), "\n"),
		Scope:    r.PostFormValue("scope"),
		MaxDepth: depth,
		Interval: r.PostFormValue("interval"),
	}
}
