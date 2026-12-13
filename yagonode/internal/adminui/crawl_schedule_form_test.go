package adminui

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCrawlScheduleUpdateAndRunActions(t *testing.T) {
	t.Parallel()

	source := &fakeScheduleSource{}
	console := New(Options{Crawl: &fakeCrawl{}, Schedules: source})

	updated := doPost(t, console, crawlSchedulePath, url.Values{
		"action": {
			"update",
		},
		"name":     {" Docs "},
		"seeds":    {"https://a.example\r\nhttps://b.example"},
		"scope":    {"wide"},
		"maxDepth": {"4"},
		"interval": {"168h"},
	})
	if updated.status != http.StatusSeeOther || len(source.updated) != 1 {
		t.Fatalf("update = %d %+v", updated.status, source.updated)
	}
	request := source.updated[0]
	if request.Name != "Docs" || len(request.Seeds) != 2 || request.Scope != "wide" ||
		request.MaxDepth != 4 || request.Interval != "168h" || len(source.created) != 0 {
		t.Fatalf("update request = %+v, created = %+v", request, source.created)
	}

	ran := doPost(t, console, crawlSchedulePath, url.Values{"action": {"run"}, "id": {"docs"}})
	if ran.status != http.StatusSeeOther || len(source.ran) != 1 || source.ran[0] != "docs" {
		t.Fatalf("run = %d %v", ran.status, source.ran)
	}

	source.err = errStubControl
	refused := doPost(t, console, crawlSchedulePath, url.Values{"action": {"run"}, "id": {"docs"}})
	if refused.status != http.StatusOK || !strings.Contains(refused.body, "stub control failure") {
		t.Fatalf("refused run must re-render with the error: %d", refused.status)
	}
}

func TestCrawlScheduleEditFormShowsStoredSettings(t *testing.T) {
	t.Parallel()

	source := &fakeScheduleSource{views: []CrawlScheduleView{{
		ID: "docs", Name: "Docs", SeedURLs: []string{"https://a.example", "https://b.example"},
		Scope: "subpath", MaxDepth: 5, Interval: "168h0m0s", LastRun: "never", Enabled: true,
	}}}
	body := do(t, New(Options{Crawl: &fakeCrawl{}, Schedules: source}), crawlPath).body
	for _, want := range []string{
		`value="run"`,
		`value="update"`,
		`<input type="hidden" name="name" value="Docs">`,
		`<option value="168h" selected>Week</option>`,
		`<option value="subpath" selected>Sub-path</option>`,
		`id="sched-depth-docs" name="maxDepth" value="5"`,
		"https://a.example\nhttps://b.example\n</textarea>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("edit form missing %q", want)
		}
	}
	_, editForm, _ := strings.Cut(body, `value="update"`)
	for _, unwanted := range []string{
		`<option value="24h" selected>`,
		`<option value="domain" selected>`,
	} {
		if strings.Contains(editForm, unwanted) {
			t.Fatalf("edit form preselects %q", unwanted)
		}
	}
}
