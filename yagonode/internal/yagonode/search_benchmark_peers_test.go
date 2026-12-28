package yagonode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D4rk4/yago/yagomodel"
	"github.com/D4rk4/yago/yagonode/internal/searchcore"
	"github.com/D4rk4/yago/yagonode/internal/searchindex"
	"github.com/D4rk4/yago/yagonode/internal/searchremote"
	"github.com/D4rk4/yago/yagonode/internal/stopwords"
	"github.com/D4rk4/yago/yagonode/test/fixtures/searchbenchmark"
	"github.com/D4rk4/yago/yagoproto"
)

type benchmarkAnswer struct {
	Peers    [3][]string                                `json:"peers"`
	Evidence [3]map[string]yagoproto.QueryMatchEvidence `json:"evidence"`
	Web      []string                                   `json:"web"`
}

type benchmarkAnswers map[string]benchmarkAnswer

type benchmarkRecordedSources struct {
	answers      benchmarkAnswers
	present      atomic.Pointer[string]
	peerOneDelay time.Duration
}

func (sources *benchmarkRecordedSources) answer() (benchmarkAnswer, error) {
	identity := sources.present.Load()
	if identity == nil {
		return benchmarkAnswer{}, errors.New("recorded query is missing")
	}
	answer, found := sources.answers[*identity]
	if !found {
		return benchmarkAnswer{}, errors.New("recorded answer is missing")
	}
	return answer, nil
}

type benchmarkPeers []yagomodel.Seed

func (peers benchmarkPeers) SearchTargetPeers(context.Context) []yagomodel.Seed { return peers }

type benchmarkTransport func(*http.Request) (*http.Response, error)

func (transport benchmarkTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func benchmarkResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func benchmarkSeed(t *testing.T, number int) yagomodel.Seed {
	t.Helper()
	host, err := yagomodel.ParseHost("192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return yagomodel.Seed{
		Hash:     yagomodel.Hash(fmt.Sprintf("Peer%08d", number)),
		IP:       yagomodel.Some(host),
		Port:     yagomodel.Some(yagomodel.Port(18000 + number)),
		Flags:    yagomodel.Some(yagomodel.ZeroFlags().Set(yagomodel.FlagAcceptRemoteIndex, true)),
		RWICount: yagomodel.Some(1),
	}
}

func benchmarkPeerWait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("recorded peer wait: %w", ctx.Err())
	}
}

func benchmarkPeerReply(
	answer benchmarkAnswer,
	peer int,
	docs map[string]searchbenchmark.Document,
) (*http.Response, error) {
	var resources []yagomodel.URIMetadataRow
	evidence := map[yagomodel.Hash]yagoproto.QueryMatchEvidence{}
	for _, rawURL := range answer.Peers[peer-1] {
		doc := docs[rawURL]
		hash, err := yagomodel.HashURL(doc.URL)
		if err != nil {
			return nil, fmt.Errorf("hash recorded peer document: %w", err)
		}
		properties := map[string]string{
			yagomodel.URLMetaHash:           hash.String(),
			yagomodel.URLMetaURL:            yagomodel.EncodeBase64WireForm(doc.URL),
			yagomodel.URLMetaColDescription: yagomodel.EncodeBase64WireForm(doc.Title),
			yagomodel.URLMetaWordReference: yagomodel.Encode(
				[]byte(
					yagomodel.WordReferencePropertyForm(
						yagomodel.RWIPosting{
							Properties: map[string]string{yagomodel.ColURLHash: hash.String()},
						},
					),
				),
			),
		}
		resources = append(resources, yagomodel.URIMetadataRow{Properties: properties})
		if item, found := answer.Evidence[peer-1][rawURL]; found {
			evidence[hash.Hash()] = item
		}
	}
	response := yagoproto.SearchResponse{
		JoinCount:        len(resources),
		Count:            len(resources),
		Resources:        resources,
		ResourceEvidence: evidence,
	}
	return benchmarkResponse(response.Encode().Encode()), nil
}

