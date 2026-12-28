package searchindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search"
	blevequery "github.com/blevesearch/bleve/v2/search/query"
	bleveindex "github.com/blevesearch/bleve_index_api"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
)

func TestBleveFilterCandidatesMatchResidualAndKeepScores(t *testing.T) {
	mapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	index := newBleveTermPostingsShard(t, mapping)
	documents := filterParityDocuments()
	batch := index.NewBatch()
	for _, source := range documents {
		indexed, err := newBleveFilterDocument(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := stageBleveFilterDocument(
			batch,
			index,
			documentID(source),
			indexed,
			source,
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Batch(batch); err != nil {
		t.Fatal(err)
	}
	for name, request := range filterCandidateParityRequests() {
		t.Run(name, func(t *testing.T) {
			request.Query = "amber lantern"
			request.MaxResults = len(documents)
			lexical := bleveSearchQuery(request, true, true)
			baseline := filterParityHits(t, index, lexical)
			candidates := filterParityHits(t, index, withBleveFilterCandidates(lexical, request))
			want := filterParityResidual(baseline, documents, request)
			got := filterParityResidual(candidates, documents, request)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("filtered hits = %v, want %v", got, want)
			}
		})
	}
}

func filterCandidateParityRequests() map[string]SearchRequest {
	date := time.Date(2024, 6, 15, 12, 0, 0, 100, time.UTC)
	return map[string]SearchRequest{
		"site":                 {SiteHost: " .EXAMPLE.test. "},
		"site subdomain":       {SiteHost: "news.example.test"},
		"site absent":          {SiteHost: "absent.test"},
		"include domain":       {IncludeDomain: []string{".example.test."}},
		"include union":        {IncludeDomain: []string{"other.test", "example.test"}},
		"include empty":        {IncludeDomain: []string{"..."}},
		"include blanks":       {IncludeDomain: []string{"", " ", "..."}},
		"exclude domain":       {ExcludeDomain: []string{"example.test"}},
		"exclude empty":        {ExcludeDomain: []string{"..."}},
		"exclude blanks":       {ExcludeDomain: []string{"", " ", "..."}},
		"language":             {Language: "EN"},
		"language simple fold": {Language: "k"},
		"file mime":            {FileType: ".JPEG"},
		"file extension":       {FileType: "pdf"},
		"file empty token":     {FileType: "."},
		"image":                {ContentDomain: "IMAGE"},
		"audio":                {ContentDomain: "audio"},
		"video":                {ContentDomain: "video"},
		"app":                  {ContentDomain: "app"},
		"unknown content":      {ContentDomain: "unknown"},
		"publication lower":    {Since: date},
		"publication upper":    {Until: date},
		"publication exact":    {MinDate: date, MaxDate: date},
		"publication reverse":  {MinDate: date.Add(time.Second), MaxDate: date},
		"first seen lower":     {MinFirstSeen: date},
		"first seen upper":     {MaxFirstSeen: date},
		"first seen exact":     {MinFirstSeen: date, MaxFirstSeen: date},
		"publication far past": {
			Since: time.Date(-300000000000, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		"publication far future": {
			Until: time.Date(300000000000, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		"first seen far past": {
			MinFirstSeen: time.Date(-300000000000, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		"first seen far future": {
			MaxFirstSeen: time.Date(300000000000, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		"publication before Unix range": {Since: time.Unix(math.MinInt64, 0).Add(-time.Second)},
		"first seen before Unix range": {
			MinFirstSeen: time.Unix(math.MinInt64, 0).Add(-time.Second),
		},
		"combination": {
			IncludeDomain: []string{"example.test"},
			ExcludeDomain: []string{"news.example.test"},
			Language:      "en",
			FileType:      "jpg",
			Since:         date,
		},
		"phrase": {
			IncludeDomain:   []string{"example.test"},
			RequiredPhrases: []string{"amber lantern"},
		},
	}
}

func TestBleveFilterDateBuildsOneSidedRanges(t *testing.T) {
	bound := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		since time.Time
		until time.Time
		lower bool
		upper bool
	}{
		"unbounded": {},
		"lower":     {since: bound, lower: true},
		"upper":     {until: bound, upper: true},
		"both":      {since: bound, until: bound, lower: true, upper: true},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := bleveFilterDate("date", tc.since, tc.until, time.Time{}, time.Time{})
			if !tc.lower && !tc.upper {
				if candidate != nil {
					t.Fatalf("unbounded candidate=%v", candidate)
				}
				return
			}
			query, ok := candidate.(*blevequery.NumericRangeQuery)
			if !ok || (query.Min != nil) != tc.lower || (query.Max != nil) != tc.upper {
				t.Fatalf("range=%#v, lower=%t upper=%t", candidate, tc.lower, tc.upper)
			}
		})
	}
}

func TestBleveFilterDateCandidatesKeepUnknownPublication(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://unknown.invalid/page",
		Title:         "amber lantern",
	}
	index, err := NewBleveMemoryIndex(
		t.Context(),
		&fakeStoredDocuments{documents: []documentstore.Document{document}},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	beforeZero := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second)
	afterZero := beforeZero.Add(2 * time.Second)
	for name, tc := range map[string]struct {
		request SearchRequest
		want    int
	}{
		"since before unknown":       {SearchRequest{Since: beforeZero}, 1},
		"since after unknown":        {SearchRequest{Since: afterZero}, 0},
		"until after unknown":        {SearchRequest{Until: afterZero}, 1},
		"minimum rejects unknown":    {SearchRequest{MinDate: beforeZero}, 0},
		"maximum rejects unknown":    {SearchRequest{MaxDate: afterZero}, 0},
		"first seen rejects unknown": {SearchRequest{MaxFirstSeen: afterZero}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			tc.request.Query = "amber lantern"
			tc.request.MaxResults = 1
			result, err := index.Search(t.Context(), tc.request)
			if err != nil || len(result.Results) != tc.want {
				t.Fatalf("result count=%d error=%v, want %d", len(result.Results), err, tc.want)
			}
		})
	}
}

func TestBleveFilterRejectsUnserializableStoredTimes(t *testing.T) {
	beforeUnix := time.Unix(math.MinInt64, 0).Add(-time.Second)
	for name, document := range map[string]documentstore.Document{
		"publication": {PublishedAt: beforeUnix, DateConfidence: 1},
		"first seen":  {FirstSeenAt: beforeUnix},
	} {
		t.Run(name, func(t *testing.T) {
			document.NormalizedURL = "https://dates.invalid/ancient"
			document.Title = "amber lantern"
			if _, err := newBleveFilterDocument(document); err == nil {
				t.Fatal("unserializable time was accepted")
			}
		})
	}
	document := documentstore.Document{
		NormalizedURL: "https://dates.invalid/present",
		Title:         "amber lantern",
		FirstSeenAt:   time.Unix(0, 0),
	}
	if _, err := newBleveFilterDocument(document); err != nil {
		t.Fatalf("serializable time was refused: %v", err)
	}
}

func TestBleveFilterCandidatesUseCurrentStoredRevision(t *testing.T) {
	for _, phrase := range []bool{false, true} {
		t.Run(fmt.Sprintf("phrase=%t", phrase), func(t *testing.T) {
			assertFilterCandidatesUseCurrentRevision(t, phrase)
		})
	}
}

func assertFilterCandidatesUseCurrentRevision(t *testing.T, phrase bool) {
	t.Helper()
	indexed := filterParityDocuments()[0]
	indexed.Language = "en"
	current := indexed
	current.Language = "de"
	directory := newFakeDocumentDirectory(indexed)
	index, err := NewBleveDiskIndex(t.Context(), t.TempDir(), directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), indexed); err != nil {
		t.Fatal(err)
	}
	directory.documents[documentID(current)] = current
	request := SearchRequest{Query: "amber lantern", MaxResults: 3, Language: "en"}
	if phrase {
		request.RequiredPhrases = []string{"amber lantern"}
	}
	result, err := index.Search(t.Context(), request)
	if err != nil || len(result.Results) != 0 {
		t.Fatalf("stale posting result = %#v, %v, want no rows", result, err)
	}
	request.Language = current.Language
	if err := index.Index(t.Context(), current); err != nil {
		t.Fatal(err)
	}
	result, err = index.Search(t.Context(), request)
	if err != nil || len(result.Results) != 1 ||
		result.Results[0].URL != documentID(current) {
		t.Fatalf("updated result = %#v, %v, want the current stored revision", result, err)
	}
}

func filterParityDocuments() []documentstore.Document {
	date := time.Date(2024, 6, 15, 12, 0, 0, 100, time.UTC)
	return []documentstore.Document{
		{
			NormalizedURL:  "https://example.test/a.jpg",
			Title:          "amber lantern amber",
			ExtractedText:  "amber lantern",
			Language:       "en",
			ContentType:    "image/jpeg",
			Images:         []documentstore.ImageMetadata{{URL: "https://images.test/a"}},
			PublishedAt:    date,
			DateConfidence: 1,
			FirstSeenAt:    date,
		},
		{
			NormalizedURL:  "https://www.example.test/b.pdf",
			Title:          "amber lantern",
			ExtractedText:  "amber lantern lantern",
			Language:       "EN",
			ContentType:    "text/html",
			PublishedAt:    date.Add(-time.Nanosecond),
			DateConfidence: 1,
			FirstSeenAt:    date.Add(-time.Nanosecond),
		},
		{
			NormalizedURL:  "https://news.example.test/c.mp3",
			Title:          "amber lantern song",
			ExtractedText:  "amber lantern",
			Language:       "de",
			ContentType:    "audio/mpeg",
			PublishedAt:    date.Add(time.Nanosecond),
			DateConfidence: 1,
			FirstSeenAt:    date.Add(time.Nanosecond),
		},
		{
			NormalizedURL: "https://notexample.test/d.mp4",
			Title:         "amber lantern film",
			ExtractedText: "amber lantern",
			Language:      "K",
			ContentType:   "video/mp4",
		},
		{
			NormalizedURL:  "https://other.test/e.apk",
			Title:          "amber lantern app",
			ExtractedText:  "amber lantern",
			ContentType:    "application/vnd.android.package-archive",
			PublishedAt:    date,
			DateConfidence: 0,
			FirstSeenAt:    date,
		},
		{
			NormalizedURL: "https://example.test/f",
			Title:         "amber bright lantern",
			ExtractedText: "amber bright lantern",
			Language:      "en",
			ContentType:   "application/unknown",
		},
	}
}

func filterParityHits(t *testing.T, index bleve.Index, query blevequery.Query) []bleveScoredHit {
	t.Helper()
	request := bleve.NewSearchRequest(query)
	request.Size = 100
	request.SortBy([]string{"-_score", "_id"})
	result, err := index.SearchInContext(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	hits := make([]bleveScoredHit, 0, len(result.Hits))
	for _, hit := range result.Hits {
		hits = append(hits, bleveScoredHit{ID: hit.ID, Score: hit.Score})
	}
	return hits
}

func filterParityResidual(
	hits []bleveScoredHit,
	documents []documentstore.Document,
	request SearchRequest,
) []bleveScoredHit {
	var accepted []bleveScoredHit
	for _, hit := range hits {
		for _, document := range documents {
			if documentID(document) == hit.ID && allowsDocument(document, request) {
				accepted = append(accepted, hit)
				break
			}
		}
	}
	return accepted
}

func TestReleasedIndexedFormIdentityRemainsStable(t *testing.T) {
	document := documentstore.Document{
		NormalizedURL: "https://identity.invalid/page",
		Title:         "amber lantern",
		ExtractedText: "amber lantern text",
		Language:      "en",
		ContentType:   "text/html",
	}
	indexed, err := bleveDocumentFromStore(document)
	if err != nil {
		t.Fatal(err)
	}
	var projection storedCandidateProjection
	if err := json.Unmarshal([]byte(indexed.Candidate), &projection); err != nil {
		t.Fatal(err)
	}
	const releasedIdentity = "f2434527d44b951a70c20a5acb0befc104ab70646ed0b609fa62724e2878897b"
	if projection.IndexedForm != releasedIdentity {
		t.Fatalf(
			"indexed form = %q, want released identity %q",
			projection.IndexedForm,
			releasedIdentity,
		)
	}
}

func TestBleveFilterIdentityTracksPostingInputs(t *testing.T) {
	original := documentstore.Document{
		NormalizedURL: "https://identity.invalid/page.html",
		Title:         "amber lantern",
		Language:      "en",
		ContentType:   strings.Repeat("a", maximumStoredCandidateContentTypeBytes) + "x",
	}
	baseline, err := newBleveFilterDocument(original)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*documentstore.Document){
		"host and extension": func(doc *documentstore.Document) { doc.NormalizedURL = "https://other.invalid/page.pdf" },
		"language":           func(doc *documentstore.Document) { doc.Language = "de" },
		"full content type": func(doc *documentstore.Document) {
			doc.ContentType = strings.Repeat("a", maximumStoredCandidateContentTypeBytes) + "y"
		},
		"publication": func(doc *documentstore.Document) {
			doc.PublishedAt = time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
			doc.DateConfidence = 1
		},
		"first seen": func(doc *documentstore.Document) {
			doc.FirstSeenAt = time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
		},
		"images": func(doc *documentstore.Document) {
			doc.Images = []documentstore.ImageMetadata{{URL: "https://identity.invalid/image.png"}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			changed := original
			change(&changed)
			replacement, err := newBleveFilterDocument(changed)
			if err != nil || replacement.Candidate == baseline.Candidate {
				t.Fatalf("changed candidate = %q, error = %v", replacement.Candidate, err)
			}
		})
	}
	unchanged := original
	unchanged.FetchedAt = time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	candidate, err := newBleveFilterDocument(unchanged)
	if err != nil || candidate.Candidate != baseline.Candidate {
		t.Fatalf("unchanged candidate = %q, error = %v", candidate.Candidate, err)
	}
}

func TestBleveFilterUpdateRemovesOldMetadata(t *testing.T) {
	document := filterParityDocuments()[0]
	directory := newFakeDocumentDirectory(document)
	index, err := NewBleveDiskIndex(t.Context(), t.TempDir(), directory, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	language := SearchRequest{Query: "amber lantern", MaxResults: 1, Language: document.Language}
	before, err := index.Search(t.Context(), language)
	if err != nil || len(before.Results) != 1 {
		t.Fatalf("original result=%#v error=%v", before, err)
	}
	document.Language = ""
	document.ContentType = ""
	document.Images = nil
	document.PublishedAt = time.Time{}
	document.DateConfidence = 0
	document.FirstSeenAt = time.Time{}
	directory.documents[documentID(document)] = document
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	for name, request := range map[string]SearchRequest{
		"language":    language,
		"image":       {Query: "amber lantern", MaxResults: 1, ContentDomain: "image"},
		"publication": {Query: "amber lantern", MaxResults: 1, MinDate: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
		"first seen":  {Query: "amber lantern", MaxResults: 1, MinFirstSeen: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		t.Run(name, func(t *testing.T) {
			lexical := bleveSearchQuery(request, index.multilingual, index.analyzerScope)
			if hits := filterParityHits(
				t,
				index.alias,
				withBleveFilterCandidates(lexical, request),
			); len(
				hits,
			) != 0 {
				t.Fatalf("stale metadata candidates=%v", hits)
			}
		})
	}
	result, err := index.Search(t.Context(), SearchRequest{Query: "amber lantern", MaxResults: 1})
	if err != nil || len(result.Results) != 1 {
		t.Fatalf("unfiltered result=%#v error=%v", result, err)
	}
}

func TestBleveFilterIdentityTracksFullLanguage(t *testing.T) {
	document := filterParityDocuments()[0]
	document.Language = strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "x"
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(document),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	document.Language = strings.Repeat("a", maximumStoredCandidateLanguageBytes) + "y"
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	query := withBleveFilterCandidates(
		bleveSearchQuery(SearchRequest{Query: "amber lantern"}, true, true),
		SearchRequest{Language: document.Language},
	)
	if hits := filterParityHits(
		t,
		index.alias,
		query,
	); len(hits) != 1 ||
		hits[0].ID != documentID(document) {
		t.Fatalf("updated language hits = %v", hits)
	}
}

func TestBleveFilterIdentityTracksFullLanguageFold(t *testing.T) {
	document := filterParityDocuments()[0]
	prefix := strings.Repeat("a", maximumStoredCandidateLanguageBytes)
	document.Language = prefix + "İ"
	index, err := NewBleveDiskIndex(
		t.Context(),
		t.TempDir(),
		newFakeDocumentDirectory(document),
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = index.Close() })
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	document.Language = prefix + "i"
	if err := index.Index(t.Context(), document); err != nil {
		t.Fatal(err)
	}
	query := withBleveFilterCandidates(
		bleveSearchQuery(SearchRequest{Query: "amber lantern"}, true, true),
		SearchRequest{Language: document.Language},
	)
	if hits := filterParityHits(
		t,
		index.alias,
		query,
	); len(hits) != 1 ||
		hits[0].ID != documentID(document) {
		t.Fatalf("updated folded language hits = %v", hits)
	}
}

func TestBleveFilterCandidatesPreserveLexicalScoresAndExplanations(t *testing.T) {
	mapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	shards := []bleve.Index{
		newBleveTermPostingsShard(t, mapping),
		newBleveTermPostingsShard(t, mapping),
	}
	for ordinal, document := range filterParityDocuments() {
		document.Language = "en"
		indexed, err := newBleveFilterDocument(document)
		if err != nil {
			t.Fatal(err)
		}
		shard := shards[ordinal%len(shards)]
		batch := shard.NewBatch()
		if err := stageBleveFilterDocument(
			batch,
			shard,
			documentID(document),
			indexed,
			document,
		); err != nil {
			t.Fatal(err)
		}
		if err := shard.Batch(batch); err != nil {
			t.Fatal(err)
		}
	}
	index := bleve.NewIndexAlias(shards...)
	term := bleve.NewTermQuery("amber")
	term.SetField("title")
	requests := map[string]SearchRequest{
		"exact":   {Query: "amber lantern", Terms: []string{"amber", "lantern"}},
		"relaxed": {Query: "amber lantern", Terms: []string{"amber", "lantern"}, Relaxed: true},
		"fuzzy":   {Query: "amber lantern", Terms: []string{"amber", "lantern"}, Fuzzy: true},
		"phrase":  {Query: "amber lantern", RequiredPhrases: []string{"amber lantern"}},
	}
	queries := map[string]blevequery.Query{"term": term}
	for name, request := range requests {
		queries[name] = bleveSearchQuery(request, true, true)
	}
	for name, lexical := range queries {
		t.Run(name, func(t *testing.T) {
			request := SearchRequest{Language: "en"}
			for _, explain := range []bool{false, true} {
				baseline := filterParityExplainedHits(t, index, lexical, explain)
				filtered := filterParityExplainedHits(
					t,
					index,
					withBleveFilterCandidates(lexical, request),
					explain,
				)
				if !reflect.DeepEqual(filtered, baseline) {
					t.Fatalf(
						"explain=%t filtered hits = %#v, want %#v",
						explain,
						filtered,
						baseline,
					)
				}
			}
		})
	}
}

func TestBleveFilterPreservesFieldScoreContributions(t *testing.T) {
	mapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	index := newBleveTermPostingsShard(t, mapping)
	for _, source := range filterParityDocuments() {
		source.Language = "en"
		indexed, err := newBleveFilterDocument(source)
		if err != nil {
			t.Fatal(err)
		}
		batch := index.NewBatch()
		if err := stageBleveFilterDocument(
			batch,
			index,
			documentID(source),
			indexed,
			source,
		); err != nil {
			t.Fatal(err)
		}
		if err := index.Batch(batch); err != nil {
			t.Fatal(err)
		}
	}
	request := SearchRequest{Query: "amber lantern", Language: "en", IncludeFieldScores: true}
	lexical := bleveSearchQuery(request, true, true)
	search := func(query blevequery.Query) *bleve.SearchResult {
		t.Helper()
		searchRequest := bleve.NewSearchRequest(query)
		searchRequest.Size = 100
		searchRequest.Explain = true
		searchRequest.SortBy([]string{"-_score", "_id"})
		result, err := index.SearchInContext(
			bleveFieldScoreSearchContext(t.Context(), request),
			searchRequest,
		)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	baseline := search(lexical)
	filtered := search(withBleveFilterCandidates(lexical, request))
	assertEquivalentBleveResults(t, request, filtered, baseline)
	for position := range baseline.Hits {
		if math.Float64bits(
			filtered.Hits[position].Score,
		) != math.Float64bits(
			baseline.Hits[position].Score,
		) {
			t.Fatalf("hit %d score changed", position)
		}
	}
}

func TestBleveFilterSchemaTracksSnapshotAndOldWriter(t *testing.T) {
	mapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	index := newBleveTermPostingsShard(t, mapping)
	document := filterParityDocuments()[0]
	legacy, err := bleveDocumentFromStore(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := index.Index(documentID(document), legacy); err != nil {
		t.Fatal(err)
	}
	oldSnapshot := bleveTermPostingsShardSnapshot(t, index)
	assertBleveFilterSchema(t, oldSnapshot, false)
	current, err := newBleveFilterDocument(document)
	if err != nil {
		t.Fatal(err)
	}
	batch := index.NewBatch()
	if err := stageBleveFilterDocument(
		batch,
		index,
		documentID(document),
		current,
		document,
	); err != nil {
		t.Fatal(err)
	}
	if err := index.Batch(batch); err != nil {
		t.Fatal(err)
	}
	assertBleveFilterSchema(t, oldSnapshot, false)
	assertBleveFilterSchema(t, bleveTermPostingsShardSnapshot(t, index), true)
	if err := index.Index(documentID(document), legacy); err != nil {
		t.Fatal(err)
	}
	assertBleveFilterSchema(t, bleveTermPostingsShardSnapshot(t, index), false)
	request := SearchRequest{Language: document.Language}
	query := withBleveFilterCandidates(
		bleveSearchQuery(SearchRequest{Query: "amber lantern"}, true, true),
		request,
	)
	if hits := filterParityHits(
		t,
		index,
		query,
	); len(hits) != 1 ||
		hits[0].ID != documentID(document) {
		t.Fatalf("old-writer hits = %v", hits)
	}
	if err := index.Delete(documentID(document)); err != nil {
		t.Fatal(err)
	}
	assertBleveFilterSchema(t, bleveTermPostingsShardSnapshot(t, index), true)
}

func TestBleveFilterSchemaExcludesDeletedVersionPostings(t *testing.T) {
	mapping, err := newSearchIndexMapping()
	if err != nil {
		t.Fatal(err)
	}
	index := newBleveTermPostingsShard(t, mapping)
	current := filterParityDocuments()[0]
	legacy := filterParityDocuments()[1]
	indexed, err := newBleveFilterDocument(current)
	if err != nil {
		t.Fatal(err)
	}
	batch := index.NewBatch()
	if err := stageBleveFilterDocument(
		batch,
		index,
		documentID(current),
		indexed,
		current,
	); err != nil {
		t.Fatal(err)
	}
	if err := index.Batch(batch); err != nil {
		t.Fatal(err)
	}
	old, err := bleveDocumentFromStore(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := index.Index(documentID(legacy), old); err != nil {
		t.Fatal(err)
	}
	if err := index.Delete(documentID(current)); err != nil {
		t.Fatal(err)
	}
	snapshot := bleveTermPostingsShardSnapshot(t, index)
	assertBleveFilterSchema(t, snapshot, false)
	assertBleveFilterSchema(t, withBleveSearchSnapshot(snapshot), false)
}

func assertBleveFilterSchema(t *testing.T, reader bleveindex.IndexReader, want bool) {
	t.Helper()
	got, err := bleveFilterSchemaComplete(t.Context(), reader)
	if err != nil || got != want {
		t.Fatalf("schema complete = %t, %v, want %t", got, err, want)
	}
}

type filterSchemaReaderProbe struct {
	bleveindex.IndexReader
	count uint64
	err   error
	terms bleveindex.TermFieldReader
	open  error
}

func (probe filterSchemaReaderProbe) DocCount() (uint64, error) {
	return probe.count, probe.err
}

func (probe filterSchemaReaderProbe) TermFieldReader(
	context.Context,
	[]byte,
	string,
	bool,
	bool,
	bool,
) (bleveindex.TermFieldReader, error) {
	return probe.terms, probe.open
}

func TestBleveFilterSchemaPropagatesReaderFailures(t *testing.T) {
	failure := errors.New("reader failed")
	for name, probe := range map[string]filterSchemaReaderProbe{
		"count": {err: failure},
		"open":  {open: failure},
		"close": {terms: &bleveSearchDeadlineTermReaderProbe{closeErr: failure}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := bleveFilterSchemaComplete(t.Context(), probe); !errors.Is(err, failure) {
				t.Fatalf("schema error = %v", err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	probe := filterSchemaReaderProbe{terms: &bleveSearchDeadlineTermReaderProbe{}}
	if _, err := bleveFilterSchemaComplete(ctx, probe); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled schema error = %v", err)
	}
}

func TestBleveFilterIntersectionPropagatesReadFailures(t *testing.T) {
	failure := errors.New("candidate read failed")
	filter := newBleveLexicalCandidateSearcherProbe()
	filter.nextErrorAt, filter.nextErr = 0, failure
	ranked := newBleveLexicalCandidateSearcherProbe()
	filterQuery := &bleveSearchDeadlineQueryProbe{searcher: filter}
	rankedQuery := &bleveSearchDeadlineQueryProbe{searcher: ranked}
	query := bleveFilterIntersection{bleve.NewConjunctionQuery(rankedQuery, filterQuery)}
	reader := filterSchemaReaderProbe{terms: &bleveSearchDeadlineTermReaderProbe{}}
	opened, err := query.Searcher(t.Context(), reader, nil, search.SearcherOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := &search.SearchContext{
		DocumentMatchPool: search.NewDocumentMatchPool(opened.DocumentMatchPoolSize(), 0),
	}
	if _, err := opened.Next(ctx); !errors.Is(err, failure) {
		t.Fatalf("candidate read error = %v", err)
	}
	if err := opened.Close(); err != nil || !filter.closed || !ranked.closed {
		t.Fatalf("searcher close = %v, filter=%t ranked=%t", err, filter.closed, ranked.closed)
	}
}

func TestBleveFilterIntersectionClosesFailedOpenings(t *testing.T) {
	failure := errors.New("open failed")
	closure := errors.New("close failed")
	for _, failed := range []string{"filter", "ranked"} {
		t.Run(failed, func(t *testing.T) {
			filter := newBleveLexicalCandidateSearcherProbe()
			ranked := newBleveLexicalCandidateSearcherProbe()
			filter.closeErr = closure
			ranked.closeErr = closure
			filterQuery := &bleveSearchDeadlineQueryProbe{searcher: filter}
			rankedQuery := &bleveSearchDeadlineQueryProbe{searcher: ranked}
			if failed == "filter" {
				filterQuery.err = failure
			} else {
				rankedQuery.err = failure
			}
			query := bleveFilterIntersection{bleve.NewConjunctionQuery(rankedQuery, filterQuery)}
			reader := filterSchemaReaderProbe{terms: &bleveSearchDeadlineTermReaderProbe{}}
			opened, err := query.Searcher(t.Context(), reader, nil, search.SearcherOptions{})
			if opened != nil || !errors.Is(err, failure) || !errors.Is(err, closure) ||
				!filter.closed {
				t.Fatalf("failed opening = %v, %v, filter closed=%t", opened, err, filter.closed)
			}
			if failed == "ranked" && !ranked.closed {
				t.Fatal("ranked searcher was not closed")
			}
		})
	}
}

type filterParityExplainedHit struct {
	id          string
	score       uint64
	explanation string
}

func filterParityExplainedHits(
	t *testing.T,
	index bleve.Index,
	query blevequery.Query,
	explain bool,
) []filterParityExplainedHit {
	t.Helper()
	request := bleve.NewSearchRequest(query)
	request.Size = 100
	request.Explain = explain
	request.SortBy([]string{"-_score", "_id"})
	result, err := index.SearchInContext(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	hits := make([]filterParityExplainedHit, 0, len(result.Hits))
	for _, hit := range result.Hits {
		explanation := ""
		if hit.Expl != nil {
			explanation = hit.Expl.String()
		}
		hits = append(
			hits,
			filterParityExplainedHit{
				id:          hit.ID,
				score:       math.Float64bits(hit.Score),
				explanation: explanation,
			},
		)
	}
	return hits
}
