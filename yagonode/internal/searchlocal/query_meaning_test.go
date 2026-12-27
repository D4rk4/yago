package searchlocal

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/D4rk4/yago/yagonode/internal/documentstore"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
)

type queryMeaningDocuments map[string]documentstore.Document

func (docs queryMeaningDocuments) Document(
	_ context.Context,
	id string,
) (documentstore.Document, bool, error) {
	doc, found := docs[id]
	return doc, found, nil
}

func (docs queryMeaningDocuments) Count(context.Context) (int, error) {
	return len(docs), nil
}

var queryMeaningFixtureDocuments = []documentstore.Document{
	{
		NormalizedURL: "https://example.test/one",
		Title:         "Raspberry Pi 4",
		ExtractedText: "витамин Д. C# tutorial. HTTP/2 nginx. USB-C hub. amber lantern.",
	},
	{
		NormalizedURL: "https://example.test/sharp",
		Title:         "C# tutorial",
		ExtractedText: "C# tutorial",
	},
	{
		NormalizedURL: "https://example.test/letter-four",
		Title:         "C copper sailboat",
		ExtractedText: "C copper sailboat",
	},
	{
		NormalizedURL: "https://example.test/sharp-four",
		Title:         "C# copper sailboat",
		ExtractedText: "C# copper sailboat",
	},
	{
		NormalizedURL: "https://example.test/guide",
		Title:         "quick guide",
		ExtractedText: "quick guide",
		Language:      "en",
	},
	{
		NormalizedURL: "https://example.test/lamp",
		Title:         "need lamp",
		ExtractedText: "need lamp",
		Language:      "en",
	},
	{
		NormalizedURL: "https://example.test/year",
		Title:         "каком году",
		ExtractedText: "каком году",
		Language:      "ru",
	},
	{
		NormalizedURL: "https://example.test/start",
		Title:         "чего начать",
		ExtractedText: "чего начать",
		Language:      "ru",
	},
	{
		NormalizedURL: "https://example.test/cyr",
		Title:         "Д медный парус",
		ExtractedText: "Д медный парус",
		Language:      "ru",
	},
	{
		NormalizedURL: "https://example.test/cyr-sharp",
		Title:         "Д# медный парус",
		ExtractedText: "Д# медный парус",
		Language:      "ru",
	},
	{
		NormalizedURL: "https://example.test/two",
		Title:         "Raspberry Pi 5",
		ExtractedText: "витамин С. C tutorial. HTTP nginx. USB hub. lantern amber.",
	},
	{
		NormalizedURL: "https://example.test/three",
		Title:         "amber",
		ExtractedText: "lantern. An amber distant lantern.",
	},
	{
		NormalizedURL: "https://example.test/four",
		Title:         "amber lantern",
		Headings:      []string{"new new york"},
		ExtractedText: "to be or not to be. C#-style tooling.",
	},
	{
		NormalizedURL: "https://example.test/five",
		Title:         "plain",
		ExtractedText: "a/b testing at&t r&d node.js event loop .net 1.2.3 c++ 10.5",
	},
	{
		NormalizedURL: "https://example.test/six",
		Title:         "plain",
		ExtractedText: "a b testing at t r d node js event loop net 1 2 3 c 10 5",
	},
	{
		NormalizedURL: "https://example.test/seven",
		Title:         "погода москве",
		ExtractedText: "прогноз погода москве",
		Language:      "ru",
	},
	{
		NormalizedURL: "https://example.test/eight",
		Title:         "usb c hub",
		ExtractedText: "hub USB C",
	},
	{
		NormalizedURL: "https://example.test/nine",
		Title:         "usb hub",
		ExtractedText: "hub usb extra c",
	},
	{
		NormalizedURL: "https://example.test/ten",
		Title:         "real time chat",
		ExtractedText: "real time chat",
	},
	{
		NormalizedURL: "https://example.test/eleven",
		Title:         "forecast Azure",
		ExtractedText: "forecast Azure",
	},
	{
		NormalizedURL: "https://example.test/twelve",
		Title:         "ruby# tutorial mineral A",
		ExtractedText: "ruby# tutorial mineral A",
	},
	{
		NormalizedURL: "https://example.test/thirteen",
		Title:         "ruby# tutorial mineral B",
		ExtractedText: "ruby# tutorial mineral B",
	},
	{
		NormalizedURL: "https://example.test/fourteen",
		Title:         "topic a",
		ExtractedText: "topic a",
	},
	{NormalizedURL: "https://example.test/fifteen", Title: "topic", ExtractedText: "topic"},
	{
		NormalizedURL: "https://example.test/forum/report.pdf",
		Title:         "metadata marker",
		ExtractedText: "metadata marker",
		Language:      "ru",
		ContentType:   "application/pdf",
		Metadata:      map[string]string{"author": "Jane Writer"},
	},
	{
		NormalizedURL: "https://elsewhere.invalid/report.txt",
		Title:         "metadata marker",
		ExtractedText: "metadata marker",
	},
	{
		NormalizedURL: "https://example.test/abbrev",
		Title:         "copper A.B. lantern",
		ExtractedText: "copper A.B. lantern",
	},
	{
		NormalizedURL: "https://example.test/separate",
		Title:         "copper A B lantern",
		ExtractedText: "copper A B lantern",
	},
	{
		NormalizedURL: "https://example.test/no-lantern",
		Title:         "copper A.B.",
		ExtractedText: "copper A.B.",
	},
	{
		NormalizedURL: "https://example.test/separated",
		Title:         "copper A B summary",
		ExtractedText: "copper A B summary",
	},
	{
		NormalizedURL: "https://example.test/joined",
		Title:         "node.js tutorial example.com login 1.2.3 release",
		ExtractedText: "node.js tutorial example.com login 1.2.3 release",
	},
	{
		NormalizedURL: "https://example.test/model4",
		Title:         "Zephyr device model 4",
		ExtractedText: "Zephyr device model 4 features",
	},
	{
		NormalizedURL: "https://example.test/model5",
		Title:         "Zephyr device model 5",
		ExtractedText: "Zephyr device model 5 with 4 GB memory",
	},
	{
		NormalizedURL: "https://example.org/root",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
	{
		NormalizedURL: "https://www.example.org/www",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
	{
		NormalizedURL: "https://docs.example.org/sub",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
	{
		NormalizedURL: "https://example.org.evil/root",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
	{
		NormalizedURL: "https://xn--bcher-kva.example/root",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
	{
		NormalizedURL: "https://other.invalid/root",
		Title:         "domain marker",
		ExtractedText: "domain marker",
	},
}

func TestLocalSearchPreservesQueryMeaning(t *testing.T) {
	docs := queryMeaningFixtureDocuments
	for _, backend := range []string{"memory", "disk"} {
		t.Run(backend, func(t *testing.T) {
			index := queryMeaningIndex(t, backend, docs)
			testQueryMeaningCases(t, index)
			testQueryMeaningDomains(t, index)
			testQueryMeaningRecovery(t, index)
			t.Run("phrase continuation", func(t *testing.T) {
				testPhraseContinuation(t, index)
			})
		})
	}
}

func TestLocalSearchQueryRegressionControls(t *testing.T) {
	for _, backend := range []string{"memory", "disk"} {
		t.Run(backend, func(t *testing.T) {
			index := queryMeaningIndex(t, backend, queryMeaningFixtureDocuments)
			t.Run("model number ranks before memory capacity", func(t *testing.T) {
				testModelNumberRanking(t, index)
			})
			t.Run("joined terms keep other query words", func(t *testing.T) {
				testJoinedQueryTerms(t, index)
			})
			testQueryMeaningRecoveryControls(t, index)
		})
	}
}

func testModelNumberRanking(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	req, err := searchcore.ParsePublicRequest(
		searchcore.Request{Query: "zephyr device model 4", Limit: 10},
	)
	if err != nil {
		t.Fatal(err)
	}
	response, err := searchcore.NewLexicalRerankSearcher(NewSearcher(index)).
		Search(t.Context(), req)
	if err != nil || len(response.Results) == 0 ||
		response.Results[0].URL != "https://example.test/model4" {
		t.Fatalf("results = %#v, error = %v", response.Results, err)
	}
}

func testJoinedQueryTerms(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	for _, query := range []string{"node.js tutorial", "example.com login", "1.2.3 release"} {
		req, err := searchcore.ParsePublicRequest(searchcore.Request{Query: query, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		response, err := NewSearcher(index).Search(t.Context(), req)
		if err != nil ||
			!slices.ContainsFunc(response.Results, func(result searchcore.Result) bool {
				return result.URL == "https://example.test/joined"
			}) {
			t.Fatalf("query %q returned %#v, error %v", query, response.Results, err)
		}
	}
}

func testPhraseContinuation(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	req, err := searchcore.ParsePublicRequest(
		searchcore.Request{Query: `"amber lantern"`, Limit: 1},
	)
	if err != nil {
		t.Fatal(err)
	}
	first, err := NewSearcher(index).Search(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Offset = 1
	second, err := NewSearcher(index).Search(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Results) != 1 || len(second.Results) != 1 ||
		first.Results[0].URL == second.Results[0].URL ||
		first.TotalResults < 1 || first.TotalResults > 2 ||
		(first.TotalResults == 1 && !first.Availability.TotalLowerBound) ||
		second.TotalResults != 2 || second.Availability.TotalLowerBound {
		t.Fatalf("first = %#v, second = %#v", first, second)
	}
}

func queryMeaningIndex(
	t *testing.T,
	backend string,
	docs []documentstore.Document,
) searchindex.SearchIndex {
	t.Helper()
	var index searchindex.SearchIndex
	var closeIndex func() error
	if backend == "memory" {
		memory, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		index, closeIndex = memory, memory.Close
	} else {
		directory := make(queryMeaningDocuments)
		for _, doc := range docs {
			directory[doc.NormalizedURL] = doc
		}
		disk, err := searchindex.NewBleveDiskIndex(
			t.Context(),
			filepath.Join(t.TempDir(), "search.bleve"),
			directory,
			nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		index, closeIndex = disk, disk.Close
	}
	t.Cleanup(func() { _ = closeIndex() })
	for _, doc := range docs {
		if err := index.Index(t.Context(), doc); err != nil {
			t.Fatal(err)
		}
	}
	return index
}

func queryMeaningURLs(t *testing.T, index searchindex.SearchIndex, query string) []string {
	t.Helper()
	request, err := searchcore.ParsePublicRequest(searchcore.Request{Query: query, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	response, err := NewSearcher(index).Search(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	urls := make([]string, 0, len(response.Results))
	for _, result := range response.Results {
		urls = append(urls, result.URL)
	}
	return urls
}

func testQueryMeaningCases(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	for _, tc := range queryMeaningCases {
		t.Run(tc.query, func(t *testing.T) {
			req, err := searchcore.ParsePublicRequest(
				searchcore.Request{Query: tc.query, Limit: 10},
			)
			if err != nil {
				t.Fatal(err)
			}
			got, err := NewSearcher(index).Search(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			urls := make([]string, len(got.Results))
			for i, result := range got.Results {
				urls[i] = result.URL
			}
			slices.Sort(urls)
			slices.Sort(tc.want)
			if !slices.Equal(urls, tc.want) {
				t.Fatalf("results = %q, want %q", urls, tc.want)
			}
		})
	}
}

func testQueryMeaningDomains(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	t.Run("domain exclusions normalize equivalent hosts", func(t *testing.T) {
		want := []string{
			"https://example.org.evil/root",
			"https://xn--bcher-kva.example/root",
			"https://other.invalid/root",
		}
		slices.Sort(want)
		for _, constraint := range []string{"example.org", "WWW.EXAMPLE.ORG", ".example.org", "https://WWW.Example.org:8443/path"} {
			for _, direct := range []bool{false, true} {
				checkExcludedDomain(t, index, constraint, direct, want)
			}
		}
		req, err := searchcore.ParsePublicRequest(
			searchcore.Request{Query: "domain marker -site:BÜCHER.example", Limit: 10},
		)
		if err != nil {
			t.Fatal(err)
		}
		response, err := NewSearcher(index).Search(t.Context(), req)
		if err != nil ||
			slices.ContainsFunc(response.Results, func(result searchcore.Result) bool {
				return result.URL == "https://xn--bcher-kva.example/root"
			}) {
			t.Fatalf("IDNA exclusion returned %#v, error %v", response.Results, err)
		}
	})
}

func checkExcludedDomain(
	t *testing.T, index searchindex.SearchIndex, constraint string, direct bool, want []string,
) {
	t.Helper()
	request := searchcore.Request{Query: "domain marker", Limit: 10}
	if direct {
		request.ExcludeDomains = []string{constraint}
	} else {
		request.Query += " -site:" + constraint
	}
	req, err := searchcore.ParsePublicRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	response, err := NewSearcher(index).Search(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	urls := make([]string, 0, len(response.Results))
	for _, result := range response.Results {
		urls = append(urls, result.URL)
	}
	slices.Sort(urls)
	if !slices.Equal(urls, want) {
		t.Errorf("constraint %q direct %t returned %q, want %q", constraint, direct, urls, want)
	}
}

func testQueryMeaningRecovery(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	t.Run("phrase recovery retains requirements", func(t *testing.T) {
		for _, query := range []string{`"amber lantern"`, `"to be or not to be"`} {
			req, err := searchcore.ParsePublicRequest(
				searchcore.Request{Query: query, Limit: 10, Fuzzy: true},
			)
			if err != nil {
				t.Fatal(err)
			}
			response, err := NewSearcher(index).Search(t.Context(), req)
			if err != nil || len(response.Results) == 0 {
				t.Fatalf(
					"query %q returned %d results, error %v",
					query,
					len(response.Results),
					err,
				)
			}
		}
	})
}

func testQueryMeaningRecoveryControls(t *testing.T, index searchindex.SearchIndex) {
	t.Helper()
	for _, test := range []struct {
		name  string
		query string
	}{
		{"phrase recovery retains other terms", `"amber lantern" widget`},
		{"literal recovery retains other terms", `10.5 widget`},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := searchcore.ParsePublicRequest(
				searchcore.Request{Query: test.query, Limit: 10, Fuzzy: true},
			)
			if err != nil {
				t.Fatal(err)
			}
			response, err := NewSearcher(index).Search(t.Context(), req)
			if err != nil || len(response.Results) != 0 {
				t.Fatalf("results = %d, error = %v", len(response.Results), err)
			}
		})
	}
}

var queryMeaningCases = []struct {
	query string
	want  []string
}{
	{"Raspberry Pi 4", []string{"https://example.test/one"}},
	{"Raspberry Pi 5", []string{"https://example.test/two"}},
	{"витамин Д", []string{"https://example.test/one"}},
	{"витамин С", []string{"https://example.test/two"}},
	{"A quick guide", []string{"https://example.test/guide"}},
	{"I need a lamp", []string{"https://example.test/lamp"}},
	{"В каком году", []string{"https://example.test/year"}},
	{"С чего начать", []string{"https://example.test/start"}},
	{"Д медный парус", []string{"https://example.test/cyr"}},
	{"Д# медный парус", []string{"https://example.test/cyr-sharp"}},
	{"C copper sailboat", []string{"https://example.test/letter-four"}},
	{"C# copper sailboat", []string{"https://example.test/sharp-four"}},
	{"C# tutorial", []string{"https://example.test/one", "https://example.test/sharp"}},
	{"C tutorial", []string{"https://example.test/one", "https://example.test/two"}},
	{"HTTP/2 nginx", []string{"https://example.test/one"}},
	{"USB-C hub", []string{"https://example.test/one", "https://example.test/eight"}},
	{"погода в москве", []string{"https://example.test/seven"}},
	{"forecast a Azure", []string{"https://example.test/eleven"}},
	{
		"copper A.B. lantern",
		[]string{
			"https://example.test/abbrev",
			"https://example.test/no-lantern",
			"https://example.test/separate",
		},
	},
	{"ruby# tutorial mineral A", []string{"https://example.test/twelve"}},
	{"topic a -site:elsewhere.test", []string{"https://example.test/fourteen"}},
	{"metadata marker -inurl:forum", []string{"https://elsewhere.invalid/report.txt"}},
	{"metadata marker -tld:test", []string{"https://elsewhere.invalid/report.txt"}},
	{"metadata marker -filetype:pdf", []string{"https://elsewhere.invalid/report.txt"}},
	{"metadata marker -language:ru", []string{"https://elsewhere.invalid/report.txt"}},
	{
		"metadata marker -author:writer",
		[]string{"https://elsewhere.invalid/report.txt"},
	},
	{
		"metadata marker -inurl:archive",
		[]string{
			"https://example.test/forum/report.pdf",
			"https://elsewhere.invalid/report.txt",
		},
	},
	{
		"domain marker site:www.example.org",
		[]string{"https://example.org/root", "https://www.example.org/www"},
	},
	{
		"domain marker -site:www.example.org",
		[]string{
			"https://example.org.evil/root",
			"https://xn--bcher-kva.example/root",
			"https://other.invalid/root",
		},
	},
	{"real-time chat", []string{"https://example.test/ten"}},
	{"plain -node.js", nil},
	{
		`"amber lantern"`,
		[]string{"https://example.test/one", "https://example.test/four"},
	},
	{
		`amber -"amber lantern"`,
		[]string{"https://example.test/three", "https://example.test/two"},
	},
	{`"to be or not to be"`, []string{"https://example.test/four"}},
	{
		"C#",
		[]string{
			"https://example.test/one",
			"https://example.test/four",
			"https://example.test/sharp",
			"https://example.test/sharp-four",
		},
	},
	{"C++", []string{"https://example.test/five"}},
	{".NET", []string{"https://example.test/five"}},
	{
		"node.js",
		[]string{
			"https://example.test/five",
			"https://example.test/joined",
			"https://example.test/six",
		},
	},
	{"AT&T", []string{"https://example.test/five", "https://example.test/six"}},
}