func newBenchmarkPeerSearch(
	t *testing.T,
	sources *benchmarkRecordedSources,
	docs map[string]searchbenchmark.Document,
	observations ...chan []string,
) searchcore.Searcher {
	t.Helper()
	transport := benchmarkTransport(func(request *http.Request) (*http.Response, error) {
		if len(observations) > 0 {
			observations[0] <- request.URL.Query()[yagoproto.FieldQueryEvidenceTerm]
		}
		answer, err := sources.answer()
		if err != nil {
			return nil, err
		}
		port, _ := strconv.Atoi(request.URL.Port())
		peer := port - 18000
		if peer == 4 {
			if err := benchmarkPeerWait(request.Context(), 25*time.Millisecond); err != nil {
				return nil, err
			}
			return nil, context.DeadlineExceeded
		}
		if peer == 5 {
			return nil, errors.New("recorded peer failure")
		}
		if peer < 1 || peer > 3 {
			return nil, errors.New("unknown recorded peer")
		}
		if peer != 1 || sources.peerOneDelay <= 0 {
			return benchmarkPeerReply(answer, peer, docs)
		}
		if err := benchmarkPeerWait(request.Context(), sources.peerOneDelay); err != nil {
			return nil, err
		}
		return benchmarkPeerReply(answer, peer, docs)
	})
	peers := benchmarkPeers{}
	for number := 1; number <= 5; number++ {
		peers = append(peers, benchmarkSeed(t, number))
	}
	return searchremote.NewSearcher(
		searchremote.Config{
			Client:            &http.Client{Transport: transport},
			NetworkName:       "freeworld",
			Peers:             peers,
			MaxPeers:          5,
			Redundancy:        5,
			Concurrency:       5,
			PerPeerTimeout:    2 * time.Second,
			OverallTimeout:    4 * time.Second,
			RandomTargetIndex: func(int) (int, error) { return 0, nil },
			SelfSeed:          func(context.Context) yagomodel.Seed { return benchmarkSeed(t, 0) },
		},
	)
}

func benchmarkWebClient(
	sources *benchmarkRecordedSources,
	docs map[string]searchbenchmark.Document,
) *http.Client {
	return &http.Client{
		Transport: benchmarkTransport(func(_ *http.Request) (*http.Response, error) {
			answer, err := sources.answer()
			if err != nil {
				return nil, err
			}
			var body strings.Builder
			body.WriteString("<html><body><ul>")
			for _, rawURL := range answer.Web {
				doc := docs[rawURL]
				fmt.Fprintf(
					&body,
					"<li><h2><a href=\"%s\">%s</a></h2><p>%s</p></li>",
					html.EscapeString(doc.URL),
					html.EscapeString(doc.Title),
					html.EscapeString(doc.Text),
				)
			}
			body.WriteString("</ul></body></html>")
			return benchmarkResponse(body.String()), nil
		}),
	}
}

func benchmarkPartition(doc searchbenchmark.Document, peer int) bool {
	sum := benchmarkIdentity(doc.URL)
	if peer == 3 {
		return benchmarkLocal(doc.URL)
	}
	if benchmarkLocal(doc.URL) {
		return false
	}
	value, _ := strconv.ParseUint(sum[2:4], 16, 8)
	if peer == 4 {
		return value%3 == 0
	}
	return value%3 != 0 && (value%3 == 1 || int(value%2)+1 == peer)
}

func recordBenchmarkAnswers(t *testing.T, set searchbenchmark.JudgedSet) benchmarkAnswers {
	t.Helper()
	indexes := make([]*searchindex.BleveMemoryIndex, 4)
	documents := map[string]searchbenchmark.Document{}
	for _, doc := range set.Documents {
		documents[doc.URL] = doc
	}
	for peer := range indexes {
		index, err := searchindex.NewBleveMemoryIndex(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		indexes[peer] = index
		t.Cleanup(func() {
			if err := index.Close(); err != nil {
				t.Error(err)
			}
		})
		for _, doc := range set.Documents {
			if benchmarkPartition(doc, peer+1) && benchmarkAdmissionRule(doc) == "" {
				if err := index.Index(t.Context(), benchmarkDocument(doc)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	answers := benchmarkAnswers{}
	for _, query := range set.Queries {
		answers[benchmarkIdentity(query.ID)] = recordBenchmarkQuery(t, query, indexes, documents)
	}
	return answers
}

func recordBenchmarkQuery(
	t *testing.T,
	query searchbenchmark.JudgedQuery,
	indexes []*searchindex.BleveMemoryIndex,
	documents map[string]searchbenchmark.Document,
) benchmarkAnswer {
	t.Helper()
	parsed, err := searchcore.ParsePublicTextQuery(query.Query)
	if err != nil {
		t.Fatal("parse benchmark query")
	}
	var answer benchmarkAnswer
	request := searchindex.SearchRequest{
		Query:        strings.Join(parsed.Terms, " "),
		Terms:        parsed.Terms,
		Phrases:      parsed.Phrases(),
		ExcludeTerms: parsed.ExcludedTerms,
		SiteHost:     parsed.SiteHost,
		FileType:     parsed.FileType,
		Language:     parsed.Language,
		ExcludeDomain: searchcore.RequestWithParsedQuery(
			searchcore.Request{Query: query.Query},
		).ExcludeDomains,
		MaxResults: 10,
	}
	for peer, index := range indexes {
		result, err := index.Search(t.Context(), request)
		if err != nil {
			t.Fatal("search peer partition")
		}
		if peer < 3 {
			answer.Evidence[peer] = map[string]yagoproto.QueryMatchEvidence{}
		}
		for _, item := range result.Results {
			if peer == 3 {
				answer.Web = append(answer.Web, item.URL)
				continue
			}
			answer.Peers[peer] = append(answer.Peers[peer], item.URL)
			doc := documents[item.URL]
			evidence, _, available, err := (searchIndexQueryMatchEvidenceAnalyzer{}).AnalyzeQueryMatchEvidence(
				t.Context(),
				benchmarkDocument(doc),
				benchmarkPeerTerms(parsed.Terms),
				searchindex.MaximumDocumentQueryEvidenceBytes,
			)
			if err != nil {
				t.Fatal("record peer evidence")
			}
			if available {
				answer.Evidence[peer][item.URL] = evidence
			}
		}
	}
	return answer
}

func benchmarkPeerTerms(terms []string) []string {
	var content []string
	for _, term := range terms {
		if strings.TrimSpace(term) != "" && !stopwords.IsStopword(term) {
			content = append(content, term)
		}
	}
	if len(content) == 0 {
		return terms
	}
	return content
}

func loadBenchmarkAnswers(t *testing.T, set searchbenchmark.JudgedSet) benchmarkAnswers {
	t.Helper()
	path := os.Getenv("YAGO_SEARCH_BENCHMARK_ANSWERS")
	if path == "" {
		if os.Getenv("YAGO_SEARCH_BENCHMARK_CORPUS") != "" {
			t.Fatal("external recorded answers are required")
		}
		return recordBenchmarkAnswers(t, set)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("read recorded answers")
	}
	var answers benchmarkAnswers
	if json.Unmarshal(data, &answers) != nil {
		t.Fatal("decode recorded answers")
	}
	documents := map[string]searchbenchmark.Document{}
	for _, doc := range set.Documents {
		documents[doc.URL] = doc
	}
	for _, query := range set.Queries {
		answer, found := answers[benchmarkIdentity(query.ID)]
		if !found {
			t.Fatal("recorded answer is missing")
		}
		validateBenchmarkAnswer(t, answer, documents)
	}
	return answers
}

func validateBenchmarkAnswer(
	t *testing.T, answer benchmarkAnswer, documents map[string]searchbenchmark.Document,
) {
	t.Helper()
	for peer, urls := range answer.Peers {
		for _, rawURL := range urls {
			if _, found := documents[rawURL]; !found {
				t.Fatal("recorded peer URL is invalid")
			}
		}
		for rawURL := range answer.Evidence[peer] {
			if _, found := documents[rawURL]; !found {
				t.Fatal("recorded evidence URL is invalid")
			}
		}
	}
	for _, rawURL := range answer.Web {
		if _, found := documents[rawURL]; !found {
			t.Fatal("recorded web URL is invalid")
		}
	}
}

func TestSearchBenchmarkRecord(t *testing.T) {
	path := os.Getenv("YAGO_SEARCH_BENCHMARK_RECORD")
	if path == "" {
		return
	}
	data, err := json.MarshalIndent(recordBenchmarkAnswers(t, loadBenchmarkSet(t)), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal("write recorded answers")
	}
}
